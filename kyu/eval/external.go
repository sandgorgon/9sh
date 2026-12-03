package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	p9 "github.com/sandgorgon/9p"

	"github.com/sandgorgon/9sh/kyu/ast"
	"github.com/sandgorgon/9sh/kyu/value"
)

// runExternal evaluates a `%cmd arg...` external/legacy-binary call. in is
// the piped-in value (nil if %cmd is used bare, with no pipe input) and is
// rendered to bytes for the subprocess's stdin — see renderForExternal.
//
// When a namespace is attached (see Env.Namespace), this routes through
// /jobs the same way `&`-backgrounded jobs do (evalBackground), just
// waiting for the result instead of returning immediately — matching the
// design doc's "every command, foreground or background, is treated as a
// job" so session history (package session, hooked to job.Manager's
// OnFinish) captures ordinary foreground commands, not only backgrounded
// ones, with no separate logging path. Without a namespace (mainly bare
// eval package tests that don't need job tracking), it falls back to a
// direct os/exec call — the original Phase 1 implementation, unchanged —
// rather than making a namespace suddenly mandatory for basic %cmd use.
//
// A process that starts but exits non-zero is not an error here: exit
// codes are ordinary shell-level data (grep's "no match" convention, etc),
// so stdout is still returned. Only a failure to start the process at all
// (bad command name, no permission) becomes a value.ErrorVal — an
// in-stream failure, per kyu's error model, not a hard Go-level abort.
//
// x's command name — x.Name, or x.NameExpr evaluated to a String for
// the %(expr) form (see ast.ExternalCall's own doc comment) — is
// checked against fullscreen_programs (see isFullscreenProgram,
// fullscreen.go) before any of the above: a fullscreen program takes an
// entirely different path (runExternalFullscreen) — it needs to own the
// real screen and keyboard, not have its output captured into a job's
// growBuf, and a namespace-only Path argument is transparently
// materialized via checkout() rather than erroring, so it's handled
// before this function's own arg-evaluation loop ever runs. NameExpr,
// if present, is resolved first, before even that check — there's no
// name to check fullscreen_programs/native_programs against until it
// has been.
//
// The resolved name is also checked against native_programs (see
// isNativeProgram, fullscreen.go): a native program (9ed is the first)
// is namespace-aware on its own — it dials 9sh's namespace socket
// itself, tries an absolute argument as a literal namespace path first,
// resolves a relative one against /local, and only falls back to
// opening it as a real filesystem path when the namespace doesn't claim
// it (see 9ed's cmd/9ed/nsopen.go package doc comment). So unlike an
// ordinary %cmd, a native program's Path argument is passed through
// untouched as its literal path text — no checkout/materialize, no
// checkNamespaceOnlyPath guard — trusting the program's own resolution
// and fallback instead of 9sh's. Still routed through /jobs like any
// other foreground command (native programs aren't necessarily
// fullscreen; that's fullscreen_programs' own, orthogonal, concern).
func runExternal(x *ast.ExternalCall, in value.Value, env *Env) (value.Value, error) {
	name, err := externalCallName(x, env)
	if err != nil {
		return nil, err
	}
	if bad := checkNamespaceOnlyName(env, name); bad != nil {
		return *bad, nil
	}
	if isFullscreenProgram(env, name) {
		if _, remote := isProxyJobRoot(env.JobRoot()); remote {
			return runExternalFullscreenRemote(env, name, x.Args)
		}
		return runExternalFullscreen(env, name, x.Args, isNativeProgram(env, name))
	}
	native := isNativeProgram(env, name)
	args := make([]string, len(x.Args))
	for i, a := range x.Args {
		v, err := evalExpr(a, env)
		if err != nil {
			return nil, err
		}
		if p, ok := v.(value.Path); ok && !native {
			if bad := checkNamespaceOnlyPath(env, "%", name, i, p); bad != nil {
				return *bad, nil
			}
		}
		s, err := argString(v)
		if err != nil {
			return nil, fmt.Errorf("%%%s: argument %d: %w", name, i, err)
		}
		args[i] = s
	}

	if env.Namespace() != nil {
		return runExternalViaJob(env, name, args, in)
	}
	return runExternalDirect(env, name, args, in)
}

