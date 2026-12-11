// Command 9sh is the shell's entry point: a real terminal launches
// package replui's single-screen interactive TUI (a native kyu REPL
// with live syntax highlighting, history search, and Tab completion);
// piped/non-terminal stdin falls back to a line-based REPL; a script
// argument runs headlessly either way. All three share one bootstrap
// and one kyu evaluation environment, so kyu code behaves identically
// regardless of how it's reached — see bootstrap. For a real multi-pane
// terminal (several 9sh sessions, or 9sh alongside a shell, side by
// side), see github.com/sandgorgon/9mux — that used to be part of this
// binary (package pane, removed in the same change that added
// package replui); see replui's own doc comment and 9mux's README for
// the full split rationale.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	auth "github.com/sandgorgon/9auth"
	"github.com/sandgorgon/9p/examples/dirfs"
	"github.com/sandgorgon/9p/server"
	"github.com/sandgorgon/tui/term"
	"github.com/sandgorgon/tui/tui"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/config"
	"github.com/sandgorgon/9sh/dotfiles"
	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/eval"
	"github.com/sandgorgon/9sh/kyu/parser"
	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/9sh/nsfs"
	"github.com/sandgorgon/9sh/remote"
	"github.com/sandgorgon/9sh/replui"
	"github.com/sandgorgon/9sh/session"
)

// version is overridden at build time via
// -ldflags "-X main.version=vX.Y.Z" (see .github/workflows/release.yml),
// matching 9vcs's own convention — "dev" for a plain `go build`/`go run`.
var version = "dev"

func main() {
	os.Exit(run())
}

// run is main's actual body, returning an exit code instead of calling
// os.Exit directly — os.Exit skips deferred functions, and the session
// recorder's Close (its final checkpoint flush, "shell exit" being one
// of its three checkpoint triggers) must run on every exit path, not
// just a clean one.
func run() int {
	forceRepl := flag.Bool("repl", false,
		"use the line-based REPL even when a real terminal is available (default: the interactive TUI)")
	listenAddr := flag.String("listen", "",
		"serve this shell's own namespace over mutual TLS on addr (host:port), so another 9sh can bind it at /n/<host> and run @host{} blocks against it — see package remote")
	listenUnixPath := flag.String("listen-unix", "",
		"serve this shell's own namespace over a Unix socket at path, restricted to this process's own UID — no TLS/9auth involved, for same-machine consumers (another local 9sh, or any 9P-aware app) — see remote.ListenUnix")
	listenRoot := flag.String("listen-root", "/",
		"with -listen, serve only this namespace path (as the peer's \"/\") instead of the whole namespace, which includes /env and /jobs; -listen-unix is unaffected, since local tools reach the whole namespace through it")
	listenRO := flag.Bool("listen-ro", false,
		"with -listen, refuse every write from a peer: they can read what -listen-root exposes but never change it")
	serveOnly := flag.Bool("serve", false,
		"no prompt: start up as usual (config, dotfiles, binds), then only serve this namespace on -listen and/or -listen-unix until stopped (SIGINT or SIGTERM; SIGHUP is ignored). Logs to stderr; never reads stdin")
	showVersion := flag.Bool("version", false, "print the 9sh version and exit")
	program := flag.String("c", "",
		"run the kyu `program` given here instead of a script file, then exit with its status; any arguments after it become its args")
	showFingerprint := flag.Bool("fingerprint", false,
		"print this install's 9auth fingerprint and exit (creating the identity on first use) — what a server lists in its ~/.config/9/authorized-peers to let this 9sh -listen peer in")
	flag.Parse()
	programSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "c" {
			programSet = true
		}
	})

	if *showVersion {
		fmt.Println("9sh " + versionString())
		return 0
	}
	if *showFingerprint {
		id, err := auth.Load()
		if err != nil {
			fmt.Fprintln(os.Stderr, "9sh: -fingerprint:", err)
			return 1
		}
		fmt.Println(id.Fingerprint())
		return 0
	}

	// sessionDir (bootstrap's third return) fed the old pane
	// multiplexer's "+ history" button — package replui has no
	// equivalent (see 9mux's own 9P-browsing pane for where that
	// capability's heading), so it's unused here now; bootstrap's own
	// signature is otherwise untouched (session history recording via
	// recorder is unrelated to reading it back for display).
	if *listenAddr == "" && (*listenRoot != "/" || *listenRO) {
		fmt.Fprintln(os.Stderr, "9sh: -listen-root/-listen-ro only apply to -listen")
		return 2
	}
	if !strings.HasPrefix(*listenRoot, "/") {
		fmt.Fprintf(os.Stderr, "9sh: -listen-root: %q is not an absolute namespace path\n", *listenRoot)
		return 2
	}
	if programSet && *forceRepl {
		fmt.Fprintln(os.Stderr, "9sh: -c runs a program and exits; drop -repl")
		return 2
	}
	if *serveOnly {
		switch {
		case *listenAddr == "" && *listenUnixPath == "":
			fmt.Fprintln(os.Stderr, "9sh: -serve needs something to serve on: -listen host:port and/or -listen-unix path")
			return 2
		case *forceRepl || programSet || len(flag.Args()) > 0:
			fmt.Fprintln(os.Stderr, "9sh: -serve runs no prompt or script; drop -repl, -c and any script argument")
			return 2
		}
		remote.Logf = serveLogf
	}
	env, recorder, _, envScratchDir, listeners := bootstrap(*listenAddr, *listenUnixPath, listenOpts{root: *listenRoot, readOnly: *listenRO})
	if recorder != nil {
		defer recorder.Close()
	}
	if envScratchDir != "" {
		defer os.RemoveAll(envScratchDir)
	}

	if *serveOnly {
		return serve(env, listeners, *listenAddr, *listenUnixPath)
	}

	if programSet {
		return runProgram(*program, flag.Args(), env)
	}
	if args := flag.Args(); len(args) > 0 {
		src, err := os.ReadFile(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return runProgram(string(src), args[1:], env)
	}

	if !*forceRepl && term.IsTerminal(os.Stdin) {
		if err := runTUI(env); err != nil {
			fmt.Fprintln(os.Stderr, "9sh:", err)
			return 1
		}
		return 0
	}

	repl(env)
	return 0
}

