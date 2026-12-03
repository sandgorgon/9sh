package eval

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandgorgon/9p/examples/dirfs"
	"github.com/sandgorgon/9p/ns"

	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/9sh/nsfs"
	"github.com/sandgorgon/9sh/remote"
)

// startSocketPeer serves a peer namespace (its own /jobs, and an /env
// holding MARK=mark) on a Unix socket, returning the socket path.
func startSocketPeer(t *testing.T, mark string) string {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on PATH")
	}
	peer := nsfs.New()
	if err := peer.BindFS(job.New(job.NewManager()), "", "/jobs", ns.Replace); err != nil {
		t.Fatal(err)
	}
	envDir := t.TempDir()
	os.WriteFile(filepath.Join(envDir, "MARK"), []byte(mark), 0o644)
	os.WriteFile(filepath.Join(envDir, "PATH"), []byte(os.Getenv("PATH")), 0o644)
	fs, err := dirfs.New(envDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.BindFS(fs, "", "/env", ns.Replace); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "hr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, mark+".sock")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if _, err := remote.ListenUnix(ctx, sock, peer); err != nil {
		t.Fatal(err)
	}
	return sock
}

// hostsRunEnv binds two socket peers at /n/alpha and /n/beta.
func hostsRunEnv(t *testing.T) (*Env, string, string) {
	t.Helper()
	env, _ := jobsEnvWithManager(t)
	a, b := startSocketPeer(t, "alpha"), startSocketPeer(t, "beta")
	runEnv(t, fmt.Sprintf("bind dial(%q), /n/alpha\nbind dial(%q), /n/beta", a, b), env)
	return env, a, b
}

func rowsOf(t *testing.T, v value.Value) []*value.Record {
	t.Helper()
	l, ok := v.(*value.List)
	if !ok {
		t.Fatalf("result = %#v, want a table", v)
	}
	var out []*value.Record
	for _, e := range l.Elems {
		out = append(out, e.(*value.Record))
	}
	return out
}

func field(r *value.Record, name string) string {
	v, _ := r.Get(name)
	return fmt.Sprint(v)
}

func TestHostsRunRunsOnEachHostInOrder(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	rows := rowsOf(t, runEnv(t, `hosts_run(["alpha", /n/beta, "nope"], { %sh "-c" "echo on-$MARK" })`, env))
	if len(rows) != 3 {
		t.Fatalf("%d rows, want 3", len(rows))
	}
	want := []struct{ host, ok, code, output string }{
		{"alpha", "true", "0", "on-alpha"},
		{"/n/beta", "true", "0", "on-beta"},
		{"nope", "false", "null", ""},
	}
	for i, w := range want {
		r := rows[i]
		if got := []string{field(r, "host"), field(r, "ok"), field(r, "exit_code"), field(r, "output")}; strings.Join(got, "|") != strings.Join([]string{w.host, w.ok, w.code, w.output}, "|") {
			t.Errorf("row %d = %v, want %+v", i, r, w)
		}
	}
	if e := field(rows[2], "error"); !strings.Contains(e, "/n/nope bound") {
		t.Errorf("unbound host's error = %q", e)
	}
}

func TestHostsRunNonzeroExitAndBlockParameter(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	rows := rowsOf(t, runEnv(t, `["alpha", "beta"] | hosts_run({ |h| %sh "-c" (format("echo got-{}; exit 3", h)) })`, env))
	for i, h := range []string{"alpha", "beta"} {
		r := rows[i]
		if field(r, "ok") != "false" || field(r, "exit_code") != "3" || field(r, "output") != "got-"+h {
			t.Errorf("row %d = %v, want ok false, exit_code 3, output got-%s", i, r, h)
		}
	}
	if code := env.LastExitCode(); code != nil {
		t.Errorf("hosts_run changed the session's exit_code() to %d", *code)
	}
}

func TestHostsRunIsParallelByDefault(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	start := time.Now()
	runEnv(t, `hosts_run(["alpha", "beta"], { %sleep "1" })`, env)
	if d := time.Since(start); d > 1800*time.Millisecond {
		t.Errorf("two 1s sleeps took %v in parallel", d)
	}
	start = time.Now()
	runEnv(t, `hosts_run(["alpha", "beta"], { %sleep "1" }, false)`, env)
	if d := time.Since(start); d < 1900*time.Millisecond {
		t.Errorf("two 1s sleeps took only %v one after another", d)
	}
}

func TestHostsRunVariableScope(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	// One after another: the block runs in the session's scope.
	if v := runEnv(t, "n := 0\nhosts_run([\"alpha\", \"beta\"], { n = n + 1 }, false)\nn", env); v != value.Int(2) {
		t.Errorf("sequential: n = %v, want 2", v)
	}
	// In parallel: each host has its own snapshot; it can read, not write back.
	if v := runEnv(t, "m := 5\nhosts_run([\"alpha\", \"beta\"], { m = m + 1 })\nm", env); v != value.Int(5) {
		t.Errorf("parallel: m = %v, want 5 (unchanged)", v)
	}
	rows := rowsOf(t, runEnv(t, `hosts_run(["alpha"], { m * 2 })`, env))
	if field(rows[0], "output") != "10" {
		t.Errorf("parallel read of m: output %q, want 10", field(rows[0], "output"))
	}
}

func TestHostsRunDialsAddressesAndLeavesNothingBound(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	a := startSocketPeer(t, "alpha")
	rows := rowsOf(t, runEnv(t, fmt.Sprintf(`hosts_run([%q, "unix:/nonexistent/x.sock"], { bind dir("/tmp"), /scratch; %%sh "-c" "echo on-$MARK" })`, a), env))
	if field(rows[0], "ok") != "true" || field(rows[0], "output") != "on-alpha" {
		t.Errorf("dialed address row = %v", rows[0])
	}
	if field(rows[1], "ok") != "false" || !strings.HasPrefix(field(rows[1], "error"), "dial:") {
		t.Errorf("bad address row = %v", rows[1])
	}
	for _, p := range []string{"/n/alpha", "/scratch"} {
		if v := runEnv(t, "stat("+p+")", env); v.Kind() != "error" {
			t.Errorf("%s is still bound after hosts_run: %v", p, v)
		}
	}
}

func TestHostsRunRefusesFullscreenPrograms(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	markFullscreen(env, "sh")
	for _, par := range []string{"true", "false"} {
		rows := rowsOf(t, runEnv(t, `hosts_run(["alpha"], { %sh "-c" "true" }, `+par+`)`, env))
		if field(rows[0], "ok") != "false" || !strings.Contains(field(rows[0], "error"), "fullscreen") {
			t.Errorf("parallel=%s: row %v, want a fullscreen refusal", par, rows[0])
		}
	}
	if env.PassthroughBlocked() != "" {
		t.Errorf("hosts_run left passthrough blocked: %q", env.PassthroughBlocked())
	}
}

func TestHostsRunUsageErrors(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	for _, src := range []string{
		`hosts_run(["a"])`,
		`hosts_run({ 1 })`,
		`hosts_run(["a"], { |x, y| 1 })`,
		`hosts_run(["a"], { 1 }, 3)`,
	} {
		runEnvErr(t, src, env)
	}
}