// externalCallName resolves x's command name: the literal x.Name, or
// x.NameExpr evaluated to a String for the %(expr) form — the
// computed-name counterpart to @(expr) (see ast.ExternalCall's own doc
// comment). Evaluated before argument evaluation, matching left-to-
// right order (the name conceptually comes first, same as an ordinary
// function call expression would).
func externalCallName(x *ast.ExternalCall, env *Env) (string, error) {
	if x.NameExpr == nil {
		return x.Name, nil
	}
	v, err := evalExpr(x.NameExpr, env)
	if err != nil {
		return "", err
	}
	switch s := v.(type) {
	case value.String:
		return string(s), nil
	case value.Path:
		// %(/opt/foo/bin/foo) / %(dir + "app"): a Path is just as good
		// a command name as its String spelling -- the same thing the
		// literal %/opt/foo/bin/foo form produces (see lexer's
		// lexExternalName).
		return string(s), nil
	}
	return "", fmt.Errorf("%%(...): command name must be a string or path, got %s", v.Kind())
}

// checkNamespaceOnlyName is checkNamespaceOnlyPath's counterpart for
// the command name itself: %/n/host/bin/foo (or %(/n/host/bin/foo))
// reads like it should run a binary out of the namespace, but os/exec
// only ever sees the real filesystem, so a name that resolves in the
// namespace alone gets a clear error instead of a bare "no such file".
// Only absolute names are checked -- a relative one (./app, ../bin/x)
// is relative to the process cwd, which the namespace has no part in.
func checkNamespaceOnlyName(env *Env, name string) *value.ErrorVal {
	if !strings.HasPrefix(name, "/") || !resolvesInNamespaceOnly(env, value.Path(name)) {
		return nil
	}
	return &value.ErrorVal{Msg: fmt.Sprintf(
		"%%%s: command is a namespace path, not a real filesystem path — legacy binaries can only be run from the real filesystem; use checkout(%s, closure) to get a real copy first",
		name, name)}
}

