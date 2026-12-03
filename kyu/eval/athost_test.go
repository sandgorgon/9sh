package eval

import (
	"context"
	"fmt"
	"github.com/sandgorgon/9p/examples/dirfs"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	auth "github.com/sandgorgon/9auth"
	p9 "github.com/sandgorgon/9p"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/9sh/nsfs"
	"github.com/sandgorgon/9sh/remote"
)

// TestAtHostEndToEnd exercises the whole Phase 5 desugaring in one real
// pass: dial() over a real TLS loopback connection to a second, fully
// independent 9sh-shaped namespace (its own ns.Namespace + job.Manager,
// exactly as cmd/9sh's bootstrap wires one up), bind grafting the remote
// root at /n/testhost, and @testhost { %cmd & } creating and running a job
// on the *remote* Manager purely by re-rooting job creation — no code
// under test here has any notion of "proxy job" as a distinct mechanism.
func TestAtHostEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on PATH")
	}

	// Two distinct 9auth identities, loaded sequentially into separate
	// config dirs — see remote_test.go's loadIdentity for why this can't
	// be done concurrently.
	serverDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", serverDir)
	serverID, err := auth.Load()
	if err != nil {
		t.Fatalf("server identity: %v", err)
	}

	clientDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", clientDir)
	clientID, err := auth.Load()
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}

	// Authorize the client on the server side.
	t.Setenv("XDG_CONFIG_HOME", serverDir)
	authPath, err := remote.AuthorizedPeersPath()
	if err != nil {
		t.Fatalf("authorized-peers path: %v", err)
	}
	if err := os.WriteFile(authPath, []byte(clientID.Fingerprint()+" write\n"), 0o600); err != nil {
		t.Fatalf("writing authorized-peers: %v", err)
	}

	// The "remote" 9sh: its own namespace and job manager, served over TLS.
	remoteNamespace := nsfs.New()
	if err := remoteNamespace.BindFS(job.New(job.NewManager()), "", "/jobs", ns.Replace); err != nil {
		t.Fatalf("bootstrapping remote /jobs: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := remote.Listen(ctx, "127.0.0.1:0", remoteNamespace)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	// Client side: pre-pin the server's fingerprint so dial() (run inside
	// the kyu script below, which reads os.Stdin for an unknown-peer
	// prompt) never blocks on a real prompt.
	t.Setenv("XDG_CONFIG_HOME", clientDir)
	knownPeersPath, err := auth.KnownPeersPath()
	if err != nil {
		t.Fatalf("known-peers path: %v", err)
	}
	if err := auth.RememberPeer(knownPeersPath, addr, serverID.Fingerprint()); err != nil {
		t.Fatalf("pre-pinning server fingerprint: %v", err)
	}

	env, _ := jobsEnvWithManager(t) // the client's own local namespace/job manager, for bind's target tree

	src := `h := dial("` + addr + `")
bind h, /n/testhost
j := @testhost { %sh "-c" "echo hi from remote" & }
j | wait
j`
	v := runEnv(t, src, env)
	rec, ok := v.(*value.Record)
	if !ok {
		t.Fatalf("expected a job record, got %s (%s)", v.Kind(), v.String())
	}
	statusVal, ok := rec.Get("status")
	if !ok {
		t.Fatalf("job record has no status field")
	}
	status, ok := statusVal.(*value.Record)
	if !ok {
		t.Fatalf("status is a %s, not a record", statusVal.Kind())
	}
	stateVal, _ := status.Get("state")
	if stateVal.String() != "done" {
		t.Fatalf("expected state \"done\", got %q (full status: %s)", stateVal.String(), status.String())
	}

	idVal, ok := status.Get("id")
	if !ok {
		t.Fatalf("status has no id field")
	}
	idInt, ok := idVal.(value.Int)
	if !ok {
		t.Fatalf("status.id is a %s, not an int", idVal.Kind())
	}

	// Confirm the job actually ran server-side and produced the expected
	// output — not just that the client-visible status looked right —
	// by reading its stdout directly through the bound /n/testhost tree.
	ctx2 := context.Background()
	root, err := env.Namespace().Attach(ctx2, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	stdout, err := openFile(ctx2, root, p9.OREAD, "n", "testhost", "jobs", strconv.FormatInt(int64(idInt), 10), "stdout")
	if err != nil {
		t.Fatalf("opening remote stdout: %v", err)
	}
	defer stdout.Close()
	out, err := readAllFile(ctx2, stdout)
	if err != nil {
		t.Fatalf("reading remote stdout: %v", err)
	}
	if got := string(out); got != "hi from remote\n" {
		t.Fatalf("remote stdout = %q, want %q", got, "hi from remote\n")
	}
}

func TestAtHostWithoutBindFailsClearly(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	err := runEnvErr(t, `@nosuchhost { %true & }`, env)
	if err == nil {
		t.Fatal("expected an error for an unbound host")
	}
}

// setupAtHostTestPeer builds a real remote 9sh-shaped peer (its own
// namespace + job.Manager, served over TLS — the same shape
// TestAtHostEndToEnd exercises) and a client-side Env with it already
// dialed and bound at /n/testhost, ready for @testhost{} blocks — reused
// by the proxy-recording tests below, which don't otherwise care about
// the dial/listen/TOFU machinery TestAtHostEndToEnd's own body walks
// through step by step.
func setupAtHostTestPeer(t *testing.T) *Env {
	t.Helper()
	return setupAtHostTestPeerWith(t, nil)
}

// setupAtHostTestPeerWith is setupAtHostTestPeer with a hook to add to
// the peer's namespace after its /jobs is bound.
func setupAtHostTestPeerWith(t *testing.T, peer func(*ns.Namespace)) *Env {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on PATH")
	}

	serverDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", serverDir)
	serverID, err := auth.Load()
	if err != nil {
		t.Fatalf("server identity: %v", err)
	}

	clientDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", clientDir)
	clientID, err := auth.Load()
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}

	t.Setenv("XDG_CONFIG_HOME", serverDir)
	authPath, err := remote.AuthorizedPeersPath()
	if err != nil {
		t.Fatalf("authorized-peers path: %v", err)
	}
	if err := os.WriteFile(authPath, []byte(clientID.Fingerprint()+" write\n"), 0o600); err != nil {
		t.Fatalf("writing authorized-peers: %v", err)
	}

	remoteNamespace := nsfs.New()
	if err := remoteNamespace.BindFS(job.New(job.NewManager()), "", "/jobs", ns.Replace); err != nil {
		t.Fatalf("bootstrapping remote /jobs: %v", err)
	}
	if peer != nil {
		peer(remoteNamespace)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l, err := remote.Listen(ctx, "127.0.0.1:0", remoteNamespace)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	t.Setenv("XDG_CONFIG_HOME", clientDir)
	knownPeersPath, err := auth.KnownPeersPath()
	if err != nil {
		t.Fatalf("known-peers path: %v", err)
	}
	if err := auth.RememberPeer(knownPeersPath, addr, serverID.Fingerprint()); err != nil {
		t.Fatalf("pre-pinning server fingerprint: %v", err)
	}

	env, _ := jobsEnvWithManager(t)
	conn, err := remote.Dial(context.Background(), addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := env.Namespace().BindFS(conn.FS(), "", "/n/testhost", ns.Replace); err != nil {
		t.Fatalf("bind /n/testhost: %v", err)
	}
	return env
}

// TestAtHostRecordsLocalProxyLinkingRecordSync exercises the foreground
// (%cmd, no &) path: runExternalViaJob already blocks on the remote
// job's wait file, so it can report the proxy recorder synchronously
// with the real terminal status in hand — see external.go's call to
// isProxyJobRoot/ProxyRecorder.
func TestAtHostRecordsLocalProxyLinkingRecordSync(t *testing.T) {
	env := setupAtHostTestPeer(t)

	type recorded struct {
		host     string
		remoteID int
		argv     []string
		exit     *int
	}
	recCh := make(chan recorded, 1)
	env.SetProxyRecorder(func(host string, remoteID int, argv []string, tsStart, tsEnd time.Time, exitCode *int, signal string) {
		recCh <- recorded{host: host, remoteID: remoteID, argv: append([]string(nil), argv...), exit: exitCode}
	})

	runEnv(t, `@testhost { %sh "-c" "echo hi" }`, env)

	select {
	case r := <-recCh:
		if r.host != "testhost" {
			t.Fatalf("host = %q, want %q", r.host, "testhost")
		}
		if r.remoteID == 0 {
			t.Fatal("remoteID = 0, want a real remote job id")
		}
		if len(r.argv) == 0 || r.argv[0] != "sh" {
			t.Fatalf("argv = %v, want it to start with \"sh\"", r.argv)
		}
		if r.exit == nil || *r.exit != 0 {
			t.Fatalf("exit = %v, want 0", r.exit)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy recorder was never called")
	}
}

// TestAtHostRecordsLocalProxyLinkingRecordAsync exercises the
// backgrounded (`&`) path: evalBackground never waits on the job itself,
// so the recording has to happen from recordProxyJobAsync's own
// independent goroutine once the remote job's wait file unblocks — this
// confirms that actually fires, not just the synchronous case above.
func TestAtHostRecordsLocalProxyLinkingRecordAsync(t *testing.T) {
	env := setupAtHostTestPeer(t)

	recCh := make(chan int, 1) // remote job id
	env.SetProxyRecorder(func(host string, remoteID int, argv []string, tsStart, tsEnd time.Time, exitCode *int, signal string) {
		recCh <- remoteID
	})

	src := `j := @testhost { %sh "-c" "echo hi" & }
j | wait`
	runEnv(t, src, env)

	select {
	case id := <-recCh:
		if id == 0 {
			t.Fatal("remoteID = 0, want a real remote job id")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy recorder was never called")
	}
}

// atHostOutput runs src (which must end in a foreground %sh "-c" "echo hi")
// and returns its output, failing the test on anything else.
func atHostOutput(t *testing.T, src string, env *Env) string {
	t.Helper()
	v := runEnv(t, src, env)
	b, ok := v.(value.Bytes)
	if !ok {
		t.Fatalf("src %q: got %s (%s), want the command's output as bytes", src, v.Kind(), v.String())
	}
	return string(b)
}

// TestAtTakesAPathTypedOperand: `@` names its mount point the way bind's
// destination does — a Path literal, or any expression that evaluates to
// one, so the mount can be a variable or built at run time. Every spelling
// must reach the same real remote peer.
func TestAtTakesAPathTypedOperand(t *testing.T) {
	env := setupAtHostTestPeer(t)
	run := `@/n/testhost { %sh "-c" "echo hi" }`
	cases := map[string]string{
		"bare identifier":      `@testhost { %sh "-c" "echo hi" }`,
		"path literal":         run,
		"variable in parens":   "m := /n/testhost\n@(m) { %sh \"-c\" \"echo hi\" }",
		"computed with +":      "name := \"testhost\"\n@(/n + name) { %sh \"-c\" \"echo hi\" }",
		"computed with join":   `@(join_path(/n, "testhost")) { %sh "-c" "echo hi" }`,
		"path() from a string": `@(path("/n/testhost")) { %sh "-c" "echo hi" }`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if got := atHostOutput(t, src, env); got != "hi\n" {
				t.Errorf("output = %q, want %q", got, "hi\n")
			}
		})
	}
}

// TestAtFansOutOverAListOfHosts is the use the computed operand exists
// for: one command on each of a set of hosts. Both list entries name the
// same peer here (a second real one adds nothing to what's being checked:
// that the operand is re-evaluated per iteration, inside a closure).
func TestAtFansOutOverAListOfHosts(t *testing.T) {
	env := setupAtHostTestPeer(t)
	runEnv(t, `bind /n/testhost, /n/second`, env)

	v := runEnv(t, `["testhost", "second"] | each { |h| @(/n + h) { %sh "-c" "echo hi" } }`, env)
	l, ok := v.(*value.List)
	if !ok || len(l.Elems) != 2 {
		t.Fatalf("got %s (%s), want a list of 2 outputs", v.Kind(), v.String())
	}
	for i, e := range l.Elems {
		if b, ok := e.(value.Bytes); !ok || string(b) != "hi\n" {
			t.Errorf("element %d = %#v, want output \"hi\\n\"", i, e)
		}
	}
}

// TestAtMountAnywhere: the mount point needn't be under /n. The proxy
// linking record then carries the mount path as its host label instead of
// a bare host name.
func TestAtMountAnywhere(t *testing.T) {
	env := setupAtHostTestPeer(t)
	runEnv(t, `bind /n/testhost, /mnt/ci`, env)

	hostCh := make(chan string, 1)
	env.SetProxyRecorder(func(host string, remoteID int, argv []string, tsStart, tsEnd time.Time, exitCode *int, signal string) {
		hostCh <- host
	})

	if got := atHostOutput(t, `@/mnt/ci { %sh "-c" "echo hi" }`, env); got != "hi\n" {
		t.Errorf("output = %q, want %q", got, "hi\n")
	}
	select {
	case h := <-hostCh:
		if h != "/mnt/ci" {
			t.Errorf("recorded host = %q, want %q", h, "/mnt/ci")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy recorder was never called")
	}
}

func TestAtBareHostRecordsTheBareName(t *testing.T) {
	env := setupAtHostTestPeer(t)
	hostCh := make(chan string, 1)
	env.SetProxyRecorder(func(host string, remoteID int, argv []string, tsStart, tsEnd time.Time, exitCode *int, signal string) {
		hostCh <- host
	})
	// Same peer, spelled as a computed /n/<name>: still recorded as the bare name.
	atHostOutput(t, `@(/n + "testhost") { %sh "-c" "echo hi" }`, env)
	select {
	case h := <-hostCh:
		if h != "testhost" {
			t.Errorf("recorded host = %q, want %q", h, "testhost")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("proxy recorder was never called")
	}
}

func TestAtRejectsBadOperands(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	cases := []struct{ name, src, want string }{
		{"a string is never a path", `@("/n/x") { %true }`, "expected a path"},
		{"a number", `@(5) { %true }`, "expected a path"},
		{"the namespace root", `@/ { %true }`, "namespace root"},
		{"an unbound mount names itself and the fix", `@/n/nosuch { %true }`, "is /n/nosuch bound"},
		{"an unbound computed mount", `@(/n + "nosuch") { %true }`, "is /n/nosuch bound"},
		{"an unbound bare host keeps its message", `@nosuch { %true }`, "@nosuch:"},
		{"an undefined variable", `@(nosuchvar) { %true }`, "nosuchvar"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runEnvErr(t, tc.src, env)
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q should contain %q", err, tc.want)
			}
		})
	}
	// The hint shows a Path literal, not a quoted string.
	err := runEnvErr(t, `@/n/nosuch { %true }`, env)
	if !strings.Contains(err.Error(), `bind dial("addr"), /n/nosuch`) {
		t.Errorf("error %q should suggest `bind dial(\"addr\"), /n/nosuch`", err)
	}
}

func TestIsProxyJobRoot(t *testing.T) {
	cases := []struct {
		root     []string
		wantHost string
		wantOK   bool
	}{
		{[]string{"jobs"}, "", false},
		{[]string{"n", "web", "jobs"}, "web", true},
		{[]string{"mnt", "ci", "jobs"}, "/mnt/ci", true},
		{[]string{"n", "web", "sub", "jobs"}, "/n/web/sub", true},
		{[]string{"n", "jobs"}, "/n", true},
		{nil, "", false},
	}
	for _, tc := range cases {
		host, ok := isProxyJobRoot(tc.root)
		if host != tc.wantHost || ok != tc.wantOK {
			t.Errorf("isProxyJobRoot(%v) = (%q, %v), want (%q, %v)", tc.root, host, ok, tc.wantHost, tc.wantOK)
		}
	}
}

// A fullscreen program inside @host{} runs on the host as a pty job and
// is shown through the attach handler, instead of running locally.
func TestAtHostFullscreenProgramRunsRemotelyOnAPty(t *testing.T) {
	env := setupAtHostTestPeer(t)
	markFullscreen(env, "sh")
	env.SetPassthroughBlocked("inside the test TUI")

	type attached struct {
		stream AttachStream
		onDone func(error)
	}
	got := make(chan attached, 1)
	env.SetAttachHandler(func(stream AttachStream, onDone func(error)) {
		got <- attached{stream, onDone}
	})

	// [ -t 0 ] proves a real terminal; the job sees no detach sequence
	// handling, so a "~." typed at it must arrive as text.
	v := runEnv(t, `@testhost { %sh "-c" "[ -t 0 ] && echo on-a-tty; read x; echo got-$x; exit 3" }`, env)
	if _, ok := v.(value.Null); !ok {
		t.Fatalf("result = %#v, want null (control comes back through the handler)", v)
	}

	var a attached
	select {
	case a = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("attach handler was never called")
	}
	if _, err := a.stream.Write([]byte("~.\r")); err != nil {
		t.Fatalf("typing at the job: %v", err)
	}
	out, err := io.ReadAll(a.stream) // ends when the program exits
	if err != nil {
		t.Fatalf("reading the job's screen: %v", err)
	}
	for _, want := range []string{"on-a-tty", "got-~."} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("screen output %q should contain %q", out, want)
		}
	}
	a.onDone(nil)
	if code := env.LastExitCode(); code == nil || *code != 3 {
		t.Fatalf("last exit code = %v, want 3", code)
	}

	// It ran on the peer, not here: no local job was created.
	if rows := runEnv(t, `ps() | count`, env); rows != value.Int(0) {
		t.Fatalf("local ps() shows %v jobs, want 0", rows)
	}
}

