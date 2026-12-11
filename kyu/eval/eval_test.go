package eval

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sandgorgon/9p/examples/dirfs"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/parser"
	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/9sh/nsfs"
)

func run(t *testing.T, src string) value.Value {
	t.Helper()
	return runEnv(t, src, NewGlobalEnv(nil))
}

func runErr(t *testing.T, src string) error {
	t.Helper()
	return runEnvErr(t, src, NewGlobalEnv(nil))
}

// jobsEnv is a global env with /jobs bound, the same bootstrap
// cmd/9sh's main does — for tests exercising bind/background/live fields.
// SetLocalJobManager is wired too (same as main.go's bootstrap — see its
// own doc comment), so `expr &` for non-%cmd expr (evalBackgroundInproc)
// works here as well as %cmd &.
func jobsEnv(t *testing.T) *Env {
	t.Helper()
	env, _ := jobsEnvWithManager(t)
	return env
}

// markFullscreen defines fullscreen_programs on env, so a %name call
// routes through runExternalFullscreen -- the same behavior $cmd used
// to provide directly, before it was removed in favor of %cmd detecting
// this itself (see fullscreen.go's isFullscreenProgram).
func markFullscreen(env *Env, names ...string) {
	elems := make([]value.Value, len(names))
	for i, n := range names {
		elems[i] = value.String(n)
	}
	env.Define("fullscreen_programs", value.NewList(elems))
}

// markNative is markFullscreen's sibling for native_programs.
func markNative(env *Env, names ...string) {
	elems := make([]value.Value, len(names))
	for i, n := range names {
		elems[i] = value.String(n)
	}
	env.Define("native_programs", value.NewList(elems))
}

// jobsAndEnvVarsEnv is jobsEnv plus /env bound over a fresh scratch
// directory (dirfs, the same mechanism cmd/9sh's bootstrap uses for
// /env — see main.go) — for tests exercising getenv/setenv/unsetenv and
// their propagation into %cmd/%cmd &/a fullscreen %cmd. Deliberately starts empty
// (unlike bootstrap, which seeds it from os.Environ()): tests want a
// known, controlled set of variables, not whatever happens to be in the
// process running `go test`.
func jobsAndEnvVarsEnv(t *testing.T) *Env {
	t.Helper()
	env := jobsEnv(t)
	fs, err := dirfs.New(t.TempDir())
	if err != nil {
		t.Fatalf("dirfs.New: %v", err)
	}
	if err := env.Namespace().BindFS(fs, "", "/env", ns.Replace); err != nil {
		t.Fatalf("bind /env: %v", err)
	}
	return env
}

// runEnvNative is runEnv's sibling for tests exercising a bareword
// native-program call (see kyu/eval's isNativeProgram, kyu/parser's
// WithNativeProgramLookup) -- runEnv's plain parser.New(src) has no
// native-program awareness, so a source string using bareword native
// syntax needs this variant instead to actually reach parseNativeCall.
func runEnvNative(t *testing.T, src string, env *Env) value.Value {
	t.Helper()
	p := parser.New(src, parser.WithNativeProgramLookup(func(name string) bool {
		return isNativeProgram(env, name)
	}))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("src %q: parse errors: %v", src, p.Errors())
	}
	v, err := Eval(prog, env)
	if err != nil {
		t.Fatalf("src %q: eval error: %v", src, err)
	}
	return v
}

func runEnv(t *testing.T, src string, env *Env) value.Value {
	t.Helper()
	p := parser.New(src)
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("src %q: parse errors: %v", src, p.Errors())
	}
	v, err := Eval(prog, env)
	if err != nil {
		t.Fatalf("src %q: eval error: %v", src, err)
	}
	return v
}

func runEnvErr(t *testing.T, src string, env *Env) error {
	t.Helper()
	p := parser.New(src)
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("src %q: parse errors: %v", src, p.Errors())
	}
	_, err := Eval(prog, env)
	if err == nil {
		t.Fatalf("src %q: expected an eval error, got none", src)
	}
	return err
}

func TestArithmetic(t *testing.T) {
	if v := run(t, `1 + 2 * 3`); v.(value.Int) != 7 {
		t.Errorf("got %v, want 7", v)
	}
	if v := run(t, `(1 + 2) * 3`); v.(value.Int) != 9 {
		t.Errorf("got %v, want 9", v)
	}
	if v := run(t, `7 / 2`); v.(value.Int) != 3 {
		t.Errorf("got %v, want 3", v)
	}
	if v := run(t, `7.0 / 2`); v.(value.Float) != 3.5 {
		t.Errorf("got %v, want 3.5", v)
	}
	if v := run(t, `-5 + 2`); v.(value.Int) != -3 {
		t.Errorf("got %v, want -3", v)
	}
	if v := run(t, `"hello, " + "world"`); v.(value.String) != "hello, world" {
		t.Errorf("got %v, want %q", v, "hello, world")
	}
	if v := run(t, `"" + ""`); v.(value.String) != "" {
		t.Errorf("got %v, want empty string", v)
	}
}

func TestStringPlusNonStringStillErrors(t *testing.T) {
	// + concatenates String+String only — no implicit stringification
	// of other kinds, matching kyu's general preference for explicit
	// conversions over silently guessing what a mixed-type + should do.
	runErr(t, `"n = " + 5`)
}

// TestListPlusListConcatenates is the regression test for a real,
// pre-existing gap surfaced while building native_programs: config.go's
// and cmd/9sh/main.go's own doc comments already documented "extend a
// config list with x := x + [\"mytool\"]" for fullscreen_programs before
// this session, but evalArith had no List+List case at all -- caught by
// smoke-testing native_programs extension against a real built binary,
// not by go test (nothing exercised list + list before).
func TestListPlusListConcatenates(t *testing.T) {
	v := run(t, `[1, 2] + [3, 4]`)
	list, ok := v.(*value.List)
	if !ok {
		t.Fatalf("got %#v (%s), want a List", v, v.Kind())
	}
	want := []int64{1, 2, 3, 4}
	if len(list.Elems) != len(want) {
		t.Fatalf("got %d elements, want %d: %v", len(list.Elems), len(want), list.Elems)
	}
	for i, w := range want {
		if int64(list.Elems[i].(value.Int)) != w {
			t.Errorf("element %d = %v, want %d", i, list.Elems[i], w)
		}
	}
}

// TestListPlusListSelfExtendPattern locks in the exact shape
// native_programs/fullscreen_programs extension actually uses:
// x := x + [...], reassigning the same name to its own extended value.
func TestListPlusListSelfExtendPattern(t *testing.T) {
	env := NewGlobalEnv(nil)
	env.Define("native_programs", value.NewList([]value.Value{value.String("9ed")}))
	runEnv(t, `native_programs := native_programs + ["sh"]`, env)
	got, _ := env.Get("native_programs")
	list := got.(*value.List)
	if len(list.Elems) != 2 || list.Elems[0].(value.String) != "9ed" || list.Elems[1].(value.String) != "sh" {
		t.Fatalf("got %v, want [9ed sh]", list.Elems)
	}
}

func TestComparisonAndLogic(t *testing.T) {
	if v := run(t, `1 < 2 && 2 < 3`); v != value.Bool(true) {
		t.Errorf("got %v, want true", v)
	}
	if v := run(t, `1 > 2 || 3 == 3`); v != value.Bool(true) {
		t.Errorf("got %v, want true", v)
	}
	if v := run(t, `!(1 == 2)`); v != value.Bool(true) {
		t.Errorf("got %v, want true", v)
	}
}

func TestDefineAndAssign(t *testing.T) {
	if v := run(t, "x := 5\nx = x + 1\nx"); v.(value.Int) != 6 {
		t.Errorf("got %v, want 6", v)
	}
}

func TestAssignUndefinedErrors(t *testing.T) {
	runErr(t, `x = 5`)
}

func TestFieldAccessAndAssign(t *testing.T) {
	v := run(t, `j := { status: "pending" }
j.status = "running"
j.status`)
	if v.(value.String) != "running" {
		t.Errorf("got %v, want running", v)
	}
}

func TestIfElse(t *testing.T) {
	if v := run(t, `if 1 < 2 { "yes" } else { "no" }`); v.(value.String) != "yes" {
		t.Errorf("got %v, want yes", v)
	}
	if v := run(t, `if 1 > 2 { "yes" } else { "no" }`); v.(value.String) != "no" {
		t.Errorf("got %v, want no", v)
	}
}

func TestWhileLoop(t *testing.T) {
	v := run(t, `i := 0
sum := 0
while i < 5 {
  sum = sum + i
  i = i + 1
}
sum`)
	if v.(value.Int) != 10 {
		t.Errorf("got %v, want 10 (0+1+2+3+4)", v)
	}
}

func TestWhileBreak(t *testing.T) {
	v := run(t, `i := 0
while i < 100 {
  if i == 3 { break }
  i = i + 1
}
i`)
	if v.(value.Int) != 3 {
		t.Errorf("got %v, want 3", v)
	}
}

func TestWhileContinue(t *testing.T) {
	v := run(t, `i := 0
sum := 0
while i < 5 {
  i = i + 1
  if i == 3 { continue }
  sum = sum + i
}
sum`)
	if v.(value.Int) != 12 {
		t.Errorf("got %v, want 12 (1+2+4+5, 3 skipped)", v)
	}
}

func TestNestedWhileBreakOnlyExitsInner(t *testing.T) {
	v := run(t, `outer := 0
inner_total := 0
while outer < 3 {
  j := 0
  while true {
    if j == 2 { break }
    inner_total = inner_total + 1
    j = j + 1
  }
  outer = outer + 1
}
inner_total`)
	if v.(value.Int) != 6 {
		t.Errorf("got %v, want 6 (3 outer iterations x 2 inner each)", v)
	}
}

func TestClosureCall(t *testing.T) {
	if v := run(t, `add := { |a, b| a + b }
add(2, 3)`); v.(value.Int) != 5 {
		t.Errorf("got %v, want 5", v)
	}
}

func TestClosureDefaultParamUsedWhenOmitted(t *testing.T) {
	if v := run(t, `add := { |a, b = 10| a + b }
add(2)`); v.(value.Int) != 12 {
		t.Errorf("got %v, want 12 (2 + default 10)", v)
	}
}

func TestClosureDefaultParamOverriddenWhenSupplied(t *testing.T) {
	if v := run(t, `add := { |a, b = 10| a + b }
add(2, 5)`); v.(value.Int) != 7 {
		t.Errorf("got %v, want 7 (2 + explicit 5)", v)
	}
}

func TestClosureDefaultParamCanReferenceEarlierParam(t *testing.T) {
	if v := run(t, `f := { |a, b = a| a + b }
f(4)`); v.(value.Int) != 8 {
		t.Errorf("got %v, want 8 (4 + default b=a=4)", v)
	}
}