func runExternalDirect(env *Env, name string, args []string, in value.Value) (value.Value, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = env.Cwd() // "" leaves it unset, os/exec's own "inherit" default
	if in != nil {
		cmd.Stdin = bytes.NewReader(renderForExternal(in))
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// See Env.SetExternalOutputSink's doc comment: a registered sink
	// (set inside the TUI) means stderr must not go straight to the real
	// fd, since replui owns the screen via its own diffed renderer and a
	// raw write there desyncs it. Outside the TUI (no sink registered),
	// direct inheritance is correct and unchanged.
	var stderrBuf bytes.Buffer
	sink := env.ExternalOutputSink()
	if sink != nil {
		cmd.Stderr = &stderrBuf
	} else {
		cmd.Stderr = os.Stderr
	}

	if err := cmd.Start(); err != nil {
		return value.ErrorVal{Msg: fmt.Sprintf("%%%s: %v", name, err)}, nil
	}
	// A -repl Ctrl-C while this runs should interrupt just this process —
	// see Env.SetInterruptHandler's doc comment. os.Interrupt (SIGINT),
	// matching a normal shell's Ctrl-C, not Kill/SIGKILL.
	env.SetInterruptHandler(func() { cmd.Process.Signal(os.Interrupt) })
	defer env.SetInterruptHandler(nil)
	_ = cmd.Wait() // non-zero exit is ordinary data, not a Go-level error here
	code := cmd.ProcessState.ExitCode()
	env.SetLastExitCode(&code)

	if sink != nil {
		sink(stderrBuf.Bytes())
	}
	return value.Bytes(stdout.Bytes()), nil
}

// jobWaitStatus is the subset of job.Status this function (and
// namespace.go's recordProxyJobAsync) needs from the wait file's JSON —
// a local, minimal decode rather than pulling in job.Status itself (eval
// doesn't otherwise depend on package job; only on the namespace files
// any 9P client would see).
type jobWaitStatus struct {
	State    string `json:"state"`
	Err      string `json:"error"`
	ExitCode *int   `json:"exit_code"`
	Signal   string `json:"signal"`
}

// runExternalViaJob is runExternalDirect's job-tracked equivalent: the
// same clone/argv/stdin/ctl-start sequence evalBackground uses, but
// blocks on wait before returning instead of handing back a live
// record. A job that fails to start (job.StateFailed — its status
// carries the exec.Start error, since the ctl "start" Write itself
// never fails for this case, only the job's terminal status does)
// becomes a value.ErrorVal, matching runExternalDirect's
// exec.Start()-failure handling exactly, so kyu code can't tell which
// path ran from a bad-command-name failure alone.
func runExternalViaJob(env *Env, name string, args []string, in value.Value) (value.Value, error) {
	namespace := env.Namespace()
	jobRoot := env.JobRoot()
	tsStart := time.Now()
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "9sh", "")
	if err != nil {
		return nil, err
	}
	clone, err := openFile(ctx, root, p9.OREAD, jobPath(jobRoot, "clone")...)
	if err != nil {
		return nil, fmt.Errorf("%%%s: %w (is %s bound?)", name, err, jobPathStr(jobRoot))
	}
	idBytes, err := readAllFile(ctx, clone)
	if err != nil {
		return nil, fmt.Errorf("%%%s: reading job id: %w", name, err)
	}
	clone.Close()
	id := strings.TrimSpace(string(idBytes))

	argv := append([]string{name}, args...)
	argvFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "argv")...)
	if err != nil {
		return nil, err
	}
	if _, err := argvFile.Write(ctx, 0, []byte(strings.Join(argv, "\n"))); err != nil {
		return nil, fmt.Errorf("%%%s: writing argv: %w", name, err)
	}
	argvFile.Close()

	// A prior cd(...) overrides the job's default cwd (its own process's
	// os.Getwd(), see job.New) — only written when set, matching argv's
	// "small config file written once before ctl start" shape.
	if cwd := env.Cwd(); cwd != "" {
		cwdFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "cwd")...)
		if err != nil {
			return nil, err
		}
		if _, err := cwdFile.Write(ctx, 0, []byte(cwd)); err != nil {
			return nil, fmt.Errorf("%%%s: writing cwd: %w", name, err)
		}
		cwdFile.Close()
	}

	// The job protocol's "env" file is already fully wired (job.go's
	// startSubprocess sets cmd.Env from it) — the only new part here is
	// populating it from /env's current contents (setenv/getenv's
	// backing store) instead of leaving it unwritten, which left every
	// job silently inheriting os/exec's own default. A nil slice (no
	// /env bound — mainly tests that don't go through cmd/9sh's full
	// bootstrap) skips the write entirely, so the job's own env stays
	// unset and still inherits normally, unchanged from before this.
	if envVars, err := envSlice(ctx, namespace); err != nil {
		return nil, fmt.Errorf("%%%s: reading /env: %w", name, err)
	} else if envVars != nil {
		envFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "env")...)
		if err != nil {
			return nil, err
		}
		if _, err := envFile.Write(ctx, 0, []byte(strings.Join(envVars, "\n"))); err != nil {
			return nil, fmt.Errorf("%%%s: writing env: %w", name, err)
		}
		envFile.Close()
	}

	ctlFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "ctl")...)
	if err != nil {
		return nil, err
	}
	if _, err := ctlFile.Write(ctx, 0, []byte("start")); err != nil {
		return nil, fmt.Errorf("%%%s: starting job: %w", name, err)
	}
	ctlFile.Close()

	// stdin is written only after start, not before: it's a real
	// io.Pipe() (synchronous, unbuffered), and nothing reads from it
	// until the process is actually running and os/exec's internal
	// stdin-forwarding goroutine begins draining it — a write attempted
	// before ctl start would deadlock waiting for a reader that doesn't
	// exist yet.
	stdinFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "stdin")...)
	if err != nil {
		return nil, err
	}
	if in != nil {
		if _, err := stdinFile.Write(ctx, 0, renderForExternal(in)); err != nil {
			return nil, fmt.Errorf("%%%s: writing stdin: %w", name, err)
		}
	}
	stdinFile.Close() // EOF regardless of whether anything was written — see job/job_test.go's note

	// A -repl Ctrl-C between here and wait returning should interrupt
	// this job, not the whole shell — see Env.SetInterruptHandler's doc
	// comment. "signal INT" (Job.Ctl's real-SIGINT path, job.go) rather
	// than "kill"/SIGKILL, matching what Ctrl-C actually sends in a
	// normal shell so the child can handle it gracefully. Reopens the
	// ctl file fresh each call rather than keeping the one already
	// closed above (line ~171) — this fires rarely, if ever, so there's
	// no reason to hold a handle open for the job's entire runtime just
	// for it.
	env.SetInterruptHandler(func() {
		ctlFile, err := openFile(ctx, root, p9.OWRITE, jobPath(jobRoot, id, "ctl")...)
		if err != nil {
			return
		}
		defer ctlFile.Close()
		ctlFile.Write(ctx, 0, []byte("signal INT"))
	})
	defer env.SetInterruptHandler(nil)

	waitFile, err := openFile(ctx, root, p9.OREAD, jobPath(jobRoot, id, "wait")...)
	if err != nil {
		return nil, err
	}
	waitBytes, err := readAllFile(ctx, waitFile)
	waitFile.Close()
	if err != nil {
		return nil, fmt.Errorf("%%%s: waiting: %w", name, err)
	}
	var st jobWaitStatus
	if err := json.Unmarshal(waitBytes, &st); err != nil {
		return nil, fmt.Errorf("%%%s: decoding job status: %w", name, err)
	}

	// Unlike evalBackground (which never waits, so has no terminal status
	// in hand at all), runExternalViaJob already blocked on wait above —
	// record synchronously here with the real result, whatever it was,
	// rather than spawning a second goroutine to re-derive what's already
	// known.
	if host, ok := isProxyJobRoot(jobRoot); ok {
		if rec := env.ProxyRecorder(); rec != nil {
			remoteID, _ := strconv.Atoi(id)
			rec(host, remoteID, argv, tsStart, time.Now(), st.ExitCode, st.Signal)
		}
	}

	if st.State == "failed" {
		return value.ErrorVal{Msg: fmt.Sprintf("%%%s: %s", name, st.Err)}, nil
	}
	env.SetLastExitCode(st.ExitCode) // see Env.SetLastExitCode's doc comment

	stdoutFile, err := openFile(ctx, root, p9.OREAD, jobPath(jobRoot, id, "stdout")...)
	if err != nil {
		return nil, err
	}
	out, err := readAllFile(ctx, stdoutFile)
	stdoutFile.Close()
	if err != nil {
		return nil, fmt.Errorf("%%%s: reading stdout: %w", name, err)
	}

	// The job's stderr is captured into its own growBuf (job.go), same as
	// stdout, rather than inherited live from the terminal — so unlike
	// runExternalDirect (which wires cmd.Stderr = os.Stderr and gets it for
	// free), it has to be explicitly read back and forwarded here. Without
	// this, stderr silently vanishes for the common bare-%cmd case: nothing
	// else reads or returns it, and there's no job handle in the caller's
	// hands to fetch it from afterward.
	//
	// Forwarding target depends on Env.ExternalOutputSink (see its own doc
	// comment): a direct os.Stderr.Write here used to be unconditional,
	// which — because this function is the path every foreground %cmd
	// actually takes once a namespace is attached, i.e. always inside
	// replui's TUI — corrupted the TUI's own screen: replui owns the
	// terminal via a diffed cell renderer, and a raw write outside that
	// renderer's own bookkeeping desyncs "what's on screen" from reality.
	stderrFile, err := openFile(ctx, root, p9.OREAD, jobPath(jobRoot, id, "stderr")...)
	if err != nil {
		return nil, err
	}
	errOut, err := readAllFile(ctx, stderrFile)
	stderrFile.Close()
	if err != nil {
		return nil, fmt.Errorf("%%%s: reading stderr: %w", name, err)
	}
	if sink := env.ExternalOutputSink(); sink != nil {
		sink(errOut)
	} else {
		os.Stderr.Write(errOut)
	}

	return value.Bytes(out), nil
}

