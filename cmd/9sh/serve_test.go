package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer safe to write from a child's stderr copy
// while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// build9sh compiles this package's binary once per test, for tests that
// need a real process (signals, stdin, exit status).
func build9sh(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "9sh")
	out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput()
	if err != nil {
		t.Skipf("can't build 9sh here: %v\n%s", err, out)
	}
	return bin
}

// isolatedEnv keeps a child 9sh's identity, config and history out of
// the real ~/.config/9.
func isolatedEnv(home string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HOME=") && !strings.HasPrefix(kv, "XDG_CONFIG_HOME=") && !strings.HasPrefix(kv, "_9SH_UNIX_SOCK=") {
			env = append(env, kv)
		}
	}
	return append(env, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"))
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestServeFlagChecks(t *testing.T) {
	bin := build9sh(t)
	for _, args := range [][]string{
		{"-serve"},
		{"-serve", "-listen-unix", "/tmp/x.sock", "-repl"},
		{"-serve", "-listen-unix", "/tmp/x.sock", "script.ky"},
	} {
		cmd := exec.Command(bin, args...)
		cmd.Env = isolatedEnv(t.TempDir())
		out, err := cmd.CombinedOutput()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "-serve") {
			t.Errorf("9sh %v: err %v, output %q; want exit 2 explaining -serve", args, err, out)
		}
	}
}

func TestServeRunsUntilSIGTERMWithStdinClosed(t *testing.T) {
	bin := build9sh(t)
	home := t.TempDir()
	sock := filepath.Join(t.TempDir(), "s.sock")

	srv := exec.Command(bin, "-serve", "-listen-unix", sock, "-listen", "127.0.0.1:0")
	srv.Env = isolatedEnv(home)
	srv.Dir = t.TempDir()
	srv.Stdin = nil // /dev/null: -serve must not need or read stdin
	var log syncBuffer
	srv.Stdout, srv.Stderr = &log, &log
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	t.Cleanup(func() { srv.Process.Kill() })

	waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })
	waitFor(t, "the startup log", func() bool { return strings.Contains(log.String(), "listening on unix socket") })
	for _, want := range []string{"serving (version", "listening on 127.0.0.1:0 (mutual TLS)", "this host's fingerprint:", "no peers are authorized"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("startup log lacks %q:\n%s", want, log.String())
		}
	}

	// A client uses it: runs a command there and leaves a job running.
	cli := exec.Command(bin, "-repl")
	cli.Env = isolatedEnv(t.TempDir())
	cli.Stdin = strings.NewReader(`bind dial("` + sock + `"), /n/srv
@srv { %echo "served-ok" } | to_str | trim
j := @srv { %sleep "60" & }
j.status.state
`)
	out, err := cli.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "served-ok") || !strings.Contains(string(out), "running") {
		t.Fatalf("client: err %v, output:\n%s", err, out)
	}

	// SIGHUP is ignored.
	srv.Process.Signal(syscall.SIGHUP)
	select {
	case err := <-exited:
		t.Fatalf("SIGHUP stopped the server: %v\n%s", err, log.String())
	case <-time.After(300 * time.Millisecond):
	}

	srv.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("exit after SIGTERM: %v\n%s", err, log.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("still running 10s after SIGTERM:\n%s", log.String())
	}
	for _, want := range []string{"terminated: shutting down", "killed 1 running job(s)"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("shutdown log lacks %q:\n%s", want, log.String())
		}
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("socket file still there after shutdown (stat err %v)", err)
	}
}
