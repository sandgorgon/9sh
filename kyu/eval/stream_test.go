package eval

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/parser"
	"github.com/sandgorgon/9sh/kyu/value"
)

// within fails the test instead of hanging it: most of what can go wrong
// in a pipe is everyone waiting for everyone.
func within(t *testing.T, d time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatal("hung")
	}
}

// noneRunning checks that a finished pipe left no command behind.
func noneRunning(t *testing.T, mgr *job.Manager) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		left := ""
		for _, j := range mgr.List() {
			if st := j.Status(); !st.State.Terminal() {
				left += fmt.Sprintf(" %v (%s)", st.Argv, st.State)
			}
		}
		if left == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still running:%s", left)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPipes(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		// Text becomes lines in a list function.
		{`%seq "1" "4" | each(to_int) | sum`, "10"},
		{`%printf "a\\n\\nb" | count`, "3"},
		{`"a\nb\n" | lines`, "[a, b]"},
		{`lines("a\nb")`, "[a, b]"},
		{`%printf "b\\na\\n" | sort_by({ _ })`, "[a, b]"},
		{`%true | count`, "0"},
		{`["x", "y"] | %cat | lines`, "[x, y]"},
		// Endless input, and a stage that has enough.
		{`%yes | %head "-n" "2" | lines`, "[y, y]"},
		{`%yes | lines | take(2)`, "[y, y]"},
		{`%yes | take(0)`, "[]"},
		{`%yes | first`, "y"},
		{`%yes | any({ _ == "y" })`, "true"},
		{`%yes | all({ _ == "n" })`, "false"},
		{`%yes | zip([1, 2])`, "[[y, 1], [y, 2]]"},
		{`%yes | %cat | %cat | %head "-n" "1" | to_str | trim`, "y"},
		{`%yes | each { _ + "!" } | %head "-n" "1" | to_str | trim`, "y!"},
		{`range(1, 1000000000000) | skip(5) | first`, "6"},
		{`range(1, 1000000000000) | each(to_str) | %head "-n" "2" | lines`, "[1, 2]"},
		// The exit code is the last command's; being cut short isn't a
		// failure.
		{"%sh \"-c\" \"exit 3\" | %cat\nexit_code()", "0"},
		{"%cat | %sh \"-c\" \"exit 3\"\nexit_code()", "3"},
		{"%yes | take(1)\nexit_code()", "0"},
		// A pipe inside a pipe's own block.
		{`["a", "b"] | each { |x| x | %cat | first } | join(",")`, "a,b"},
		{`%seq "1" "3" | each { |n| %seq "1" n | count } | sum`, "6"},
		// A kyu function gets an ordinary value, usable twice.
		{"f := { |xs| [xs | count, xs | first] }\nrange(1, 4) | f", "[3, 1]"},
	} {
		t.Run(tc.src, func(t *testing.T) {
			env, mgr := jobsEnvWithManager(t)
			within(t, 20*time.Second, func() {
				if got := runEnv(t, tc.src, env).String(); got != tc.want {
					t.Errorf("got %s, want %s", got, tc.want)
				}
			})
			noneRunning(t, mgr)
		})
	}
}

// One item goes all the way before the next one starts.
func TestStagesInterleave(t *testing.T) {
	out, _ := echoed(t, NewGlobalEnv(nil), `[1, 2] | each { |n| echo("each", n); n } | where { |n| echo("where", n); true } | count`)
	if want := "each 1\nwhere 1\neach 2\nwhere 2\n"; out != want {
		t.Fatalf("%q, want %q", out, want)
	}
}

