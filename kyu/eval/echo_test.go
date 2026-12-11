package eval

import (
	"strings"
	"testing"

	"github.com/sandgorgon/9sh/kyu/parser"
	"github.com/sandgorgon/9sh/kyu/value"
)

// echoed runs src in env with an output sink, returning what echo wrote
// and the program's value.
func echoed(t *testing.T, env *Env, src string) (string, value.Value) {
	t.Helper()
	var out strings.Builder
	env.SetOutputSink(func(p []byte) { out.Write(p) })
	defer env.SetOutputSink(nil)
	v := runEnv(t, src, env)
	return out.String(), v
}

func TestEcho(t *testing.T) {
	cases := []struct{ src, want string }{
		{`echo("hello")`, "hello\n"},
		{`echo("a", "b", 1, true, null)`, "a b 1 true null\n"},
		{`echo([1, "x"], {k: 2})`, "[1, x] {k: 2}\n"},
		{`n := 3; echo("n is", n)`, "n is 3\n"},
		{`r := {k: 2}; echo(r.k, upper("x"))`, "2 X\n"},
		{`echo("n = " + to_str(4))`, "n = 4\n"},
		{`"piped" | echo`, "piped\n"},
		{`[1, 2] | each { echo("item", _) }`, "item 1\nitem 2\n"},
		{`echo()`, "\n"},
		{`echo("")`, "\n"},
		{`i := 0; while i < 2 { echo(i); i = i + 1 }`, "0\n1\n"},
		{`f := echo; f("via a variable")`, "via a variable\n"},
	}
	for _, c := range cases {
		got, v := echoed(t, NewGlobalEnv(nil), c.src)
		if got != c.want {
			t.Errorf("%s: wrote %q, want %q", c.src, got, c.want)
		}
		if _, isList := v.(*value.List); !isList && v.Kind() != "null" {
			t.Errorf("%s: value %v, want null", c.src, v)
		}
	}
}

// A %cmd's output is written raw, without doubling its final newline.
func TestEchoBytes(t *testing.T) {
	skipUnlessOnPath(t, "printf")
	got, _ := echoed(t, jobsEnv(t), `echo(%printf "%s\\n%s\\n" "two" "lines")`)
	if got != "two\nlines\n" {
		t.Errorf("wrote %q", got)
	}
}

// In a background job, echo writes to the job's stdout, not the screen.
func TestEchoInBackgroundJob(t *testing.T) {
	env := jobsEnv(t)
	got, v := echoed(t, env, "j := { echo(\"from the job\"); 7 } &\nj | wait\nj.stdout")
	if got != "" {
		t.Errorf("the foreground's output got %q", got)
	}
	if s := string(v.(value.Bytes)); s != "from the job\n7" {
		t.Errorf("job stdout = %q", s)
	}
}

// In hosts_run, a host's echo goes into its row's output, in parallel
// and in turn, and nothing reaches the screen.
func TestEchoInHostsRun(t *testing.T) {
	for _, parallel := range []string{"true", "false"} {
		env, _, _ := hostsRunEnv(t)
		got, v := echoed(t, env, `hosts_run(["alpha", "beta"], { echo("hi from", _); "done" }, `+parallel+`)`)
		if got != "" {
			t.Errorf("parallel=%s: the screen got %q", parallel, got)
		}
		for i, h := range []string{"alpha", "beta"} {
			if out := field(rowsOf(t, v)[i], "output"); out != "hi from "+h+"\ndone" {
				t.Errorf("parallel=%s: %s's output = %q", parallel, h, out)
			}
		}
	}
}

func TestImplicitParameter(t *testing.T) {
	cases := []struct{ src, want string }{
		{`[1, 2, 3, 4] | where { _ > 2 }`, "[3, 4]"},
		{`[1, 2] | each { _ * 10 }`, "[10, 20]"},
		{`[{a: 1}, {a: 2}] | where { _.a == 2 }`, "[{a: 2}]"},
		{`[3, 1, 2] | sort_by { _ }`, "[1, 2, 3]"},
		// The inner block's _ is its own.
		{`[[1, 2], [3]] | each { _ | each { _ + 1 } }`, "[[2, 3], [4]]"},
		// A named parameter is unaffected, and its block has no _.
		{`[1, 2] | each { |x| x + 1 }`, "[2, 3]"},
		// Called with no argument, a block sees the _ around it.
		{`_ := 5; f := { _ }; f()`, "5"},
		// Called with one, its own _ hides it, inside the block only.
		{`_ := 5; [1] | each { _ }`, "[1]"},
		{`_ := 5; [1] | each { _ }; _`, "5"},
	}
	for _, c := range cases {
		if got := run(t, c.src).String(); got != c.want {
			t.Errorf("%s = %s, want %s", c.src, got, c.want)
		}
	}
	err := runErr(t, `f := { 1 }; f(1, 2)`)
	if err == nil || !strings.Contains(err.Error(), "or 1 as _") {
		t.Errorf("two arguments to a parameterless block: %v", err)
	}
}

// hosts_run gives a parameterless block the host as _.
func TestHostsRunImplicitHost(t *testing.T) {
	env, _, _ := hostsRunEnv(t)
	rows := rowsOf(t, runEnv(t, `hosts_run(["alpha", "beta"], { "on " + _ })`, env))
	for i, h := range []string{"alpha", "beta"} {
		if out := field(rows[i], "output"); out != "on "+h {
			t.Errorf("%s's output = %q", h, out)
		}
	}
}

// Written the shell way, echo is a parse error that says how to write
// it, not two statements that silently print nothing.
func TestEchoAsCommandIsAnError(t *testing.T) {
	for src, want := range map[string]string{
		`echo "hi"`:        `echo is a function: write echo("hi")`,
		`n := 1; echo n`:   `echo is a function: write echo(...)`,
		`x := 1; echo 2 3`: `echo is a function`,
	} {
		p := parser.New(src)
		p.ParseProgram()
		if errs := p.Errors(); len(errs) == 0 || !strings.Contains(errs[0].Error(), want) {
			t.Errorf("%s: errors %v, want %q", src, errs, want)
		}
	}
}