// bootstrap wires up 9sh's namespace, its job manager, and (best-effort)
// session history, returning the shared kyu evaluation environment used
// by every mode (script, line REPL, and replui's own single-screen TUI)
// so kyu code behaves identically no matter how it's reached. The
// returned *session.Recorder is nil if session history isn't available
// this run (no 9vcs on PATH, no writable home directory, ...) — that's
// never fatal to starting the shell at all, only to the history feature
// itself; the returned dir is still worth returning even then, since it
// may hold real history from an earlier run when 9vcs *was* available —
// reading it back is pure disk I/O, no 9vcs needed (no caller currently
// reads it back — package replui has no session-history view, unlike
// the old pane package's session-viewer pane; see 9mux's own README for
// where that capability is headed).
// listenOpts narrows what the -listen (network) listener serves; its zero
// value serves the whole namespace read-write, as -listen always did.
type listenOpts struct {
	root     string // namespace path served as the peer's "/"; "" or "/" = everything
	readOnly bool
}

func bootstrap(listenAddr, listenUnixPath string, lo listenOpts) (*eval.Env, *session.Recorder, string, string, []net.Listener) {
	namespace := nsfs.New()
	mgr := job.NewManager()
	var listeners []net.Listener
	// Bootstrap binds: 9sh's own Go-level setup, not something kyu's
	// `bind` (which only reshapes what's already in the namespace) can
	// do — see ns.Namespace.BindFS's doc.
	if err := namespace.BindFS(job.New(mgr), "", "/jobs", ns.Replace); err != nil {
		fmt.Fprintln(os.Stderr, "9sh: bootstrapping /jobs:", err)
		os.Exit(1)
	}
	// /local exposes the real launch directory — a placeholder default,
	// not a settled namespace-layout convention — so there's something
	// checkout-able (and browsable) out of the box.
	if cwd, err := os.Getwd(); err == nil {
		if fs, err := ns.NewDirFS(cwd); err == nil {
			namespace.BindFS(fs, "", "/local", ns.Replace)
		}
	}

	if listenAddr != "" {
		// Serving lasts for the shell's own lifetime; the listeners are
		// returned so -serve can close them on a clean shutdown (which
		// also removes the Unix socket file).
		var served server.FileSystem = namespace
		if (lo.root != "" && lo.root != "/") || lo.readOnly {
			served = namespace.Subtree(lo.root, lo.readOnly)
		}
		l, err := remote.Listen(context.Background(), listenAddr, served)
		if err != nil {
			fmt.Fprintln(os.Stderr, "9sh: -listen:", err)
			os.Exit(1)
		}
		listeners = append(listeners, l)
	}
	if listenUnixPath != "" {
		l, err := remote.ListenUnix(context.Background(), listenUnixPath, namespace)
		if err != nil {
			fmt.Fprintln(os.Stderr, "9sh: -listen-unix:", err)
			os.Exit(1)
		}
		listeners = append(listeners, l)
		// Exported into this process's own environment (not set per-job)
		// so every subprocess job inherits it via os/exec's ordinary
		// "nil Cmd.Env means inherit the current environment" default —
		// mirrors SSH_AUTH_SOCK: a job 9sh itself spawns (e.g. 9ed) can
		// dial straight back into its own parent's namespace with zero
		// configuration, no well-known path needed. A job whose kyu
		// script explicitly sets its own env opts out of this the same
		// way it opts out of the rest of the inherited environment.
		//
		// Named with a leading underscore, not "9SH_...": a POSIX shell
		// variable name can't start with a digit, so "9SH_UNIX_SOCK"
		// would be unreferenceable as $9SH_UNIX_SOCK from any spawned
		// sh/bash job (bash parses "$9" as a positional parameter,
		// leaving "SH_UNIX_SOCK" as trailing literal text) — caught
		// before shipping by checking the name actually expands in sh.
		os.Setenv("_9SH_UNIX_SOCK", listenUnixPath)
	}

	// /env exposes this process's environment as real namespace files —
	// Plan 9's own convention (env vars are files under /env), not a
	// hidden getenv/setenv side-table — via the same dirfs-over-a-real-
	// directory trick /local above already uses. Seeded from os.Environ()
	// (after _9SH_UNIX_SOCK above, so a job reading /env still inherits
	// it) so %cmd subprocesses keep inheriting PATH/HOME/etc by
	// default exactly as before this existed — see kyu/eval's envSlice,
	// which %cmd now builds its environment from instead of the
	// os/exec "nil Cmd.Env" implicit-inherit default. Ephemeral by
	// design, like Plan 9's own tmpfs-backed /env: cleaned up via
	// envScratchDir's caller-side defer, not meant to persist across runs.
	envScratchDir, err := os.MkdirTemp("", "9sh-env-*")
	if err == nil {
		for _, kv := range os.Environ() {
			if name, value, ok := strings.Cut(kv, "="); ok {
				os.WriteFile(filepath.Join(envScratchDir, name), []byte(value), 0600)
			}
		}
		if fs, err := dirfs.New(envScratchDir); err == nil {
			namespace.BindFS(fs, "", "/env", ns.Replace)
		}
	} else {
		envScratchDir = ""
	}

	// /config exposes 9sh's own settings (starting with
	// fullscreen_programs — see kyu/eval/fullscreen.go) as a real,
	// checkout-able namespace path, same dirfs-over-a-real-directory
	// trick as /local and /env above. EnsureDefault seeds config.ky with
	// sensible defaults on a fresh install without ever overwriting an
	// existing one.
	if err := config.EnsureDefault(); err == nil {
		if dir, err := config.Dir(); err == nil {
			if fs, err := dirfs.New(dir); err == nil {
				namespace.BindFS(fs, "", "/config", ns.Replace)
			}
		}
	}

	// /ns describes this namespace's own binds (binds, binds.json) — see
	// nsfs.BindsFS. It reads the live namespace on every open, so where it
	// sits in this sequence doesn't affect what it reports.
	if err := namespace.BindFS(nsfs.NewBindsFS(namespace), "", "/ns", ns.Replace); err != nil {
		fmt.Fprintln(os.Stderr, "9sh: bootstrapping /ns:", err)
		os.Exit(1)
	}

	recorder, sessionDir := bootstrapSession(mgr)
	// /session exposes session history the same dirfs-over-a-real-
	// directory way /local, /env, and /config do — sessionDir is "" only
	// when bootstrapSession's os.UserHomeDir itself failed (see its own
	// doc comment), in which case there's no real directory to bind at
	// all. MkdirAll here (dirfs.New requires the directory to already
	// exist, unlike config.EnsureDefault's own mkdir) means /session is
	// bound unconditionally whenever a home directory exists, even on a
	// fresh install that has never had `9vcs` on PATH: reading past
	// history back is plain disk I/O, no 9vcs needed, and a directory
	// session.New's own ensureRepo hasn't touched yet is just an empty
	// history/-less /session until 9vcs becomes available and records
	// something into it. This is what lets a generic 9P-browsing tool
	// (see github.com/sandgorgon/9mux) reach session history the same
	// way it already reaches /jobs and /local, rather than needing its
	// own bespoke session-viewer pane — see that project's README for
	// the design this completes.
	if sessionDir != "" {
		if err := os.MkdirAll(sessionDir, 0755); err == nil {
			if fs, err := dirfs.New(sessionDir); err == nil {
				namespace.BindFS(fs, "", "/session", ns.Replace)
			}
		}
	}
	if recorder != nil {
		// Persist every bind/unbind from here on. Registered after the last
		// Go-level bootstrap bind (/session, above) on purpose: those are
		// the same every run and not what a "what was my namespace"
		// question is after; the startup configs and everything typed
		// afterwards are.
		namespace.OnBind(func(e ns.LogEntry) {
			ts, err := time.Parse(time.RFC3339, e.Time)
			if err != nil {
				ts = time.Now()
			}
			recorder.RecordBind(session.BindRecord{
				TS: ts, Seq: e.Seq, Op: e.Op, Dst: e.Dst, Src: e.Src, Disp: e.Disp, RO: e.RO,
			})
		})
	}
	env := eval.NewGlobalEnv(namespace)
	// The Go value backing /jobs above, not just its namespace path: an
	// in-process background job (arbitrary kyu code via `&`, not %cmd)
	// needs the concrete *job.Manager to call AllocInproc on, since a
	// live Go closure can't be carried across the abstract 9P File
	// interface the way argv bytes can — see evalBackgroundInproc's own
	// doc comment. %cmd & is unaffected; it still only ever reaches
	// /jobs through the namespace, same as always.
	env.SetLocalJobManager(mgr)
	if recorder != nil {
		// The local-side half of @host{} session recording: the remote
		// peer's own Recorder (if it has one) already logs an ordinary
		// entry for the job in its own history, on its own side — this
		// hook is what appends "I ran X on host Y" to *this* shell's
		// history too. See session.Recorder.RecordProxy's doc comment.
		env.SetProxyRecorder(func(host string, remoteID int, argv []string, tsStart, tsEnd time.Time, exitCode *int, signal string) {
			recorder.RecordProxy(session.ProxyJob{
				Host: host, RemoteID: remoteID, Argv: argv,
				TSStart: tsStart, TSEnd: tsEnd, Exit: exitCode, Signal: signal,
			})
		})
	}
	// sourceStartupConfig is registered on env before its first run below
	// so source_config()/reset_config() (kyu/eval/source.go) call this
	// exact same sequence -- one place that knows what "the startup
	// configs" are, not a duplicated copy of it.
	sourceStartupConfig := func(e *eval.Env) {
		// config.Load runs before dotfiles.Load: config.ky's defaults
		// (e.g. fullscreen_programs) should already be in scope by the
		// time common.ky/hosts/<hostname>.ky run, so they can extend
		// rather than having to redeclare them whole
		// (fullscreen_programs := fullscreen_programs + ["mytool"]).
		config.Load(e)
		// Loaded last, once /jobs, /local, -listen, session history, and
		// /config are all already wired up: common.ky/hosts/<hostname>.ky
		// may reasonably want to bind, dial, or background jobs of their
		// own.
		dotfiles.Load(e)
	}
	env.SetSourceConfig(sourceStartupConfig)
	sourceStartupConfig(env)
	return env, recorder, sessionDir, envScratchDir, listeners
}