// A command that can't start is the pipe's result, not its data.
func TestCommandThatCannotStartIsThePipesResult(t *testing.T) {
	for _, src := range []string{
		`%nosuchcmd9 | to_str`,
		`%nosuchcmd9 | where { true } | count`,
		`%nosuchcmd9 | %cat`,
		`%yes | %nosuchcmd9`,
		`%yes | %nosuchcmd9 | count`,
	} {
		env, mgr := jobsEnvWithManager(t)
		within(t, 20*time.Second, func() {
			if got, ok := runEnv(t, src, env).(value.ErrorVal); !ok || !strings.Contains(got.Msg, "nosuchcmd9") {
				t.Errorf("%s: %v, want the error", src, got)
			}
		})
		noneRunning(t, mgr)
	}
	env, _ := jobsEnvWithManager(t)
	if got := runEnv(t, `%nosuchcmd9 | count ?? "none"`, env); got.String() != "none" {
		t.Errorf("?? gave %v", got)
	}
}

// An error part way leaves neither a part of the result nor a command.
func TestErrorPartWayStopsThePipe(t *testing.T) {
	env, mgr := jobsEnvWithManager(t)
	within(t, 20*time.Second, func() {
		runEnvErr(t, "n := 0\n%yes | each { |l| n = n + 1; if n > 3 { nope } else { l } } | %cat", env)
	})
	noneRunning(t, mgr)
}

// More than every buffer holds, through a command in the middle that
// answers as it reads: both directions have to keep moving.
func TestBigDataThroughACommand(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	within(t, 60*time.Second, func() {
		if got := runEnv(t, `range(0, 400000) | each({ _ }) | %cat | each(to_int) | sum`, env); got.String() != "79999800000" {
			t.Errorf("got %v", got)
		}
	})
	noneRunning(t, env.LocalJobManager())
}

// Lots of stderr with nobody reading stdout yet, and the other way.
func TestStderrDoesNotBlockStdout(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	n := 0
	env.SetExternalOutputSink(func(p []byte) { n += len(p) })
	within(t, 30*time.Second, func() {
		got := runEnv(t, `%sh "-c" "head -c 3000000 /dev/zero >&2; echo ok" | to_str | trim`, env)
		if got.String() != "ok" || n != 3000000 {
			t.Errorf("got %v and %d bytes of stderr", got, n)
		}
	})
}

// timedOutput records when each thing arrives.
type timedOutput struct {
	text  string
	first time.Time
}

func (o *timedOutput) Bytes(p []byte) {
	if o.first.IsZero() {
		o.first = time.Now()
	}
	o.text += string(p)
}
func (o *timedOutput) Item(v value.Value) { o.Bytes([]byte(v.String() + ";")) }

func evalToOutput(t *testing.T, env *Env, src string) (*timedOutput, value.Value, error) {
	t.Helper()
	ps := parser.New(src)
	prog := ps.ParseProgram()
	if len(ps.Errors()) > 0 {
		t.Fatalf("src %q: parse errors: %v", src, ps.Errors())
	}
	out := &timedOutput{}
	v, err := EvalTo(prog, env, out)
	return out, v, err
}

func TestOutputArrivesWhileTheCommandRuns(t *testing.T) {
	for _, src := range []string{
		`%sh "-c" "echo a; sleep 1; echo b"`,
		`%sh "-c" "echo a; sleep 1; echo b" | each { _ }`,
		`%sh "-c" "echo a; sleep 1; echo b" | %cat`,
		`if true { %sh "-c" "echo a; sleep 1; echo b" }`,
		"f := { %sh \"-c\" \"echo a; sleep 1; echo b\" }\nf()",
	} {
		env, _ := jobsEnvWithManager(t)
		out, v, err := evalToOutput(t, env, src)
		if err != nil || v.Kind() != "null" {
			t.Fatalf("%s: value %v, err %v", src, v, err)
		}
		if early := time.Since(out.first); early < 700*time.Millisecond {
			t.Errorf("%s: the first output came %v before the end, want about 1s", src, early)
		}
		if got := strings.NewReplacer("\n", "", ";", "").Replace(out.text); got != "ab" {
			t.Errorf("%s: output %q", src, out.text)
		}
	}
}