func TestClosureTooFewArgsWithoutDefaultsErrors(t *testing.T) {
	runErr(t, `f := { |a, b = 10| a + b }
f()`)
}

func TestClosureRecursionStillWorksWithDefaults(t *testing.T) {
	v := run(t, `fact := { |n, acc = 1| if n <= 1 { acc } else { fact(n - 1, n * acc) } }
fact(5)`)
	if v.(value.Int) != 120 {
		t.Errorf("got %v, want 120", v)
	}
}

func TestFormat(t *testing.T) {
	if v := run(t, `format("hello {}, you are {}", "world", 42)`); v.(value.String) != "hello world, you are 42" {
		t.Errorf("got %v, want %q", v, "hello world, you are 42")
	}
	if v := run(t, `"world" | format("hello {}")`); v.(value.String) != "hello world" {
		t.Errorf("piped got %v, want %q", v, "hello world")
	}
}

func TestFormatPlaceholderCountMismatchErrors(t *testing.T) {
	runErr(t, `format("hello {}", "a", "b")`)
	runErr(t, `format("hello {} {}", "a")`)
}

func TestExitCodeNilBeforeAnyForegroundCommand(t *testing.T) {
	if v := run(t, `exit_code()`); v.Kind() != "null" {
		t.Errorf("got %v, want null", v)
	}
}

func TestExitCodeAfterForegroundExternalCall(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	v := runEnv(t, `%sh "-c" "exit 3"
exit_code()`, env)
	if v.(value.Int) != 3 {
		t.Errorf("got %v, want 3", v)
	}
}

func TestExitCodeAfterDirectExecFallback(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := NewGlobalEnv(nil) // no namespace: runExternalDirect path
	v := runEnv(t, `%sh "-c" "exit 7"
exit_code()`, env)
	if v.(value.Int) != 7 {
		t.Errorf("got %v, want 7", v)
	}
}

func TestExitCodeAfterPassthrough(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	markFullscreen(env, "sh")
	runEnv(t, `%sh "-c" "exit 5"`, env)
	v := runEnv(t, `exit_code()`, env)
	if v.(value.Int) != 5 {
		t.Errorf("got %v, want 5", v)
	}
}

func TestLogicalAndRunsRightOnlyIfLeftCommandSucceeded(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	// left succeeds (exit 0) -> right runs, its own exit code (0) is
	// the chain's result
	if v := runEnv(t, `%sh "-c" "exit 0" && %sh "-c" "exit 0"`, env); v.(value.Bool) != true {
		t.Errorf("got %v, want true (both succeeded)", v)
	}
	// left fails -> right must NOT run at all; use a marker file to
	// prove it, not just the chain's own boolean result
	dir := t.TempDir()
	marker := dir + "/ran"
	runEnv(t, `%sh "-c" "exit 1" && %sh "-c" "touch `+marker+`"`, env)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("right side ran even though the left command failed")
	}
}

func TestLogicalAndFailsIfRightCommandFails(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	v := runEnv(t, `%sh "-c" "exit 0" && %sh "-c" "exit 1"`, env)
	if v.(value.Bool) != false {
		t.Errorf("got %v, want false -- the chain's own final command failed", v)
	}
}

func TestLogicalOrRunsRightOnlyIfLeftCommandFailed(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	if v := runEnv(t, `%sh "-c" "exit 0" || %sh "-c" "exit 1"`, env); v.(value.Bool) != true {
		t.Errorf("got %v, want true (left already succeeded, right never ran)", v)
	}
	if v := runEnv(t, `%sh "-c" "exit 1" || %sh "-c" "exit 0"`, env); v.(value.Bool) != true {
		t.Errorf("got %v, want true (left failed, right ran and succeeded)", v)
	}
	if v := runEnv(t, `%sh "-c" "exit 1" || %sh "-c" "exit 1"`, env); v.(value.Bool) != false {
		t.Errorf("got %v, want false (both failed)", v)
	}
}

func TestLogicalChainOfThreeCommands(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	v := runEnv(t, `%sh "-c" "exit 0" && %sh "-c" "exit 0" && %sh "-c" "exit 1"`, env)
	if v.(value.Bool) != false {
		t.Errorf("got %v, want false -- third command in the chain failed", v)
	}
}

func TestLogicalAndBadCommandCountsAsFailure(t *testing.T) {
	env := jobsEnv(t)
	dir := t.TempDir()
	marker := dir + "/ran"
	runEnv(t, `%this-command-does-not-exist-9sh && %sh "-c" "touch `+marker+`"`, env)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("right side ran even though the left command failed to start")
	}
}

// TestLogicalAndStoredCommandResultUsesPlainTruthiness locks in the
// "storing a %cmd result first is an explicit opt-out" design: once a
// %cmd's result is captured in a variable, && / || see it as an
// ordinary (always-truthy-as-Bytes) value, not exit-status-aware --
// only a bare %cmd written directly as an operand gets that treatment.
func TestLogicalAndStoredCommandResultUsesPlainTruthiness(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	v := runEnv(t, `x := %sh "-c" "exit 1"
x && true`, env)
	if v.(value.Bool) != true {
		t.Errorf("got %v, want true -- x is just Bytes (always truthy), exit code not consulted once stored", v)
	}
}

func TestLogicalAndPlainValuesUnaffected(t *testing.T) {
	if v := run(t, `1 < 2 && 2 < 3`); v.(value.Bool) != true {
		t.Errorf("got %v, want true", v)
	}
	if v := run(t, `false && true`); v.(value.Bool) != false {
		t.Errorf("got %v, want false", v)
	}
}

func TestWherePipeline(t *testing.T) {
	src := `jobs := [{name: "a", ok: true}, {name: "b", ok: false}, {name: "c", ok: true}]
jobs | where { |j| j.ok } | count()`
	if v := run(t, src); v.(value.Int) != 2 {
		t.Errorf("got %v, want 2", v)
	}
}

func TestSelectPipeline(t *testing.T) {
	src := `t := [{a: 1, b: 2}, {a: 3, b: 4}]
t | select("a")`
	v := run(t, src)
	lst := v.(*value.List)
	if len(lst.Elems) != 2 {
		t.Fatalf("want 2 rows, got %d", len(lst.Elems))
	}
	rec := lst.Elems[0].(*value.Record)
	if len(rec.Keys()) != 1 || rec.Keys()[0] != "a" {
		t.Errorf("want only field a, got %v", rec.Keys())
	}
}

func TestGetFieldReadsByRuntimeName(t *testing.T) {
	src := `r := {a: 1, b: "two"}
get_field("b", r)`
	if v := run(t, src); v != value.String("two") {
		t.Errorf("got %#v, want String(\"two\")", v)
	}
}

func TestGetFieldPipesRecordAsSubject(t *testing.T) {
	src := `r := {a: 1, b: "two"}
r | get_field("a")`
	if v := run(t, src); v != value.Int(1) {
		t.Errorf("got %#v, want Int(1)", v)
	}
}

func TestGetFieldMissingFieldIsHardError(t *testing.T) {
	src := `r := {a: 1}
get_field("nope", r)`
	if err := runErr(t, src); err == nil {
		t.Fatal("expected a hard error for a missing field, got none")
	}
}

func TestGetFieldNonRecordIsHardError(t *testing.T) {
	if err := runErr(t, `get_field("a", 1)`); err == nil {
		t.Fatal("expected a hard error for a non-record subject, got none")
	}
}

func TestGetFieldComposesWithEachForPropertyList(t *testing.T) {
	src := `r := {name: "foo.txt", size: 42}
["name", "size"] | each { |p| get_field(p, r) }`
	v := run(t, src)
	lst := v.(*value.List)
	if len(lst.Elems) != 2 || lst.Elems[0] != value.String("foo.txt") || lst.Elems[1] != value.Int(42) {
		t.Errorf("got %#v, want [\"foo.txt\", 42]", lst.Elems)
	}
}

func TestSortByFieldName(t *testing.T) {
	src := `t := [{n: 3}, {n: 1}, {n: 2}]
t | sort_by("n")`
	v := run(t, src)
	lst := v.(*value.List)
	want := []int64{1, 2, 3}
	for i, w := range want {
		rec := lst.Elems[i].(*value.Record)
		n, _ := rec.Get("n")
		if int64(n.(value.Int)) != w {
			t.Errorf("index %d: got %v, want %d", i, n, w)
		}
	}
}

func TestSortByClosure(t *testing.T) {
	src := `t := [{n: 3}, {n: 1}, {n: 2}]
t | sort_by({ |r| 0 - r.n })`
	v := run(t, src)
	lst := v.(*value.List)
	n, _ := lst.Elems[0].(*value.Record).Get("n")
	if int64(n.(value.Int)) != 3 {
		t.Errorf("want first=3 (descending via negated key), got %v", n)
	}
}

func TestGroupBy(t *testing.T) {
	src := `t := [{k: "a", v: 1}, {k: "b", v: 2}, {k: "a", v: 3}]
t | group_by("k")`
	v := run(t, src)
	lst := v.(*value.List)
	if len(lst.Elems) != 2 {
		t.Fatalf("want 2 groups, got %d", len(lst.Elems))
	}
	g0 := lst.Elems[0].(*value.Record)
	key, _ := g0.Get("key")
	if key.(value.String) != "a" {
		t.Errorf("want first group key 'a', got %v", key)
	}
	items, _ := g0.Get("items")
	if len(items.(*value.List).Elems) != 2 {
		t.Errorf("want group 'a' to have 2 items, got %d", len(items.(*value.List).Elems))
	}
}

func TestEachMutatesRecordsInPlace(t *testing.T) {
	src := `jobs := [{status: "pending"}, {status: "pending"}]
jobs | each { |j| j.status = "done" }
jobs | where { |j| j.status == "done" } | count()`
	if v := run(t, src); v.(value.Int) != 2 {
		t.Errorf("got %v, want 2 (records are reference types, each's mutation is visible via the original binding)", v)
	}
}

func TestTakeAndFirst(t *testing.T) {
	src := `t := [1, 2, 3, 4, 5]
t | take(2)`
	v := run(t, src)
	if len(v.(*value.List).Elems) != 2 {
		t.Errorf("want 2 elements, got %d", len(v.(*value.List).Elems))
	}
	if v := run(t, `[10, 20] | first`); v.(value.Int) != 10 {
		t.Errorf("got %v, want 10", v)
	}
	if v := run(t, `[] | first`); v.Kind() != "null" {
		t.Errorf("got %v, want null", v)
	}
}

func TestLast(t *testing.T) {
	if v := run(t, `[10, 20, 30] | last`); v.(value.Int) != 30 {
		t.Errorf("got %v, want 30", v)
	}
	if v := run(t, `[] | last`); v.Kind() != "null" {
		t.Errorf("got %v, want null", v)
	}
}