// bootstrapSession sets up ~/.config/9/session and attaches it to mgr's
// OnFinish hook, so every job that reaches a terminal state — whether
// backgrounded via kyu's `&` or a synchronous foreground %cmd routed
// through /jobs — gets a history line for free (see package session's
// doc comment). Any failure here (no 9vcs on PATH, no home directory, a
// 9vcs error) is printed once and otherwise ignored: session history is
// a feature 9sh can run perfectly well without, not a startup
// requirement. The returned dir is "" only when os.UserHomeDir itself
// failed (nothing meaningful to read); any other failure (no 9vcs on
// PATH in particular) still returns the real dir, since reading past
// history back doesn't need 9vcs at all.
func bootstrapSession(mgr *job.Manager) (*session.Recorder, string) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "9sh: session history disabled:", err)
		return nil, ""
	}
	host, err := os.Hostname()
	if err != nil {
		host = "unknown-host"
	}
	dir := filepath.Join(home, ".config", "9", "session")
	rec, err := session.New(dir, host)
	if err != nil {
		fmt.Fprintln(os.Stderr, "9sh: session history disabled:", err)
		return nil, dir
	}
	rec.Attach(mgr)
	return rec, dir
}

// mouse reporting isn't on by default — tui.App.Run doesn't enable it
// itself (not every app wants click-to-focus), the same convention
// every tui example that wants clicks follows. Bracketed paste (mode
// 2004) is the same story — tui's own input.Decoder already parses it
// into a PasteEvent (see kyu-repl's HandleEvent, the first consumer),
// it just isn't turned on for the caller automatically.
const (
	enableMouse  = "\x1b[?1000h\x1b[?1006h"
	disableMouse = "\x1b[?1000l\x1b[?1006l"

	enablePaste  = "\x1b[?2004h"
	disablePaste = "\x1b[?2004l"
)

