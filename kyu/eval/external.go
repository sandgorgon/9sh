package eval

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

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
func runExternal(p *pipeline, x *ast.ExternalCall, in value.Value, env *Env) (value.Value, error) {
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
		if path, ok := v.(value.Path); ok && !native {
			if bad := checkNamespaceOnlyPath(env, "%", name, i, path); bad != nil {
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
		return startCommand(p, env, name, append([]string{name}, args...), in)
	}
	if in != nil {
		if in, err = p.collect(in); err != nil {
			return nil, err
		}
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
			buf.Write(renderItem(row))
		}
		return buf.Bytes()
	default:
		return []byte(x.String() + "\n")
	}
}

// renderItem is one item of a list, or of a stream, as a line of text.
func renderItem(v value.Value) []byte {
	rec, ok := v.(*value.Record)
	if !ok {
		return []byte(v.String() + "\n")
	}
	var buf bytes.Buffer
	for i, k := range rec.Keys() {
		if i > 0 {
			buf.WriteByte('\t')
		}
		fv, _ := rec.Get(k)
		buf.WriteString(fv.String())
	}
	buf.WriteByte('\n')
	return buf.Bytes()
}