func TestLastWithCount(t *testing.T) {
	v := run(t, `[1, 2, 3, 4, 5] | last(2)`)
	elems := v.(*value.List).Elems
	if len(elems) != 2 || elems[0].(value.Int) != 4 || elems[1].(value.Int) != 5 {
		t.Errorf("got %v, want [4, 5]", v)
	}
	if v := run(t, `[1, 2] | last(0)`); len(v.(*value.List).Elems) != 0 {
		t.Errorf("got %v, want []", v)
	}
	if v := run(t, `[1, 2] | last(5)`); len(v.(*value.List).Elems) != 2 {
		t.Errorf("got %v, want [1, 2] (count larger than list)", v)
	}
}

func TestSkip(t *testing.T) {
	v := run(t, `[1, 2, 3, 4, 5] | skip(2)`)
	elems := v.(*value.List).Elems
	if len(elems) != 3 || elems[0].(value.Int) != 3 {
		t.Errorf("got %v, want [3, 4, 5]", v)
	}
}

func TestReverse(t *testing.T) {
	v := run(t, `[1, 2, 3] | reverse`)
	elems := v.(*value.List).Elems
	if len(elems) != 3 || elems[0].(value.Int) != 3 || elems[2].(value.Int) != 1 {
		t.Errorf("got %v, want [3, 2, 1]", v)
	}
}

func TestUniq(t *testing.T) {
	v := run(t, `[1, 2, 2, 3, 1, 1] | uniq`)
	elems := v.(*value.List).Elems
	if len(elems) != 3 {
		t.Fatalf("got %v, want 3 unique elements", v)
	}
	want := []int64{1, 2, 3}
	for i, w := range want {
		if int64(elems[i].(value.Int)) != w {
			t.Errorf("elem %d = %v, want %d (first-occurrence order)", i, elems[i], w)
		}
	}
}

func TestFlatten(t *testing.T) {
	v := run(t, `[[1, 2], 3, [4, [5, 6]]] | flatten`)
	elems := v.(*value.List).Elems
	// one level only: [1,2] splices to 1,2; 3 passes through; [4,[5,6]]
	// splices to 4,[5,6] -- the nested [5,6] stays a List, not further
	// flattened. 5 top-level elements: 1, 2, 3, 4, [5,6].
	if len(elems) != 5 {
		t.Fatalf("got %d elements, want 5: %v", len(elems), v)
	}
	if _, ok := elems[4].(*value.List); !ok {
		t.Errorf("last element should still be a nested List, got %T", elems[4])
	}
}

func TestJoin(t *testing.T) {
	if v := run(t, `["a", "b", "c"] | join(",")`); v.(value.String) != "a,b,c" {
		t.Errorf("got %v, want a,b,c", v)
	}
	// join uses .String() on any element kind, not just strings
	if v := run(t, `[1, 2, 3] | join("-")`); v.(value.String) != "1-2-3" {
		t.Errorf("got %v, want 1-2-3", v)
	}
}

func TestSumMinMaxAvg(t *testing.T) {
	if v := run(t, `[1, 2, 3, 4] | sum`); v.(value.Int) != 10 {
		t.Errorf("sum got %v, want 10", v)
	}
	if v := run(t, `[3, 1, 4, 1, 5] | min`); v.(value.Int) != 1 {
		t.Errorf("min got %v, want 1", v)
	}
	if v := run(t, `[3, 1, 4, 1, 5] | max`); v.(value.Int) != 5 {
		t.Errorf("max got %v, want 5", v)
	}
	if v := run(t, `[1, 2] | avg`); v.(value.Float) != 1.5 {
		t.Errorf("avg got %v, want 1.5 (not integer-divided)", v)
	}
	runErr(t, `[] | avg`)
	if v := run(t, `[] | min`); v.Kind() != "null" {
		t.Errorf("min of empty = %v, want null", v)
	}
}

func TestAnyAll(t *testing.T) {
	if v := run(t, `[1, 2, 3] | any({ |x| x > 2 })`); v.(value.Bool) != true {
		t.Errorf("any got %v, want true", v)
	}
	if v := run(t, `[1, 2, 3] | any({ |x| x > 5 })`); v.(value.Bool) != false {
		t.Errorf("any got %v, want false", v)
	}
	if v := run(t, `[1, 2, 3] | all({ |x| x > 0 })`); v.(value.Bool) != true {
		t.Errorf("all got %v, want true", v)
	}
	if v := run(t, `[1, 2, 3] | all({ |x| x > 1 })`); v.(value.Bool) != false {
		t.Errorf("all got %v, want false", v)
	}
	// vacuously true for an empty list
	if v := run(t, `[] | all({ |x| x > 0 })`); v.(value.Bool) != true {
		t.Errorf("all of empty = %v, want true", v)
	}
}

func TestToJSON(t *testing.T) {
	v := run(t, `{name: "a", count: 3, ok: true} | to_json`)
	s := string(v.(value.String))
	if !strings.Contains(s, `"name":"a"`) || !strings.Contains(s, `"count":3`) {
		t.Fatalf("to_json output = %q, missing expected fields", s)
	}
}

func TestFromJSON(t *testing.T) {
	v := run(t, `"{\"name\": \"a\", \"count\": 3, \"ok\": true}" | from_json`)
	rec := v.(*value.Record)
	if v, _ := rec.Get("name"); v.(value.String) != "a" {
		t.Errorf("name = %v, want a", v)
	}
	if v, _ := rec.Get("count"); v.(value.Int) != 3 {
		t.Errorf("count = %v, want 3", v)
	}
	if v, _ := rec.Get("ok"); v.(value.Bool) != true {
		t.Errorf("ok = %v, want true", v)
	}
}

func TestFromJSONBadInputIsErrorVal(t *testing.T) {
	v := run(t, `"not json" | from_json`)
	// invalid JSON's raw decode target is `any`, and "not json" isn't
	// valid JSON at all, so json.Unmarshal itself fails -> ErrorVal.
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("want ErrorVal, got %#v", v)
	}
}

func TestSplitTrimReplaceContains(t *testing.T) {
	v := run(t, `"a,b,c" | split(",")`)
	elems := v.(*value.List).Elems
	if len(elems) != 3 || elems[1].(value.String) != "b" {
		t.Errorf("split got %v, want [a b c]", v)
	}
	if v := run(t, `"  hi  " | trim`); v.(value.String) != "hi" {
		t.Errorf("trim got %q, want %q", v, "hi")
	}
	if v := run(t, `"hello world" | replace("world", "there")`); v.(value.String) != "hello there" {
		t.Errorf("replace got %q, want %q", v, "hello there")
	}
	if v := run(t, `"hello world" | contains("wor")`); v.(value.Bool) != true {
		t.Errorf("contains got %v, want true", v)
	}
	if v := run(t, `"hello world" | contains("xyz")`); v.(value.Bool) != false {
		t.Errorf("contains got %v, want false", v)
	}
}

func TestLen(t *testing.T) {
	if v := run(t, `len("hello")`); v.(value.Int) != 5 {
		t.Errorf("len(str) got %v, want 5", v)
	}
	if v := run(t, `[1, 2, 3, 4] | len`); v.(value.Int) != 4 {
		t.Errorf("len(list) got %v, want 4", v)
	}
	runErr(t, `len(5)`)
}

func TestRepeat(t *testing.T) {
	if v := run(t, `repeat(5, "-")`); v.(value.String) != "-----" {
		t.Errorf("repeat got %q, want %q", v, "-----")
	}
	if v := run(t, `"ab" | repeat(3)`); v.(value.String) != "ababab" {
		t.Errorf("repeat(piped) got %q, want %q", v, "ababab")
	}
	if v := run(t, `repeat(0, "x")`); v.(value.String) != "" {
		t.Errorf("repeat(0, ...) got %q, want empty", v)
	}
	runErr(t, `repeat(-1, "x")`)
}

func TestPadLeftPadRight(t *testing.T) {
	if v := run(t, `pad_left(5, "ab")`); v.(value.String) != "   ab" {
		t.Errorf("pad_left got %q, want %q", v, "   ab")
	}
	if v := run(t, `pad_right(5, "ab")`); v.(value.String) != "ab   " {
		t.Errorf("pad_right got %q, want %q", v, "ab   ")
	}
	// already >= width is a no-op, not truncation or doubling
	if v := run(t, `pad_left(1, "toolong")`); v.(value.String) != "toolong" {
		t.Errorf("pad_left no-op got %q, want %q", v, "toolong")
	}
	if v := run(t, `pad_right(1, "toolong")`); v.(value.String) != "toolong" {
		t.Errorf("pad_right no-op got %q, want %q", v, "toolong")
	}
	// custom multi-rune fill tiles, not just repeats its first rune
	if v := run(t, `pad_left(6, "0", "42")`); v.(value.String) != "000042" {
		t.Errorf("pad_left with fill got %q, want %q", v, "000042")
	}
	if v := run(t, `"id" | pad_right(4)`); v.(value.String) != "id  " {
		t.Errorf("pad_right(piped) got %q, want %q", v, "id  ")
	}
	runErr(t, `pad_left(-1, "x")`)
	runErr(t, `pad_left(5, "", "x")`)
}

func TestUpperLower(t *testing.T) {
	if v := run(t, `upper("Hello World")`); v.(value.String) != "HELLO WORLD" {
		t.Errorf("upper got %q", v)
	}
	if v := run(t, `"Hello World" | lower`); v.(value.String) != "hello world" {
		t.Errorf("lower got %q", v)
	}
}

func TestStartsWithEndsWith(t *testing.T) {
	if v := run(t, `starts_with("He", "Hello")`); v.(value.Bool) != true {
		t.Errorf("starts_with got %v, want true", v)
	}
	if v := run(t, `starts_with("lo", "Hello")`); v.(value.Bool) != false {
		t.Errorf("starts_with got %v, want false", v)
	}
	if v := run(t, `"Hello" | ends_with("lo")`); v.(value.Bool) != true {
		t.Errorf("ends_with got %v, want true", v)
	}
	if v := run(t, `ends_with("He", "Hello")`); v.(value.Bool) != false {
		t.Errorf("ends_with got %v, want false", v)
	}
}

func TestContainsOnList(t *testing.T) {
	if v := run(t, `[1, 2, 3] | contains(2)`); v.(value.Bool) != true {
		t.Errorf("contains got %v, want true", v)
	}
	if v := run(t, `[1, 2, 3] | contains(9)`); v.(value.Bool) != false {
		t.Errorf("contains got %v, want false", v)
	}
	// string contains behavior is unchanged
	if v := run(t, `"hello world" | contains("wor")`); v.(value.Bool) != true {
		t.Errorf("contains(string) got %v, want true", v)
	}
}