// runTUI launches package replui's single-screen interactive TUI as
// 9sh's primary interactive experience — a native kyu REPL (sharing env
// with every other mode via bootstrap) with live syntax highlighting,
// Ctrl-R history search, and Tab completion; see replui's own doc
// comment for why it's still a real tui.Model rather than a bare
// widget (the built-in help overlay and the fullscreen-%cmd handoff
// both need something above the REPL widget itself in the tree).
func runTUI(env *eval.Env) error {
	// Direct stdio inheritance for a fullscreen %cmd (see
	// runExternalFullscreen) would race tui.App.Run's own raw-mode stdin
	// reader for every keystroke and write into a screen buffer the TUI
	// still thinks it owns -- see Env.SetPassthroughBlocked's doc
	// comment. Inside the TUI, a fullscreen command instead goes through
	// the checkout-and-pty-handoff path (package replui), which this
	// setting doesn't affect; this only guards the fallback case where
	// no fullscreen handler is registered at all (a nil w.env in a
	// bare-widget test, e.g.).
	env.SetPassthroughBlocked("no fullscreen handler registered — run this from 9sh's plain REPL (-repl) or a script instead")

	app := tui.NewApp(replui.New(env), 80, 24) // Run resizes to the real terminal size on start
	defer app.Close()

	fmt.Print(enableMouse)
	defer fmt.Print(disableMouse)
	fmt.Print(enablePaste)
	defer fmt.Print(disablePaste)

	return app.Run()
}