// Without a terminal to show it on, nothing is started on the host.
func TestAtHostFullscreenWithoutTerminalStartsNothing(t *testing.T) {
	env := setupAtHostTestPeer(t)
	markFullscreen(env, "sh")
	env.SetPassthroughBlocked("inside the test TUI") // ...but no handler registered
	v := runEnv(t, `@testhost { %sh "-c" "exit 0" }`, env)
	if v.Kind() != "error" {
		t.Fatalf("result = %#v, want an ErrorVal", v)
	}
	if n := runEnv(t, `ls("/n/testhost/jobs/*") | count`, env); n != value.Int(1) { // just "clone"
		t.Fatalf("the peer's /jobs has %v entries, want 1 (clone only: no job started)", n)
	} // The check above can see a job: after starting one, it counts 2.
	runEnv(t, `@testhost { %true }`, env)
	if n := runEnv(t, `ls("/n/testhost/jobs/*") | count`, env); n != value.Int(2) {
		t.Fatalf("after one real job the peer's /jobs has %v entries, want 2", n)
	}
}

// &pty is allowed on a fullscreen program: that's the re-attachable session.
func TestFullscreenProgramAllowedWithAmpPty(t *testing.T) {
	env := setupAtHostTestPeer(t)
	markFullscreen(env, "sh")
	if err := runEnvErr(t, `@testhost { %sh "-c" "true" & }`, env); err == nil {
		t.Fatal("plain & on a fullscreen program should still be rejected")
	}
	v := runEnv(t, `@testhost { %sh "-c" "true" &pty } | wait`, env)
	if _, ok := v.(*value.Record); !ok {
		t.Fatalf("&pty on a fullscreen program = %#v, want a job record", v)
	}
}