// checkNamespaceOnlyPath guards the "no FUSE" boundary (see README's
// Design section): a Path that resolves inside the namespace but not on
// the real filesystem is invisible to a legacy binary, which will do a
// plain OS-level open() on the literal string. Silently letting that
// through means either a confusing ENOENT from inside someone else's
// binary, or worse, a coincidental hit on an unrelated real file at the
// same literal path.
//
// It only fires when the path resolves in the namespace — an ordinary
// real-path typo (e.g. %cat /etc/hosst) doesn't exist on disk either,
// but also doesn't resolve in the namespace, so it falls through
// unchanged and gets the external tool's own "no such file" error, not
// this hint. That asymmetry is deliberate: this is a guardrail for one
// specific, identifiable mistake, not a general path-existence check.
//
// Returned as a *value.ErrorVal (nil if nothing's wrong) rather than a
// Go error, matching runExternal's existing convention that "the
// process never got to start" is an in-stream kyu failure, not a hard
// abort — see runExternal's doc comment.
func checkNamespaceOnlyPath(env *Env, sigil, name string, i int, p value.Path) *value.ErrorVal {
	if !resolvesInNamespaceOnly(env, p) {
		return nil
	}
	return &value.ErrorVal{Msg: fmt.Sprintf(
		"%s%s: argument %d (%s) is a namespace path, not a real filesystem path — legacy binaries can't see the namespace directly (no FUSE); use checkout(%s, closure) to get a real path first",
		sigil, name, i, p, p)}
}