func TestIndexOf(t *testing.T) {
	if v := run(t, `index_of("l", "hello")`); v.(value.Int) != 2 {
		t.Errorf("index_of(string) got %v, want 2", v)
	}
	if v := run(t, `index_of("z", "hello")`); v.(value.Int) != -1 {
		t.Errorf("index_of(string, not found) got %v, want -1", v)
	}
	if v := run(t, `[10, 20, 30] | index_of(20)`); v.(value.Int) != 1 {
		t.Errorf("index_of(list) got %v, want 1", v)
	}
	if v := run(t, `[10, 20, 30] | index_of(99)`); v.(value.Int) != -1 {
		t.Errorf("index_of(list, not found) got %v, want -1", v)
	}
}

func TestToIntToFloat(t *testing.T) {
	if v := run(t, `to_int("42")`); v.(value.Int) != 42 {
		t.Errorf("to_int got %v, want 42", v)
	}
	if v := run(t, `to_int(3.9)`); v.(value.Int) != 3 {
		t.Errorf("to_int(float) got %v, want 3 (truncated)", v)
	}
	if v := run(t, `to_int(5)`); v.(value.Int) != 5 {
		t.Errorf("to_int(int) got %v, want 5 (identity)", v)
	}
	if v := run(t, `to_int("nope")`); v.Kind() != "error" {
		t.Fatalf("to_int(bad string) got %#v, want ErrorVal", v)
	}
	if v := run(t, `to_float("3.14")`); v.(value.Float) != 3.14 {
		t.Errorf("to_float got %v, want 3.14", v)
	}
	if v := run(t, `to_float(5)`); v.(value.Float) != 5 {
		t.Errorf("to_float(int) got %v, want 5", v)
	}
	if v := run(t, `to_float("nope")`); v.Kind() != "error" {
		t.Fatalf("to_float(bad string) got %#v, want ErrorVal", v)
	}
	// a script's own args are always String — this is the load-bearing case
	if v := run(t, `to_int("5") + 10`); v.(value.Int) != 15 {
		t.Errorf("to_int arithmetic got %v, want 15", v)
	}
}

func TestToStr(t *testing.T) {
	cases := []struct{ src, want string }{
		{`to_str(42)`, "42"},
		{`to_str(3.5)`, "3.5"},
		{`to_str(true)`, "true"},
		{`to_str("already")`, "already"}, // unquoted, passed through
		{`42 | to_str`, "42"},
		{`to_str(1) + "x"`, "1x"},
	}
	for _, c := range cases {
		v := run(t, c.src)
		s, ok := v.(value.String)
		if !ok || string(s) != c.want {
			t.Errorf("%s = %#v, want String %q", c.src, v, c.want)
		}
	}
	// A %cmd's output (Bytes) becomes its text, so it can go on into
	// string builtins — format("{}") still shows the "<N bytes>" summary.
	env, _ := jobsEnvWithManager(t)
	v := runEnv(t, `%echo "captured" | to_str | trim`, env)
	if s, ok := v.(value.String); !ok || string(s) != "captured" {
		t.Errorf(`%%echo "captured" | to_str | trim = %#v, want "captured"`, v)
	}
	v = runEnv(t, "k := { 6 * 7 } &\nk | wait\nk.stdout | to_str", env)
	if s, ok := v.(value.String); !ok || string(s) != "42" {
		t.Errorf("an in-process job's stdout | to_str = %#v, want \"42\"", v)
	}
	// Must agree with format("{}", v) for every kind, compound ones included. (Bytes excepted, above)
	for _, lit := range []string{`42`, `3.5`, `"s"`, `[1, "a", [2]]`, `{a: 1, b: "x"}`, `/tmp/x`} {
		a := run(t, "to_str("+lit+")")
		b := run(t, `format("{}", `+lit+")")
		if !value.Equal(a, b) {
			t.Errorf("to_str(%s) = %#v, format gives %#v", lit, a, b)
		}
	}
}

func TestErrCheckAborts(t *testing.T) {
	err := runErr(t, `error("boom")?`)
	if err.Error() != "boom" {
		t.Errorf("got %v, want boom", err)
	}
}

func TestErrorValueIsFalsyInWhere(t *testing.T) {
	src := `t := [1, 2, 3]
t | where { |x| if x == 2 { error("nope") } else { true } }`
	v := run(t, src)
	lst := v.(*value.List)
	if len(lst.Elems) != 2 {
		t.Fatalf("want 2 (row 2 excluded via falsy ErrorVal, no abort), got %d: %v", len(lst.Elems), lst)
	}
}

func TestExternalCallCat(t *testing.T) {
	if _, err := exec.LookPath("cat"); err != nil {
		t.Skip("cat not on PATH")
	}
	v := run(t, `"hello" | %cat`)
	b := v.(value.Bytes)
	if string(b) != "hello\n" {
		t.Errorf("got %q, want %q", string(b), "hello\n")
	}
}

func TestExternalCallBadCommand(t *testing.T) {
	v := run(t, `%this-command-does-not-exist-9sh`)
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("want ErrorVal for a missing command, got %#v", v)
	}
}

// TestPassthroughInheritsRealStdio locks in a fullscreen %cmd's whole
// reason for taking a different path than an ordinary one: unlike %cmd
// (always job-tracked, output buffered into a growBuf and only returned
// after the job finishes — see runExternalViaJob), a fullscreen %cmd
// outside the TUI connects the subprocess directly to 9sh's own
// stdout/stderr, with no job created at all.
func TestPassthroughInheritsRealStdio(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env, mgr := jobsEnvWithManager(t)
	markFullscreen(env, "echo")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	v := runEnv(t, `%echo "hello-passthrough"`, env)
	os.Stdout = origStdout
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	if string(captured) != "hello-passthrough\n" {
		t.Fatalf("stdout = %q, want %q", captured, "hello-passthrough\n")
	}
	if _, ok := v.(value.Null); !ok {
		t.Fatalf("want value.Null (nothing to capture), got %#v", v)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("a fullscreen %%cmd must not create a job, got %d", len(mgr.List()))
	}
}

// TestPassthroughBlockedByEnv locks in cmd/9sh's TUI guard:
// SetPassthroughBlocked makes a fullscreen %cmd fail with an ErrorVal
// instead of touching os.Stdin/Stdout/Stderr at all, when no
// FullscreenHandler is registered to take the checkout-and-pty-handoff
// path instead -- see Env.SetPassthroughBlocked's doc comment for why
// the TUI needs this (a real subprocess sharing the terminal would race
// tui.App.Run's own raw-mode stdin reader).
func TestPassthroughBlockedByEnv(t *testing.T) {
	env := jobsEnv(t)
	markFullscreen(env, "echo")
	env.SetPassthroughBlocked("not supported here")
	v := runEnv(t, `%echo "should not run"`, env)
	ev, ok := v.(value.ErrorVal)
	if !ok {
		t.Fatalf("want ErrorVal, got %#v", v)
	}
	if !strings.Contains(ev.Msg, "not supported here") {
		t.Fatalf("error = %q, want it to mention the blocked reason", ev.Msg)
	}
}

// TestExternalCallComputedNameRuns is %(expr)'s basic eval-level test —
// open item #4, the %-sigil counterpart to @(expr). See
// externalCallName (external.go) for where the computed name is
// resolved, before argument evaluation, fullscreen_programs, and
// native_programs are ever consulted.
func TestExternalCallComputedNameRuns(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env := jobsEnv(t)
	v := runEnv(t, `name := "echo"
%(name) "hi-from-computed-name"`, env)
	if string(v.(value.Bytes)) != "hi-from-computed-name\n" {
		t.Fatalf("stdout = %q, want %q", v, "hi-from-computed-name\n")
	}
}

// TestExternalCallComputedNameAcceptsAnyExpr confirms the operand isn't
// limited to a bare variable — any expression works, same as
// @(expr)'s own operand (see TestExternalCallComputedNameAcceptsArbitraryExpr,
// the parser-level version of this same check).
func TestExternalCallComputedNameAcceptsAnyExpr(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env := jobsEnv(t)
	v := runEnv(t, `prefix := "ec"
%(prefix + "ho") "hi"`, env)
	if string(v.(value.Bytes)) != "hi\n" {
		t.Fatalf("stdout = %q, want %q", v, "hi\n")
	}
}

// TestExternalCallComputedNameRejectsNonString confirms a computed name
// that isn't a String is a clear in-stream error (via externalCallName),
// not a panic or a confusing failure from deeper in runExternal.
func TestExternalCallComputedNameRejectsNonString(t *testing.T) {
	env := jobsEnv(t)
	err := runEnvErr(t, `%(5) "x"`, env)
	if !strings.Contains(err.Error(), "command name must be a string") {
		t.Fatalf("error = %v, want it to mention the name must be a string", err)
	}
}

