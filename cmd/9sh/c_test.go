package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// run9shC runs the built 9sh with args in dir and returns its combined
// output and exit status.
func run9shC(t *testing.T, bin, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = isolatedEnv(t.TempDir())
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); ok {
		return string(out), ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("9sh %v: %v", args, err)
	}
	return string(out), 0
}

func TestDashC(t *testing.T) {
	bin := build9sh(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		args     []string
		status   int
		contains string
	}{
		{[]string{"-c", "exit(3)"}, 3, ""},
		{[]string{"-c", "args", "a", "b"}, 0, "[a, b]"},
		{[]string{"-c", "cp(/local/in, /local/out)"}, 0, ""},
		{[]string{"-c", ""}, 0, ""},
		// As in a script, a failing builtin's error value is printed and
		// the program goes on; a trailing ? makes it stop the program.
		{[]string{"-c", "cp(/local/missing, /local/x)"}, 0, "missing"},
		{[]string{"-c", "cp(/local/missing, /local/x)?"}, 1, "missing"},
		{[]string{"-c", "nope("}, 1, "expected"},
		{[]string{"-repl", "-c", "exit(0)"}, 2, "-c"},
		{[]string{"-serve", "-listen-unix", filepath.Join(dir, "s.sock"), "-c", "exit(0)"}, 2, "-c"},
	} {
		out, status := run9shC(t, bin, dir, tc.args...)
		if status != tc.status || !strings.Contains(out, tc.contains) {
			t.Errorf("9sh %q: exit %d, output %q; want exit %d containing %q", tc.args, status, out, tc.status, tc.contains)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "out")); err != nil || string(b) != "data" {
		t.Errorf("-c cp wrote %q, %v; want data", b, err)
	}
}

// TestDashCMatchesScript checks that -c and a script file run the same
// program the same way.
func TestDashCMatchesScript(t *testing.T) {
	bin := build9sh(t)
	dir := t.TempDir()
	prog := `exit("bye " + to_str(args))`
	script := filepath.Join(dir, "p.ky")
	if err := os.WriteFile(script, []byte(prog), 0o644); err != nil {
		t.Fatal(err)
	}
	cOut, cStatus := run9shC(t, bin, dir, "-c", prog, "x")
	sOut, sStatus := run9shC(t, bin, dir, script, "x")
	if cOut != sOut || cStatus != sStatus {
		t.Errorf("-c: %q exit %d; script: %q exit %d; want the same", cOut, cStatus, sOut, sStatus)
	}
}