// scriptArgsList builds the kyu-visible `args` value from a script's
// own argv (everything after the script path itself, flag.Args()[1:]).
func scriptArgsList(scriptArgs []string) *value.List {
	out := make([]value.Value, len(scriptArgs))
	for i, a := range scriptArgs {
		out[i] = value.String(a)
	}
	return value.NewList(out)
}

// runSource parses and evaluates src, reporting whether it succeeded,
// and, if exit()/quit() stopped it, that call's signal (its status and
// reason) — which counts as ok, since ending early on purpose isn't a
// failure of the source itself; the caller decides what the status
// means.
func runSource(src string, env *eval.Env) (ok bool, exit *eval.ExitSignal) {
	v, ok, exit := evalSource(src, env)
	if v != nil && v.Kind() != "null" {
		printResult(v)
	}
	return ok, exit
}

// evalSource is runSource without printing the final value: it returns
// it (nil after a parse error, runtime error or exit) so runProgram can
// treat a final error value as a failure. What a final pipe or command
// produces is printed here, though, as it is produced, and the value is
// then Null.
func evalSource(src string, env *eval.Env) (v value.Value, ok bool, exit *eval.ExitSignal) {
	// Covers both whole programs (runProgram: a script file or -c) and
	// the plain line REPL's per-line parse (repl(), below) -- native_programs (see
	// kyu/eval's IsNativeProgram) is already loaded into env by the time
	// either reaches here, since config.Load/dotfiles.Load both run
	// during bootstrap before main ever calls runSource.
	p := parser.New(src, parser.WithNativeProgramLookup(func(name string) bool {
		return eval.IsNativeProgram(env, name)
	}))
	prog := p.ParseProgram()
	if errs := p.Errors(); len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, e)
		}
		return nil, false, nil
	}
	out := eval.NewTextOutput(os.Stdout)
	v, err := eval.EvalTo(prog, env, out)
	out.EndLine()
	if sig, ok := eval.AsExit(err); ok {
		return nil, true, &sig
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return nil, false, nil
	}
	return v, true, nil
}