// TestExternalCallPathNameRuns covers %/abs/path and %./rel/path: the
// name skips PATH lookup, and a relative one resolves against cd()'s
// working directory, not the test process's own.
func TestExternalCallPathNameRuns(t *testing.T) {
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Skip("echo not on PATH")
	}
	env := jobsEnv(t)
	v := runEnv(t, "%"+echo+` "abs"`, env)
	if string(v.(value.Bytes)) != "abs\n" {
		t.Fatalf("stdout = %q, want %q", v, "abs\n")
	}

	dir := t.TempDir()
	script := filepath.Join(dir, "hello.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho rel-$1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	v = runEnv(t, `cd("`+dir+`")
%./hello.sh "x"`, env)
	if b, ok := v.(value.Bytes); !ok || string(b) != "rel-x\n" {
		t.Fatalf("stdout = %q, want %q", v, "rel-x\n")
	}
}

// TestExternalCallComputedNameAcceptsPath confirms %(expr) takes a
// Path as well as a String.
func TestExternalCallComputedNameAcceptsPath(t *testing.T) {
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Skip("echo not on PATH")
	}
	env := jobsEnv(t)
	v := runEnv(t, `p := `+echo+`
%(p) "via-path"`, env)
	if string(v.(value.Bytes)) != "via-path\n" {
		t.Fatalf("stdout = %q, want %q", v, "via-path\n")
	}
}

// TestExternalCallPathNameNamespaceOnly confirms a command name that
// only exists in the namespace (here /jobs/clone) is a clear error,
// foreground and background, not a bare exec "no such file".
func TestExternalCallPathNameNamespaceOnly(t *testing.T) {
	env := jobsEnv(t)
	v := runEnv(t, `%/jobs/clone`, env)
	ev, ok := v.(value.ErrorVal)
	if !ok || !strings.Contains(ev.Msg, "command is a namespace path") {
		t.Fatalf("want namespace-path ErrorVal, got %#v", v)
	}
	err := runEnvErr(t, `%/jobs/clone &`, env)
	if !strings.Contains(err.Error(), "command is a namespace path") {
		t.Fatalf("error = %v, want namespace-path error", err)
	}
}

// TestExternalCallPathNameMatchesProgramLists confirms a path-form name
// is matched against fullscreen_programs/native_programs by basename,
// so %/usr/bin/vim keeps vim's fullscreen treatment.
func TestExternalCallPathNameMatchesProgramLists(t *testing.T) {
	env := jobsEnv(t)
	markFullscreen(env, "vim")
	markNative(env, "9ed")
	if !isFullscreenProgram(env, "/usr/bin/vim") || !isFullscreenProgram(env, "./vim") {
		t.Error("path-form vim not matched as fullscreen")
	}
	if !isNativeProgram(env, "./bin/9ed") {
		t.Error("path-form 9ed not matched as native")
	}
	if isFullscreenProgram(env, "/usr/bin/vim/") {
		t.Error("trailing-slash path must not match")
	}
}

// TestExternalCallComputedNameRespectsFullscreenPrograms mirrors
// TestPassthroughInheritsRealStdio exactly, but with %(name) in place
// of %echo — confirming isFullscreenProgram's check (runExternal) sees
// the *resolved* name, not "" or some placeholder, for the computed
// form.
func TestExternalCallComputedNameRespectsFullscreenPrograms(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env, mgr := jobsEnvWithManager(t)
	markFullscreen(env, "echo")

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	v := runEnv(t, `name := "echo"
%(name) "hello-computed-fullscreen"`, env)
	os.Stdout = origStdout
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	if string(captured) != "hello-computed-fullscreen\n" {
		t.Fatalf("stdout = %q, want %q", captured, "hello-computed-fullscreen\n")
	}
	if _, ok := v.(value.Null); !ok {
		t.Fatalf("want value.Null (nothing to capture), got %#v", v)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("a fullscreen %%(...) must not create a job, got %d", len(mgr.List()))
	}
}

// TestExternalCallComputedNameFullscreenRejectsBackground confirms
// evalBackgroundSubprocess's fullscreen guard also sees the resolved
// name for the computed form, not just the literal %cmd one.
func TestExternalCallComputedNameFullscreenRejectsBackground(t *testing.T) {
	env := jobsEnv(t)
	markFullscreen(env, "echo")
	err := runEnvErr(t, `name := "echo"
%(name) &`, env)
	if !strings.Contains(err.Error(), "needs a live terminal") {
		t.Fatalf("error = %v, want it to mention a live terminal", err)
	}
}

// TestExternalCallComputedNameCanBackground confirms %(expr) & still
// produces an ordinary subprocess job (evalBackgroundSubprocess), with
// the resolved name as argv[0] — not the in-process path, and not some
// placeholder/empty argv0.
func TestExternalCallComputedNameCanBackground(t *testing.T) {
	skipUnlessOnPath(t, "true")
	env := jobsEnv(t)
	v := runEnv(t, `name := "true"
j := %(name) &
j | wait
j.status`, env)
	st := v.(*value.Record)
	state, _ := st.Get("state")
	if state.(value.String) != "done" {
		t.Fatalf("state = %v, want done", state)
	}
	kind, _ := st.Get("kind")
	if kind.(value.String) != "subprocess" {
		t.Fatalf("kind = %v, want subprocess", kind)
	}
}

// TestFullscreenTUIAttachedSetsExitCode locks in a real gap found and
// fixed 2026-09-08: the TUI-attached path (a FullscreenHandler
// registered, e.g. by package replui) used to never call
// Env.SetLastExitCode at all -- onDone only wrote back checkouts --
// so exit_code() went stale after running a fullscreen %cmd inside the
// interactive TUI, the primary way 9sh is used today. This handler
// never actually starts cmd; it calls onDone directly with a real
// *exec.ExitError (obtained by actually running a failing command),
// simulating what package replui's fullscreenExitedMsg handling does
// once a real pty-hosted child exits -- what's under test is
// exitCodeFromWaitErr's translation, not process management itself,
// which TestPassthroughInheritsRealStdio above already covers.
func TestFullscreenTUIAttachedSetsExitCode(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	realExitErr := exec.Command("sh", "-c", "exit 3").Run()
	if realExitErr == nil {
		t.Fatal("expected `sh -c \"exit 3\"` to fail")
	}

	env := jobsEnv(t)
	markFullscreen(env, "sh")
	env.SetPassthroughBlocked("blocked for this test")
	env.SetFullscreenHandler(func(cmd *exec.Cmd, onDone func(err error)) {
		onDone(realExitErr)
	})

	runEnv(t, `%sh "-c" "exit 3"`, env)

	code := env.LastExitCode()
	if code == nil || *code != 3 {
		t.Fatalf("LastExitCode() = %v, want 3", code)
	}
}

func TestPassthroughBadCommandIsErrorVal(t *testing.T) {
	env := jobsEnv(t)
	markFullscreen(env, "this-command-does-not-exist-9sh")
	v := runEnv(t, `%this-command-does-not-exist-9sh`, env)
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("want ErrorVal for a missing command, got %#v", v)
	}
}

func skipUnlessOnPath(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not on PATH", name)
	}
}

func TestKyuNamespaceUnionExpr(t *testing.T) {
	v := run(t, `a := /local/bin
b := /n/host/bin
a + b`)
	u, ok := v.(value.NSUnion)
	if !ok {
		t.Fatalf("want NSUnion, got %T", v)
	}
	if len(u.Paths) != 2 || u.Paths[0] != "/local/bin" || u.Paths[1] != "/n/host/bin" {
		t.Fatalf("got %v", u)
	}
}

func TestBackgroundWithoutNamespaceErrors(t *testing.T) {
	runErr(t, `%true &`)
}

func TestBindWithoutNamespaceErrors(t *testing.T) {
	runErr(t, `bind /a, /b`)
}

func TestKyuBindGraftsExistingNamespacePath(t *testing.T) {
	env := jobsEnv(t)
	runEnv(t, `bind /jobs, /j2`, env)

	namespace := env.Namespace()
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "u", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := walkAll(ctx, root, []string{"j2", "clone"}); err != nil {
		t.Fatalf("walk /j2/clone after bind: %v", err)
	}
}

func TestUnbindWithoutNamespaceErrors(t *testing.T) {
	runErr(t, `unbind /a`)
}

func TestUnbindNothingBoundIsError(t *testing.T) {
	env := jobsEnv(t)
	runEnvErr(t, `unbind /nothing-here`, env)
}

func TestUnbindRemovesWhatWasBound(t *testing.T) {
	env := jobsEnv(t)
	runEnv(t, `bind /jobs, /j2`, env)

	namespace := env.Namespace()
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "u", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := walkAll(ctx, root, []string{"j2", "clone"}); err != nil {
		t.Fatalf("walk /j2/clone after bind: %v", err)
	}

	runEnv(t, `unbind /j2`, env)
	if _, err := walkAll(ctx, root, []string{"j2", "clone"}); err == nil {
		t.Fatal("expected /j2/clone to be unreachable after unbind, but walk succeeded")
	}
	// unbinding again (nothing left there now) is an error, not a no-op
	runEnvErr(t, `unbind /j2`, env)
}

func TestBackgroundJobLifecycle(t *testing.T) {
	skipUnlessOnPath(t, "true")
	env := jobsEnv(t)
	v := runEnv(t, `j := %true &
j | wait
j`, env)
	rec, ok := v.(*value.Record)
	if !ok {
		t.Fatalf("want a job record, got %T", v)
	}
	status, ok := rec.Get("status")
	if !ok {
		t.Fatal("job record missing status field")
	}
	st, ok := status.(*value.Record)
	if !ok {
		t.Fatalf("want status to decode as a record, got %#v", status)
	}
	state, _ := st.Get("state")
	if state.(value.String) != "done" {
		t.Fatalf("state = %v, want done", state)
	}
}

// TestBackgroundPtyResize is the kyu-level counterpart to
// job.TestPtyJobResize: `&pty` opts a backgrounded %cmd into a real
// pty, status.pty reports it, and ctl resize actually changes what the
// child sees, proven against the real stty(1) binary. There's no kyu
// syntax yet to feed a backgrounded job's stdin (see
// evalBackgroundSubprocess's own doc comment), so this can't use the
// job-level test's "block on a stdin read, then resize, then unblock"
// synchronization; instead the child busy-polls stty size in a loop
// until it's no longer the pty's all-zero default, which is
// deterministic (not a sleep-and-hope) regardless of exactly when the
// resize call reaches it.
func TestBackgroundPtyResize(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	skipUnlessOnPath(t, "stty")
	env := jobsEnv(t)
	runEnv(t, `j := %sh "-c" "while [ \"$(stty size)\" = \"0 0\" ]; do :; done; stty size" &pty`, env)
	status := runEnv(t, `j.status`, env).(*value.Record)
	pty, ok := status.Get("pty")
	if !ok || pty != value.Bool(true) {
		t.Fatalf("status.pty = %v (ok=%v), want true", pty, ok)
	}
	runEnv(t, `j.ctl = "resize 40 120"`, env)

	v := runEnv(t, `j | wait
j.stdout`, env)
	if got := strings.TrimSpace(string(v.(value.Bytes))); got != "40 120" {
		t.Fatalf("stty size = %q, want %q", got, "40 120")
	}
}

// TestBackgroundPtyStdinScripting proves the other half of the stdin
// gap this round closed: a pty job's "stdin" field (buildJobRecord) is
// writable, unlike a plain job's (pre-closed immediately, see
// evalBackgroundSubprocess's own comment) -- `j.stdin = "..."` reaches
// the real child, exactly like typing at a real terminal.
func TestBackgroundPtyStdinScripting(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	runEnv(t, `j := %sh "-c" "read x; echo got $x" &pty`, env)
	runEnv(t, `j.stdin = "hello\n"`, env)
	v := runEnv(t, `j | wait
j.stdout`, env)
	// A pty echoes input back (cooked-mode ECHO), so stdout also
	// contains the "hello" that was written to stdin, not just the
	// command's own "got hello" output -- Contains, not an exact match.
	if got := string(v.(value.Bytes)); !strings.Contains(got, "got hello") {
		t.Fatalf("stdout = %q, want it to contain %q", got, "got hello")
	}
}