// resolvesInNamespaceOnly reports whether p resolves inside env's
// namespace but not on the real filesystem — the boolean core of
// checkNamespaceOnlyPath's guard, factored out so runExternalFullscreen
// (fullscreen.go) can reuse the same "is this namespace-only" test to
// decide when to materialize a Path argument via checkout instead of
// erroring.
func resolvesInNamespaceOnly(env *Env, p value.Path) bool {
	namespace := env.Namespace()
	if namespace == nil {
		return false
	}
	if _, err := os.Stat(string(p)); err == nil {
		return false // a real path -- nothing to warn about
	}
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "9sh", "")
	if err != nil {
		return false // attach failures surface elsewhere already
	}
	if _, err := walkAll(ctx, root, splitPath(string(p))); err != nil {
		return false // not in the namespace either -- an ordinary bad path
	}
	return true
}

func argString(v value.Value) (string, error) {
	switch x := v.(type) {
	case value.String:
		return string(x), nil
	case value.Path:
		return string(x), nil
	case value.Int, value.Float, value.Bool, value.Duration:
		return x.String(), nil
	case value.Bytes:
		return string(x), nil
	default:
		return "", fmt.Errorf("cannot use a %s as a command argument", v.Kind())
	}
}

// renderForExternal converts a piped-in kyu value to bytes for a legacy
// process's stdin. Bytes/String pass through raw; a Table (a List of
// Records) renders one tab-separated line per row; this is a deliberately
// simple placeholder — the real NRL/NRF wire format lands with the
// structured-record serialization work, not required for Phase 1.
func renderForExternal(v value.Value) []byte {
	switch x := v.(type) {
	case value.Bytes:
		return []byte(x)
	case value.String:
		return []byte(string(x) + "\n")
	case *value.List:
		var buf bytes.Buffer
		for _, row := range x.Elems {
			if rec, ok := row.(*value.Record); ok {
				for i, k := range rec.Keys() {
					if i > 0 {
						buf.WriteByte('\t')
					}
					fv, _ := rec.Get(k)
					buf.WriteString(fv.String())
				}
			} else {
				buf.WriteString(row.String())
			}
			buf.WriteByte('\n')
		}
		return buf.Bytes()
	default:
		return []byte(x.String() + "\n")
	}
}