// runProgram runs a whole kyu program, from a script file or -c, and
// returns the exit status: args are kyu-visible as `args` (a List of
// String), so `9sh script.ky foo bar` and `9sh -c PROGRAM foo bar` both
// see args = ["foo", "bar"]. exit()/quit() ends the program early with
// its own status, and exit("reason") also prints the reason -- see
// eval's biExit. A parse error or a runtime error is status 1, and so is
// a final value that is an error: it is printed to stderr, not stdout,
// so a caller sees the failure in the status and not in the output.
// Error values from earlier statements are still ordinary values.
func runProgram(src string, args []string, env *eval.Env) int {
	env.Define("args", scriptArgsList(args))
	v, ok, exit := evalSource(src, env)
	if e, isErr := v.(value.ErrorVal); isErr {
		fmt.Fprintln(os.Stderr, e.String())
		return 1
	}
	if v != nil && v.Kind() != "null" {
		printResult(v)
	}
	if exit != nil {
		if exit.Reason != "" {
			fmt.Fprintln(os.Stderr, exit.Reason)
		}
		return exit.Code
	}
	if !ok {
		return 1
	}
	return 0
}

// printResult prints a top-level evaluation result. Bytes is special-cased:
// value.Bytes.String() deliberately stays a "<N bytes>" summary everywhere
// else (a record/table field showing full %cmd output inline would be
// unreadable), but a bare %cmd at the REPL is exactly the case where a real
// shell would just show you the output — so here, and only here, the raw
// content is written directly instead of going through the summary.
func printResult(v value.Value) {
	if b, ok := v.(value.Bytes); ok {
		os.Stdout.Write(b)
		if len(b) > 0 && b[len(b)-1] != '\n' {
			fmt.Println()
		}
		return
	}
	fmt.Println(v.String())
}

// repl reads statements from stdin, accumulating lines until every
// bracket/brace/paren opened so far is closed — a closure body like
// `{ |j|\n  j.status == "running"\n}` spans several lines, so a strict
// line-at-a-time reader would misparse it mid-statement. This is the
// fallback for non-interactive/piped stdin (runTUI needs a real raw-
// mode terminal) or an explicit -repl; replui's own kyu-repl widget
// uses the same parser.BracketDepth check for the TUI.
// repl's stdin loop is a bare bufio.Scanner — no raw mode, nothing else
// ever reads os.Stdin — so unlike the TUI (see Env.SetPassthroughBlocked's
// doc comment), a Ctrl-C here is a real OS SIGINT, delivered
// asynchronously regardless of what the process is doing. signal.Notify
// below overrides Go's default "kill the process" disposition for it:
// this goroutine forwards each SIGINT to whatever foreground %cmd
// currently has an interrupt handler registered (see
// Env.SetInterruptHandler), or does nothing if nothing's running —
// matching a normal shell's "Ctrl-C at an idle prompt does nothing."
func repl(env *eval.Env) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	go func() {
		for range sigCh {
			if h := env.InterruptHandler(); h != nil {
				h()
			}
			// A real Ctrl-C reaches a spinning pure-kyu loop or
			// unbounded recursion through here -- InterruptHandler
			// above is only ever set for a blocked foreground %cmd
			// (see Env.SetInterruptHandler's doc comment), so a bare
			// `while true {}` needs this second, independent signal
			// instead (see Env.SetCancelContext's doc comment). Both
			// are tried unconditionally; calling whichever is nil, or
			// already fired, is a harmless no-op. This goroutine
			// already runs independent of whatever runSource is doing
			// below on the main goroutine -- that's exactly why
			// InterruptHandler already worked for a foreground %cmd.
			if fn := env.CancelFunc(); fn != nil {
				fn()
			}
		}
	}()

	scanner := bufio.NewScanner(os.Stdin)
	var buf string
	prompt := "9sh> "

	fmt.Print(prompt)
	for scanner.Scan() {
		buf += scanner.Text() + "\n"

		if parser.BracketDepth(buf) > 0 {
			fmt.Print("...  ")
			continue
		}

		if trimmedNonEmpty(buf) {
			// Registered for the duration of this one call so the
			// SIGINT-forwarding goroutine above can actually stop a
			// runaway evaluation -- see its own comment and
			// Env.SetCancelContext's doc comment. Cleared right after,
			// same as replui/kyurepl.go's submit() does for the TUI:
			// a SIGINT arriving after runSource has already returned
			// is a harmless no-op (CancelFunc() will be nil by then).
			ctx, cancel := context.WithCancel(context.Background())
			env.SetCancelContext(ctx, cancel)
			_, exit := runSource(buf, env)
			env.SetCancelContext(nil, nil)
			if exit != nil {
				break
			}
		}
		buf = ""
		fmt.Print(prompt)
	}
	fmt.Println()
}

func trimmedNonEmpty(s string) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			return true
		}
	}
	return false
}