// TestBackgroundPlainJobStdinFieldStaysClosed confirms a plain
// (non-pty) job's writable "stdin" field is present (so `j.stdin =
// "..."` doesn't fail with "no such field") but errors, since
// evalBackgroundSubprocess still pre-closes it immediately -- the
// long-standing "no input redirection" limitation is otherwise
// unchanged by adding pty jobs.
func TestBackgroundPlainJobStdinFieldStaysClosed(t *testing.T) {
	skipUnlessOnPath(t, "true")
	env := jobsEnv(t)
	runEnv(t, `j := %true &`, env)
	err := runEnvErr(t, `j.stdin = "hello\n"`, env)
	if err == nil {
		t.Fatal("want an error writing to a plain job's pre-closed stdin")
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Errorf("error %q should say stdin is closed", err)
	}
}

// TestBackgroundPtyRejectedForInprocJob: `&pty` only makes sense for a
// subprocess job (job.SetPty itself rejects an inproc job — there's no
// OS process to attach a pty to), so evalBackground must reject it
// before ever reaching evalBackgroundInproc, with a clear error rather
// than a silent no-op or a confusing job.go-level failure.
func TestBackgroundPtyRejectedForInprocJob(t *testing.T) {
	env := jobsEnv(t)
	err := runEnvErr(t, `{ 6 * 7 } &pty`, env)
	if err == nil {
		t.Fatal("want an error backgrounding in-process kyu code with &pty")
	}
	if !strings.Contains(err.Error(), "in-process") {
		t.Errorf("error %q should say &pty isn't supported for in-process jobs", err)
	}
}

func TestBackgroundJobKillViaCtlField(t *testing.T) {
	skipUnlessOnPath(t, "sleep")
	env := jobsEnv(t)
	// "start" returns only once the process has actually been exec'd (or
	// failed to start) — see job.go's start(), which calls cmd.Start()
	// synchronously — so there's no race needing a retry/sleep here.
	runEnv(t, `j := %sleep 5 &`, env)
	runEnv(t, `j.ctl = "kill"`, env)
	v := runEnv(t, `j | wait
j.status`, env)
	st := v.(*value.Record)
	state, _ := st.Get("state")
	if state.(value.String) != "killed" {
		t.Fatalf("state = %v, want killed", state)
	}
}

// TestBackgroundClosureLifecycle confirms `{ ... } &` -- open-item #2, a
// bare closure literal immediately backgrounded and auto-invoked with
// zero arguments (see evalBackgroundInproc's own doc comment for why
// that auto-invoke exists: evaluating a *ast.Closure node on its own
// just produces a value, it doesn't run the body). No skipUnlessOnPath:
// unlike every other background test in this file, this never spawns a
// real subprocess.
func TestBackgroundClosureLifecycle(t *testing.T) {
	env := jobsEnv(t)
	v := runEnv(t, `j := { 6 * 7 } &
j | wait
j.stdout`, env)
	if string(v.(value.Bytes)) != "42" {
		t.Fatalf("stdout = %q, want %q", v, "42")
	}
}

// TestBackgroundCallExprLifecycle confirms the other open-item #2
// example, `f(21) &` -- a call expression, which (unlike a bare closure
// literal) already runs when evaluated, so evalBackgroundInproc doesn't
// need to special-case it at all.
func TestBackgroundCallExprLifecycle(t *testing.T) {
	env := jobsEnv(t)
	v := runEnv(t, `f := { |x| x * 2 }
j := f(21) &
j | wait
j.stdout`, env)
	if string(v.(value.Bytes)) != "42" {
		t.Fatalf("stdout = %q, want %q", v, "42")
	}
}

// TestBackgroundInprocDoesNotShareEnvWithForeground confirms the
// snapshot-not-shared design (see evalBackgroundInproc's own doc
// comment): a variable defined in the background job's own scope must
// not leak back into the foreground Env backgrounding it ran from --
// that would mean the two shared live state, exactly what running
// against a brand-new root Env exists to avoid.
func TestBackgroundInprocDoesNotShareEnvWithForeground(t *testing.T) {
	env := jobsEnv(t)
	runEnv(t, `x := "foreground"
j := { x := "background"; x } &
j | wait`, env)
	v := runEnv(t, `x`, env)
	if string(v.(value.String)) != "foreground" {
		t.Fatalf("foreground x = %v, want unchanged %q (background job leaked into foreground Env)", v, "foreground")
	}
}

// TestForegroundCancelStopsWhileLoop is the core-mechanism test for the
// residual gap left after items 1 and 2: interrupting a *foreground*
// pure-kyu compute loop (`while true {}` typed directly at the prompt,
// not backgrounded). Wires Env.SetCancelContext/CancelFunc directly, the
// same way replui/kyurepl.go's submit() and cmd/9sh's repl() now do,
// without going through either entry point -- proving the shared
// mechanism (evalWhile's own cancellation check, unchanged since item 2)
// works for a live, ordinary Eval() call, not just evalBackgroundInproc's
// own private Env.
func TestForegroundCancelStopsWhileLoop(t *testing.T) {
	env := NewGlobalEnv(nil)
	ctx, cancel := context.WithCancel(context.Background())
	env.SetCancelContext(ctx, cancel)

	p := parser.New(`i := 0
while true { i = i + 1 }`)
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse errors: %v", p.Errors())
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := Eval(prog, env)
		errCh <- err
	}()

	// Give the loop a moment to actually be running (not merely about
	// to start) before cancelling it -- a cancel landing before the
	// goroutine is even scheduled would still be caught by evalWhile's
	// very first iteration check, so this is about testing a
	// genuinely-running loop's cancellation, not the mechanism's
	// correctness (already covered either way).
	time.Sleep(20 * time.Millisecond)
	fn := env.CancelFunc()
	if fn == nil {
		t.Fatal("CancelFunc() should be set while the loop is running")
	}
	fn()

	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "context canceled") {
			t.Fatalf("err = %v, want a context-canceled error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling did not stop the loop within 5s")
	}
	// Eval itself never clears CancelContext -- only submit()/repl()
	// do that, themselves, after Eval returns (see their own doc
	// comments) -- so it's still the same (now-cancelled) ctx here.
	if env.CancelContext() != ctx {
		t.Fatal("CancelContext() should still be the ctx this test registered")
	}
}

// TestForegroundCancelStopsUnboundedRecursion is
// TestForegroundCancelStopsWhileLoop's counterpart for the other
// unbounded-evaluation shape callClosure's cancellation check exists
// for (see its own doc comment): unbounded self-recursion, not a while
// loop. maxCallDepth (callable.go) already makes this fail cleanly
// regardless (see TestUnboundedRecursionFailsCleanlyInForeground) --
// this confirms an explicit cancel *also* works, stopping it well
// before maxCallDepth would have.
func TestForegroundCancelStopsUnboundedRecursion(t *testing.T) {
	env := NewGlobalEnv(nil)
	ctx, cancel := context.WithCancel(context.Background())
	env.SetCancelContext(ctx, cancel)
	cancel() // cancelled up front: even the first call should refuse to run

	p := parser.New(`loop := { loop() }
loop()`)
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse errors: %v", p.Errors())
	}
	_, err := Eval(prog, env)
	if err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("err = %v, want a context-canceled error", err)
	}
}

// TestBackgroundWhileLoopKillIsCooperative is the real regression test
// for open-item #2's hard part: a backgrounded `while true {}` must
// actually be killable (evalWhile's cancellation check), landing in
// StateFailed like job.KindInproc's own TestInprocKillIsCooperativeCancellation
// (job/job_test.go) already establishes for a bare ctx.Done() loop --
// this is the same thing reached through real kyu source instead.
func TestBackgroundWhileLoopKillIsCooperative(t *testing.T) {
	env := jobsEnv(t)
	runEnv(t, `j := { i := 0; while true { i = i + 1 } } &`, env)
	// Give the job's goroutine a moment to actually be running the loop
	// (not merely allocated) before killing it -- AllocInproc's start
	// spawns a goroutine rather than blocking until it's scheduled, so
	// unlike a subprocess job's synchronous cmd.Start() (see
	// TestBackgroundJobKillViaCtlField's own comment), there's a real
	// (if narrow) race here. A kill landing before the goroutine even
	// starts would still be caught by evalWhile's very first iteration
	// check, so this sleep is about testing a genuinely-running loop's
	// cancellation, not about correctness of the mechanism itself.
	time.Sleep(20 * time.Millisecond)
	runEnv(t, `j.ctl = "kill"`, env)
	v := runEnv(t, `j | wait
j.status`, env)
	st := v.(*value.Record)
	state, _ := st.Get("state")
	if state.(value.String) != "failed" {
		t.Fatalf("state = %v, want failed (ctx.Err() surfaces as a plain failure for an in-process job, same as job.KindInproc's own tests)", state)
	}
}

// TestBackgroundUnboundedRecursionFailsCleanly is a real regression
// test found while writing this feature: unbounded self-recursion
// (`loop := { loop() }`) isn't actually stoppable in time by
// callClosure's cancellation check alone (see its own doc comment) --
// plain Go recursion has no natural yield point, so thousands of calls
// happen in well under a millisecond, blowing the goroutine's stack
// before any kill could land. That used to be a fatal, unrecoverable
// runtime error taking down the *entire* 9sh process -- not just this
// one job -- reachable even in the foreground with no backgrounding at
// all (`loop()` alone, never mind `&`). maxCallDepth (callable.go) is
// what actually prevents it: the job now finishes quickly instead of
// crashing or hanging, its "nested more than N deep" error on stderr
// like any other kyu runtime error (StateDone, not StateFailed --
// matching how a subprocess's nonzero exit isn't a job failure either;
// see evalBackgroundInproc's own doc comment).
func TestBackgroundUnboundedRecursionFailsCleanly(t *testing.T) {
	env := jobsEnv(t)
	runEnv(t, `loop := { loop() }
j := loop() &`, env)
	v := runEnv(t, `j | wait
j.stderr`, env)
	if !strings.Contains(string(v.(value.Bytes)), "nested more than") {
		t.Fatalf("stderr = %q, want it to mention recursion depth", v)
	}
}

// TestUnboundedRecursionFailsCleanlyInForeground is
// TestBackgroundUnboundedRecursionFailsCleanly's foreground counterpart
// -- maxCallDepth applies unconditionally (see callClosure's own doc
// comment), not only to backgrounded jobs, since the crash it prevents
// has nothing to do with backgrounding.
func TestUnboundedRecursionFailsCleanlyInForeground(t *testing.T) {
	err := runErr(t, `loop := { loop() }
loop()`)
	if !strings.Contains(err.Error(), "nested more than") {
		t.Fatalf("error = %v, want it to mention recursion depth", err)
	}
}