// What was shown before an error stays shown; a value kept nowhere is
// returned as before.
func TestEvalToResults(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	out, _, err := evalToOutput(t, env, `[1, 2, "x"] | each { _ * 2 }`)
	if err == nil || out.text != "2;4;" {
		t.Errorf("output %q, err %v", out.text, err)
	}
	for src, want := range map[string]string{
		"[1, 2]":                  "[1, 2]",
		"[1, 2] | count":          "2",
		"%true\n5":                "5",
		"x := %echo \"hi\"\nnull": "null",
	} {
		if out, v, err := evalToOutput(t, env, src); err != nil || v.String() != want || out.text != "" {
			t.Errorf("%s: %v (output %q, err %v), want %s", src, v, out.text, err, want)
		}
	}
}

// Ctrl+C reaches every command of the pipe, and their last words are
// still read.
func TestInterruptEndsThePipe(t *testing.T) {
	env, mgr := jobsEnvWithManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	env.SetCancelContext(ctx, cancel)
	defer env.SetCancelContext(nil, nil)
	go func() {
		time.Sleep(300 * time.Millisecond)
		if h := env.InterruptHandler(); h != nil {
			h()
		}
		cancel()
	}()
	var out *timedOutput
	within(t, 20*time.Second, func() {
		out, _, _ = evalToOutput(t, env, `%sh "-c" "trap 'echo bye; exit 0' INT; while :; do sleep 0.05; done"`)
	})
	if out.text != "bye\n" {
		t.Errorf("output %q, want the trap's", out.text)
	}
	if env.InterruptHandler() != nil {
		t.Error("the interrupt handler is still set")
	}
	noneRunning(t, mgr)
}

func TestInterruptStopsPureKyuPipes(t *testing.T) {
	env := NewGlobalEnv(nil)
	ctx, cancel := context.WithCancel(context.Background())
	env.SetCancelContext(ctx, cancel)
	time.AfterFunc(100*time.Millisecond, cancel)
	within(t, 10*time.Second, func() {
		if _, _, err := evalToOutput(t, env, `range(0, 1000000000000) | count`); err == nil {
			t.Error("no error after Ctrl+C")
		}
	})
}

// --- /jobs and the background ---

// The result is whole though /jobs keeps only its end.
func TestCollectedOutputIsWholeDespiteTheJobLimit(t *testing.T) {
	env, mgr := jobsEnvWithManager(t)
	runEnv(t, `job_output_limit := 4096`, env)
	if got := runEnv(t, `%seq "1" "100000" | count`, env); got.String() != "100000" {
		t.Fatalf("count %v", got)
	}
	jobs := mgr.List()
	if st := jobs[len(jobs)-1].Status(); st.OutputStart == 0 {
		t.Error("/jobs kept all of it")
	}
}

func TestBackgroundStdoutIsItsRecentOutput(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	runEnv(t, `job_output_limit := 4096`, env)
	got := runEnv(t, "j := %seq \"1\" \"100000\" &\nj.stdout", env)
	b, ok := got.(value.Bytes)
	if !ok || !strings.HasSuffix(string(b), "\n100000\n") || len(b) < 4096 || len(b) > 100000 {
		t.Fatalf("%d bytes of %T, want the end", len(b), got)
	}
}

func TestBackgroundKyuResult(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	runEnv(t, `job_output_limit := 4096`, env)
	if got := runEnv(t, "j := { [1, 2] | each { _ * 2 } } &\nj.stdout", env); got.String() != "2\n4\n" && fmt.Sprintf("%s", []byte(got.(value.Bytes))) != "2\n4\n" {
		t.Errorf("items: %q", got)
	}
	runEnv(t, "j := { range(0, 5000) | join(\",\") } &\nj.wait", env)
	if got := runEnv(t, `j.status`, env).String(); !strings.Contains(got, "failed") || !strings.Contains(got, "job_output_limit") {
		t.Errorf("a result too big for /jobs: %s, want a failure that says so", got)
	}
}