// attach takes a job's directory too, so a remote session can be picked
// up again without the record that started it (a restarted 9sh, another
// pane).
func TestAttachByJobDirectoryPath(t *testing.T) {
	env := setupAtHostTestPeer(t)
	env.SetPassthroughBlocked("inside the test TUI")
	got := make(chan AttachStream, 1)
	var mu sync.Mutex
	var screen strings.Builder
	streamDone := make(chan struct{})
	env.SetAttachHandler(func(stream AttachStream, onDone func(error)) {
		got <- stream
		go func() {
			buf := make([]byte, 4096)
			for {
				n, err := stream.Read(buf)
				mu.Lock()
				screen.Write(buf[:n])
				mu.Unlock()
				if err != nil {
					break
				}
			}
			close(streamDone)
			onDone(nil)
		}()
	})

	j := runEnv(t, `j := @testhost { %sh "-c" "read x; echo got-$x; sleep 30" &pty }
j.status.id`, env)
	id, ok := j.(value.Int)
	if !ok {
		t.Fatalf("job id = %#v", j)
	}
	t.Cleanup(func() { runEnv(t, `j.ctl = "kill"`, env) })

	if v := runEnv(t, fmt.Sprintf(`attach(/n/testhost/jobs/%d)`, id), env); v.Kind() == "error" {
		t.Fatalf("attach by path: %v", v)
	}
	var s AttachStream
	select {
	case s = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("attach handler was never called")
	}
	if _, err := s.Write([]byte("hi\r")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	seen := func() string { mu.Lock(); defer mu.Unlock(); return screen.String() }
	for !strings.Contains(seen(), "got-hi") {
		if time.Now().After(deadline) {
			t.Fatal("typing through the path-attached session never reached the job")
		}
		time.Sleep(20 * time.Millisecond)
	}
	s.Write([]byte("\r~.")) // detach; the job keeps running
	select {
	case <-streamDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Enter ~. didn't detach")
	}
	if st := runEnv(t, `j.status.state`, env); st != value.String("running") {
		t.Fatalf("after detach the job is %v, want running", st)
	}

	for _, bad := range []string{`attach(/n/testhost/jobs)`, `attach(/n/testhost/jobs/999)`, `attach(42)`} {
		runEnvErr(t, bad, env) // fails the test if bad doesn't error
	}
}

// ps(/n/host/jobs) lists the host's jobs, the ones a %cmd & there makes.
func TestPsOfAHostsJobRoot(t *testing.T) {
	env := setupAtHostTestPeer(t)
	runEnv(t, `@testhost { %true }`, env)
	if n := runEnv(t, `ps(/n/testhost/jobs) | count`, env); n != value.Int(1) {
		t.Fatalf("ps(/n/testhost/jobs) has %v rows, want 1", n)
	}
	if v := runEnv(t, "r := ps(/n/testhost/jobs) | first\nr.argv | to_str", env); v != value.String("[true]") {
		t.Fatalf("its row = %v, want argv [true]", v)
	}
	if n := runEnv(t, `ps() | count`, env); n != value.Int(0) {
		t.Fatalf("local ps() has %v rows, want 0", n)
	}
}

// A job on a host runs with the host's environment and directory, not
// this session's /env and cd().
func TestAtHostJobUsesTheHostsEnvAndDirectory(t *testing.T) {
	hostEnvDir := t.TempDir()
	os.WriteFile(filepath.Join(hostEnvDir, "MARK"), []byte("host"), 0o644)
	env := setupAtHostTestPeerWith(t, func(peer *ns.Namespace) {
		fs, err := dirfs.New(hostEnvDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := peer.BindFS(fs, "", "/env", ns.Replace); err != nil {
			t.Fatal(err)
		}
	})
	localEnv, err := dirfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Namespace().BindFS(localEnv, "", "/env", ns.Replace); err != nil {
		t.Fatal(err)
	}
	runEnv(t, `setenv("MARK", "local")
cd("/")`, env)
	hostDir, _ := os.Getwd() // the peer's job manager runs in this process

	check := func(src string) {
		t.Helper()
		out := fmt.Sprint(runEnv(t, src, env))
		if want := "MARK=host PWD=" + hostDir; out != want {
			t.Errorf("%s:\n got %q\nwant %q", src, out, want)
		}
	}
	check(`@testhost { %sh "-c" "echo MARK=$MARK PWD=$(pwd)" } | to_str | trim`)
	check(`j := @testhost { %sh "-c" "echo MARK=$MARK PWD=$(pwd)" & }
j | wait
j.stdout | to_str | trim`)

	// A local job still gets this session's.
	if out := fmt.Sprint(runEnv(t, `%sh "-c" "echo MARK=$MARK PWD=$(pwd)" | to_str | trim`, env)); out != "MARK=local PWD=/" {
		t.Errorf("local job: got %q, want MARK=local PWD=/", out)
	}
}