// TestBackgroundInprocRejectsRemoteHost confirms evalBackgroundInproc's
// local-only restriction (see its own doc comment for why: sending a
// live Go closure across a 9P wire to a different 9sh process is a
// different, much bigger feature than this implements). Binds a second,
// independent job.FS at /n/fakehost/jobs -- enough for @fakehost{}'s own
// walkability check to succeed and set a proxy jobRoot (isProxyJobRoot),
// without needing a real remote peer; %cmd & remains fully functional
// through the exact same mount (evalBackgroundSubprocess is unaffected
// by this restriction).
func TestBackgroundInprocRejectsRemoteHost(t *testing.T) {
	env := jobsEnv(t)
	if err := env.Namespace().BindFS(job.New(job.NewManager()), "", "/n/fakehost/jobs", ns.Replace); err != nil {
		t.Fatalf("bind /n/fakehost/jobs: %v", err)
	}
	err := runEnvErr(t, `@fakehost { 5 & }`, env)
	if !strings.Contains(err.Error(), "remote host") {
		t.Fatalf("error = %v, want it to mention backgrounding on a remote host isn't supported", err)
	}
}

func TestJobCtlFieldRejectsNonString(t *testing.T) {
	skipUnlessOnPath(t, "true")
	env := jobsEnv(t)
	runEnv(t, `j := %true &`, env)
	runEnvErr(t, `j.ctl = 5`, env)
}

func TestJobStatusFieldIsReadOnly(t *testing.T) {
	skipUnlessOnPath(t, "true")
	env := jobsEnv(t)
	runEnv(t, `j := %true &`, env)
	runEnvErr(t, `j.status = "done"`, env)
}

// jobsEnvWithManager is jobsEnv but also returns the *job.Manager, for
// tests that need to observe job creation directly (e.g. via List())
// rather than only through kyu-visible effects.
func jobsEnvWithManager(t *testing.T) (*Env, *job.Manager) {
	t.Helper()
	mgr := job.NewManager()
	namespace := nsfs.New()
	if err := namespace.BindFS(job.New(mgr), "", "/jobs", ns.Replace); err != nil {
		t.Fatalf("bootstrap bind /jobs: %v", err)
	}
	env := NewGlobalEnv(namespace)
	env.SetLocalJobManager(mgr)
	return env, mgr
}

func TestForegroundExternalCallRoutesThroughJobsWhenNamespacePresent(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env, mgr := jobsEnvWithManager(t)
	if len(mgr.List()) != 0 {
		t.Fatalf("expected 0 jobs before any %%cmd, got %d", len(mgr.List()))
	}
	v := runEnv(t, `%echo "hello job-routed"`, env)
	if string(v.(value.Bytes)) != "hello job-routed\n" {
		t.Fatalf("stdout = %q, want %q", v, "hello job-routed\n")
	}
	if len(mgr.List()) != 1 {
		t.Fatalf("expected 1 job after a foreground %%cmd, got %d", len(mgr.List()))
	}
	st := mgr.List()[0].Status()
	if st.State != job.StateDone {
		t.Fatalf("job state = %v, want done", st.State)
	}
}

// TestForegroundExternalCallInheritsProcessEnv locks in the os/exec
// default this repo's cmd/9sh relies on for -listen-unix's _9SH_UNIX_SOCK
// export (see cmd/9sh/main.go's bootstrap): a job whose kyu script never
// calls SetEnv leaves Cmd.Env nil, which os/exec defines as "inherit the
// current process's environment" -- so anything 9sh itself has in its own
// environment (a namespace socket path, PATH, etc.) reaches every %cmd
// job for free, with no per-job wiring.
func TestForegroundExternalCallInheritsProcessEnv(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	t.Setenv("NINESH_TEST_INHERITED_VAR", "inherited-value")
	env := jobsEnv(t)
	v := runEnv(t, `%sh "-c" "echo -n $NINESH_TEST_INHERITED_VAR"`, env)
	if string(v.(value.Bytes)) != "inherited-value" {
		t.Fatalf("stdout = %q, want %q", v, "inherited-value")
	}
}

func TestForegroundExternalCallStdinRoutedThroughJob(t *testing.T) {
	skipUnlessOnPath(t, "cat")
	env := jobsEnv(t)
	v := runEnv(t, `"piped in" | %cat`, env)
	if string(v.(value.Bytes)) != "piped in\n" {
		t.Fatalf("stdout = %q, want %q", v, "piped in\n")
	}
}

func TestForegroundExternalCallBadCommandStillErrorVal(t *testing.T) {
	env := jobsEnv(t)
	v := run(t, `%this-command-does-not-exist-9sh`) // no namespace: direct-exec fallback path
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("direct-exec path: want ErrorVal, got %#v", v)
	}
	v2 := runEnv(t, `%this-command-does-not-exist-9sh`, env) // job-routed path
	if _, ok := v2.(value.ErrorVal); !ok {
		t.Fatalf("job-routed path: want ErrorVal, got %#v", v2)
	}
}

// TestForegroundExternalCallForwardsStderr locks in the fix for stderr
// silently vanishing on a bare foreground %cmd: job.go captures a
// subprocess's stderr into its own growBuf (same as stdout), so unlike
// the no-namespace direct-exec fallback (which wires cmd.Stderr =
// os.Stderr live), the job-routed path has to explicitly read it back
// and forward it after the job finishes -- see runExternalViaJob.
func TestCdBadPathIsErrorVal(t *testing.T) {
	env := jobsEnv(t)
	v := runEnv(t, `cd("/this/path/does/not/exist/anywhere")`, env)
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("want ErrorVal for a nonexistent path, got %#v", v)
	}
	if env.Cwd() != "" {
		t.Fatalf("Cwd should be unchanged after a failed cd, got %q", env.Cwd())
	}
}

func TestCdAffectsForegroundExternalCall(t *testing.T) {
	skipUnlessOnPath(t, "pwd")
	dir := t.TempDir()
	env := jobsEnv(t)
	runEnv(t, `cd("`+dir+`")`, env)
	v := runEnv(t, `%pwd`, env)
	if string(v.(value.Bytes)) != dir+"\n" {
		t.Fatalf("pwd output = %q, want %q", v, dir+"\n")
	}
}

func TestCdAffectsDirectExecFallback(t *testing.T) {
	skipUnlessOnPath(t, "pwd")
	dir := t.TempDir()
	env := NewGlobalEnv(nil) // no namespace: %pwd goes through runExternalDirect
	runEnv(t, `cd("`+dir+`")`, env)
	v := runEnv(t, `%pwd`, env)
	if string(v.(value.Bytes)) != dir+"\n" {
		t.Fatalf("pwd output = %q, want %q", v, dir+"\n")
	}
}

func TestCdAffectsPassthrough(t *testing.T) {
	skipUnlessOnPath(t, "pwd")
	dir := t.TempDir()
	env := jobsEnv(t)
	markFullscreen(env, "pwd")
	runEnv(t, `cd("`+dir+`")`, env)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	runEnv(t, `%pwd`, env)
	os.Stdout = origStdout
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	if string(captured) != dir+"\n" {
		t.Fatalf("pwd output = %q, want %q", captured, dir+"\n")
	}
}

func TestCdAffectsBackgroundJob(t *testing.T) {
	skipUnlessOnPath(t, "pwd")
	dir := t.TempDir()
	env := jobsEnv(t)
	runEnv(t, `cd("`+dir+`")`, env)
	v := runEnv(t, `j := %pwd &
j | wait
j.stdout`, env)
	if string(v.(value.Bytes)) != dir+"\n" {
		t.Fatalf("pwd output = %q, want %q", v, dir+"\n")
	}
}

func TestPwdFallsBackToOsGetwdBeforeCd(t *testing.T) {
	env := NewGlobalEnv(nil)
	wantDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	v := runEnv(t, `pwd()`, env)
	if string(v.(value.String)) != wantDir {
		t.Fatalf("pwd() = %q, want %q (os.Getwd fallback)", v, wantDir)
	}
}

func TestPwdReflectsCd(t *testing.T) {
	dir := t.TempDir()
	env := NewGlobalEnv(nil)
	runEnv(t, `cd("`+dir+`")`, env)
	v := runEnv(t, `pwd()`, env)
	if string(v.(value.String)) != dir {
		t.Fatalf("pwd() = %q, want %q", v, dir)
	}
}

// TestCdRelativePathResolvesAgainstCwd locks in the fix for a relative
// cd(...) argument being os.Stat-ed (and stored) unresolved -- it used
// to check the real OS process's own working directory instead of
// kyu's virtual cwd, and on success stored the bare relative string, so
// a later pwd() reported a fragment like "sub" instead of a real path.
func TestCdRelativePathResolvesAgainstCwd(t *testing.T) {
	base := t.TempDir()
	sub := filepath.Join(base, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	env := NewGlobalEnv(nil)
	runEnv(t, `cd("`+base+`")`, env)
	runEnv(t, `cd("sub")`, env)
	v := runEnv(t, `pwd()`, env)
	if string(v.(value.String)) != sub {
		t.Fatalf("pwd() = %q, want %q", v, sub)
	}
}

// TestCdRelativePathResolvesAgainstOsGetwdBeforeAnyCd covers the same
// resolution when cd() has never been called yet, so effectiveCwd falls
// back to the real process's os.Getwd() as the base.
func TestCdRelativePathResolvesAgainstOsGetwdBeforeAnyCd(t *testing.T) {
	start, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(start, "testdata_cd_relative")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(sub) })
	env := NewGlobalEnv(nil)
	runEnv(t, `cd("testdata_cd_relative")`, env)
	v := runEnv(t, `pwd()`, env)
	if string(v.(value.String)) != sub {
		t.Fatalf("pwd() = %q, want %q", v, sub)
	}
}

func TestGetenvSetenvUnsetenvRoundTrip(t *testing.T) {
	env := jobsAndEnvVarsEnv(t)
	if v := runEnv(t, `getenv("NINESH_TEST_VAR")`, env); v != (value.Null{}) {
		t.Fatalf("unset getenv = %v, want null", v)
	}
	runEnv(t, `setenv("NINESH_TEST_VAR", "hello")`, env)
	if v := runEnv(t, `getenv("NINESH_TEST_VAR")`, env); v.(value.String) != "hello" {
		t.Fatalf("getenv after setenv = %q, want %q", v, "hello")
	}
	runEnv(t, `unsetenv("NINESH_TEST_VAR")`, env)
	if v := runEnv(t, `getenv("NINESH_TEST_VAR")`, env); v != (value.Null{}) {
		t.Fatalf("getenv after unsetenv = %v, want null", v)
	}
}