// Killing a background pipe ends the commands it started.
func TestKillingABackgroundPipe(t *testing.T) {
	env, mgr := jobsEnvWithManager(t)
	within(t, 20*time.Second, func() {
		runEnv(t, "j := { %yes | each { _ } | %sleep \"60\" } &", env)
		time.Sleep(300 * time.Millisecond)
		runEnv(t, `j.ctl = "kill"`, env)
		noneRunning(t, mgr)
	})
}

// A job record is printed just by starting one, so it must neither show
// the environment, which holds secrets, nor wait for the job.
func TestJobRecordDisplay(t *testing.T) {
	env := jobsAndEnvVarsEnv(t)
	runEnv(t, `setenv("SOME_API_TOKEN", "s3cret-value")`, env)
	within(t, 10*time.Second, func() {
		j := runEnv(t, `j := %sleep "60" &
j`, env)
		if s := j.String(); strings.Contains(s, "s3cret-value") {
			t.Errorf("the record shows the environment")
		}
		if got := runEnv(t, `j.env | to_str`, env).String(); !strings.Contains(got, "s3cret-value") {
			t.Errorf("j.env doesn't give it when asked")
		}
		runEnv(t, `j.ctl = "kill"`, env)
	})
}

// --- sources ---

func TestCatAndFindAsSources(t *testing.T) {
	env, dir := globEnv(t)
	for i := range 20 {
		sub := filepath.Join(dir, fmt.Sprintf("d%02d", i))
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, "f.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	whole := runEnv(t, `find(/testdir, "f.txt")`, env).String()
	if strings.Count(whole, "f.txt") != 20 || !strings.HasPrefix(whole, "[/testdir/d00/f.txt, /testdir/d01/f.txt,") {
		t.Fatalf("find: %s", whole)
	}
	for src, want := range map[string]string{
		`find(/testdir, "f.txt") | each({ _ })`:              whole,
		`find(/testdir, "f.txt") | first`:                    "/testdir/d00/f.txt",
		`cat(/testdir/d03/f.txt) | lines`:                    "[one, two]",
		`cat(/testdir/d03/f.txt) | trim`:                     "one\ntwo",
		`cat(/testdir/nope) | lines | count ?? "none"`:       "none",
		`cat(/testdir/d03/f.txt) | first`:                    "one",
		`find(/testdir, "f.txt") | each(cat) | first | trim`: "one\ntwo",
	} {
		if got := runEnv(t, src, env).String(); got != want {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

func TestRangeLimits(t *testing.T) {
	if got := run(t, `range(9223372036854775805, 9223372036854775807) | count`).String(); got != "2" {
		t.Errorf("at the largest int: %s", got)
	}
	if err := runErr(t, `x := range(0, 2000000)`); !strings.Contains(err.Error(), "range") {
		t.Errorf("a kept huge range: %v", err)
	}
}

// The same over a connection: the command runs, waits and is stopped on
// the other host.
func TestPipesOnAHost(t *testing.T) {
	env := setupAtHostTestPeer(t)
	within(t, 30*time.Second, func() {
		for src, want := range map[string]string{
			`@testhost { %yes | %head "-n" "2" | lines }`:                 "[y, y]",
			`@testhost { %yes } | take(2)`:                                "[y, y]",
			`@testhost { %yes } | %head "-n" "1" | lines`:                 "[y]",
			"@testhost { x := 2\n%seq \"1\" x } | count":                  "2",
			`@testhost { 5 } | to_str`:                                    "5",
			`@testhost { %yes | take(2) }`:                                "[y, y]",
			`@testhost { %seq "1" "200000" | %cat | each(to_int) | sum }`: "20000100000",
			`@testhost { %seq "1" "200000" } | count`:                     "200000",
			`@testhost { %nosuchcmd9 | count ?? "none" }`:                 "none",
			`@testhost { ps(/n/testhost/jobs) | where { _.argv == ["yes"] } | where { _.state == "running" } | count }`: "0",
		} {
			if got := runEnv(t, src, env).String(); got != want {
				t.Errorf("%s: %s, want %s", src, got, want)
			}
		}
	})
}