// getenv tells set-to-empty, unset and unreadable apart, so ?? and if
// can act on "unset" alone.
func TestGetenvUnsetEmptyAndUnreadable(t *testing.T) {
	env := jobsAndEnvVarsEnv(t)
	runEnv(t, `setenv("EMPTY", "")`, env)
	cases := []struct{ src, want string }{
		{`getenv("EMPTY")`, ""},
		{`getenv("EMPTY") ?? "d"`, ""}, // set to empty is a choice ?? keeps
		{`getenv("NOPE") ?? "d"`, "d"},
		{`if getenv("NOPE") { "set" } else { "unset" }`, "unset"},
		{`if getenv("EMPTY") { "set" } else { "unset" }`, "set"},
	}
	for _, c := range cases {
		v := runEnv(t, c.src, env)
		s, ok := v.(value.String)
		if !ok || string(s) != c.want {
			t.Errorf("%s = %v, want %q", c.src, v, c.want)
		}
	}
	// No /env in the namespace at all: nothing is set.
	if v := runEnv(t, `getenv("X")`, jobsEnv(t)); v != (value.Null{}) {
		t.Errorf("getenv with no /env = %v, want null", v)
	}
}

func TestGetenvUnreadableIsAnError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SECRET"), []byte("x"), 0o000); err != nil {
		t.Fatal(err)
	}
	env := jobsEnv(t)
	fsys, err := dirfs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.Namespace().BindFS(fsys, "", "/env", ns.Replace); err != nil {
		t.Fatal(err)
	}
	v := runEnv(t, `getenv("SECRET")`, env)
	if _, ok := v.(value.ErrorVal); !ok {
		t.Fatalf("unreadable getenv = %v, want an error value", v)
	}
	if v := runEnv(t, `getenv("SECRET") ?? "d"`, env); v != value.String("d") {
		t.Errorf("?? on an unreadable var = %v, want d", v)
	}
}

func TestSetenvWithoutNamespaceErrors(t *testing.T) {
	runErr(t, `setenv("X", "y")`)
}

func TestSetenvAffectsForegroundExternalCall(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsAndEnvVarsEnv(t)
	runEnv(t, `setenv("NINESH_TEST_VAR", "from-setenv")`, env)
	v := runEnv(t, `%sh "-c" "echo -n $NINESH_TEST_VAR"`, env)
	if string(v.(value.Bytes)) != "from-setenv" {
		t.Fatalf("stdout = %q, want %q", v, "from-setenv")
	}
}

func TestSetenvAffectsBackgroundJob(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsAndEnvVarsEnv(t)
	runEnv(t, `setenv("NINESH_TEST_VAR", "from-setenv-bg")`, env)
	v := runEnv(t, `j := %sh "-c" "echo -n $NINESH_TEST_VAR" &
j | wait
j.stdout`, env)
	if string(v.(value.Bytes)) != "from-setenv-bg" {
		t.Fatalf("stdout = %q, want %q", v, "from-setenv-bg")
	}
}

func TestSetenvAffectsPassthrough(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsAndEnvVarsEnv(t)
	markFullscreen(env, "sh")
	runEnv(t, `setenv("NINESH_TEST_VAR", "from-setenv-dollar")`, env)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	runEnv(t, `%sh "-c" "echo -n $NINESH_TEST_VAR"`, env)
	os.Stdout = origStdout
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	if string(captured) != "from-setenv-dollar" {
		t.Fatalf("stdout = %q, want %q", captured, "from-setenv-dollar")
	}
}

// writeProbeScript creates a tiny executable shell script named
// "probe-tool" in dir, printing marker to stdout -- a command that
// exists ONLY in dir, nowhere on this test process's own real PATH, so
// finding it at all proves setenv("PATH", ...) actually changed command
// *resolution*, not just what a child sees about its own environment
// (the gap pathresolve.LookPath exists to close -- see its doc comment).
func writeProbeScript(t *testing.T, dir, marker string) {
	t.Helper()
	path := dir + "/probe-tool"
	script := "#!/bin/sh\necho -n " + marker + "\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestSetenvPathAffectsForegroundCommandResolution(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	dir := t.TempDir()
	writeProbeScript(t, dir, "found-it")
	env := jobsAndEnvVarsEnv(t)

	// Without the override, the tool genuinely can't be found -- proves
	// the later success isn't a coincidence of it already being on this
	// test process's real PATH.
	if v := runEnv(t, `%probe-tool`, env); !isErrorVal(v) {
		t.Fatalf("expected ErrorVal before setenv(PATH), got %#v", v)
	}

	runEnv(t, `setenv("PATH", "`+dir+`")`, env)
	v := runEnv(t, `%probe-tool`, env)
	if string(v.(value.Bytes)) != "found-it" {
		t.Fatalf("stdout = %q, want %q", v, "found-it")
	}
}

func TestSetenvPathAffectsBackgroundJobResolution(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	dir := t.TempDir()
	writeProbeScript(t, dir, "found-it-bg")
	env := jobsAndEnvVarsEnv(t)
	runEnv(t, `setenv("PATH", "`+dir+`")`, env)

	v := runEnv(t, `j := %probe-tool &
j | wait
j.stdout`, env)
	if string(v.(value.Bytes)) != "found-it-bg" {
		t.Fatalf("stdout = %q, want %q", v, "found-it-bg")
	}
}

func TestSetenvPathAffectsPassthroughResolution(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	dir := t.TempDir()
	writeProbeScript(t, dir, "found-it-dollar")
	env := jobsAndEnvVarsEnv(t)
	markFullscreen(env, "probe-tool")
	runEnv(t, `setenv("PATH", "`+dir+`")`, env)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStdout := os.Stdout
	os.Stdout = w
	runEnv(t, `%probe-tool`, env)
	os.Stdout = origStdout
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stdout: %v", err)
	}
	if string(captured) != "found-it-dollar" {
		t.Fatalf("stdout = %q, want %q", captured, "found-it-dollar")
	}
}

func isErrorVal(v value.Value) bool {
	_, ok := v.(value.ErrorVal)
	return ok
}

// globEnv is a jobsEnv plus /testdir bound (dirfs) over a fresh scratch
// directory -- for tests exercising glob(pattern).
func globEnv(t *testing.T) (*Env, string) {
	t.Helper()
	env := jobsEnv(t)
	dir := t.TempDir()
	fs, err := dirfs.New(dir)
	if err != nil {
		t.Fatalf("dirfs.New: %v", err)
	}
	if err := env.Namespace().BindFS(fs, "", "/testdir", ns.Replace); err != nil {
		t.Fatalf("bind /testdir: %v", err)
	}
	return env, dir
}

func TestGlobMatchesFiles(t *testing.T) {
	env, dir := globEnv(t)
	for _, name := range []string{"a.go", "b.go", "c.txt"} {
		if err := os.WriteFile(dir+"/"+name, []byte("x"), 0644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	v := runEnv(t, `glob("/testdir/*.go")`, env)
	lst, ok := v.(*value.List)
	if !ok {
		t.Fatalf("want List, got %#v", v)
	}
	if len(lst.Elems) != 2 {
		t.Fatalf("got %d matches, want 2: %v", len(lst.Elems), v)
	}
	if lst.Elems[0].(value.Path) != "/testdir/a.go" || lst.Elems[1].(value.Path) != "/testdir/b.go" {
		t.Errorf("got %v, want sorted [/testdir/a.go /testdir/b.go]", v)
	}
}

func TestGlobNoMatchesReturnsEmptyList(t *testing.T) {
	env, _ := globEnv(t)
	v := runEnv(t, `glob("/testdir/*.nonexistent")`, env)
	lst, ok := v.(*value.List)
	if !ok || len(lst.Elems) != 0 {
		t.Fatalf("want empty List, got %#v", v)
	}
}

func TestGlobIsPipeable(t *testing.T) {
	env, dir := globEnv(t)
	for _, name := range []string{"a.go", "b.go"} {
		if err := os.WriteFile(dir+"/"+name, []byte("x"), 0644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}
	v := runEnv(t, `glob("/testdir/*.go") | count`, env)
	if v.(value.Int) != 2 {
		t.Fatalf("got %v, want 2", v)
	}
}

func TestGlobBadDirectoryIsErrorVal(t *testing.T) {
	env := jobsEnv(t)
	v := runEnv(t, `glob("/nonexistent-dir/*.go")`, env)
	if !isErrorVal(v) {
		t.Fatalf("want ErrorVal, got %#v", v)
	}
}

func TestGlobWithoutNamespaceErrors(t *testing.T) {
	runErr(t, `glob("/local/*.go")`)
}

// TestForegroundExternalCallInheritsProcessEnv above already locks in
// that a job without /env bound (jobsEnv, not jobsAndEnvVarsEnv) still
// inherits this test process's own environment unchanged — envSlice
// returning nil for "no /env bound" must not regress that.

func TestInterruptHandlerSetAndCleared(t *testing.T) {
	env := jobsEnv(t)
	if env.InterruptHandler() != nil {
		t.Fatal("InterruptHandler should start nil")
	}
	called := false
	env.SetInterruptHandler(func() { called = true })
	h := env.InterruptHandler()
	if h == nil {
		t.Fatal("InterruptHandler should return the registered handler")
	}
	h()
	if !called {
		t.Fatal("the registered handler should have run")
	}
	env.SetInterruptHandler(nil)
	if env.InterruptHandler() != nil {
		t.Fatal("InterruptHandler should be nil after clearing")
	}
}

func TestForegroundExternalCallSetsAndClearsInterruptHandler(t *testing.T) {
	skipUnlessOnPath(t, "echo")
	env := jobsEnv(t)
	runEnv(t, `%echo "hi"`, env)
	if env.InterruptHandler() != nil {
		t.Fatal("InterruptHandler should be cleared once the foreground command returns")
	}
}

func TestForegroundExternalCallForwardsStderr(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	origStderr := os.Stderr
	os.Stderr = w
	v := runEnv(t, `%sh "-c" "echo -n out-text; echo -n err-text 1>&2"`, env)
	os.Stderr = origStderr
	w.Close()

	captured, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("reading captured stderr: %v", err)
	}

	if string(v.(value.Bytes)) != "out-text" {
		t.Fatalf("stdout = %q, want %q", v, "out-text")
	}
	if string(captured) != "err-text" {
		t.Fatalf("stderr forwarded = %q, want %q", captured, "err-text")
	}
}

func TestForegroundExternalCallNonzeroExitIsNotAnError(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	env := jobsEnv(t)
	v := runEnv(t, `%sh "-c" "exit 3"`, env)
	if _, ok := v.(value.ErrorVal); ok {
		t.Fatalf("a nonzero exit should be ordinary data, not ErrorVal, got %#v", v)
	}
	if _, ok := v.(value.Bytes); !ok {
		t.Fatalf("want value.Bytes, got %T", v)
	}
}

func TestHostBuiltin(t *testing.T) {
	want, err := os.Hostname()
	if err != nil {
		t.Skipf("os.Hostname unavailable: %v", err)
	}
	v := run(t, `host()`)
	s, ok := v.(value.String)
	if !ok {
		t.Fatalf("host() = %#v, want a string", v)
	}
	if string(s) != want {
		t.Fatalf("host() = %q, want %q", s, want)
	}
}
