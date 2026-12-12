// Package eval is a tree-walking evaluator for kyu's ast.Program.
package eval

import (
	"fmt"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/ast"
	"github.com/sandgorgon/9sh/kyu/token"
	"github.com/sandgorgon/9sh/kyu/value"
)

// NewGlobalEnv returns a root Env pre-populated with the built-in
// pipe-stage functions, so they resolve through ordinary Ident lookup —
// kyu treats where/select/etc. as plain functions, not keywords.
// namespace may be nil (bind and job-backgrounding then fail with a
// clear error instead of a nil-pointer panic) for callers — mainly
// tests — that don't need either.
func NewGlobalEnv(namespace *ns.Namespace) *Env {
	env := NewEnv(nil)
	env.ns.Store(namespace)
	for name, fn := range builtins {
		env.Define(name, &Builtin{Name: name, Fn: fn, Stream: streamFns[name]})
	}
	env.Define("range", &Builtin{Name: "range", Fn: biRange, Source: rangeSource})
	// checkout needs the namespace itself (to materialize/write back a
	// real subtree), which a plain BuiltinFn has no access to — captured
	// here rather than widening every other builtin's signature for
	// this one case. See checkout.go's biCheckout doc comment.
	env.Define("checkout", &Builtin{Name: "checkout", Fn: func(args []value.Value) (value.Value, error) {
		return biCheckout(env.Namespace(), args)
	}})
	// cd needs the calling Env itself (to call SetCwd) — same
	// closure-capture shape as checkout above. See cd.go's biCd doc
	// comment for why this is a per-Env value, not a real os.Chdir().
	env.Define("cd", &Builtin{Name: "cd", Fn: func(args []value.Value) (value.Value, error) {
		return biCd(env, args)
	}})
	// pwd needs the calling Env itself (to read Cwd()) — same
	// closure-capture shape as cd above. See cd.go's biPwd doc comment.
	env.Define("pwd", &Builtin{Name: "pwd", Fn: func(args []value.Value) (value.Value, error) {
		return biPwd(env, args)
	}})
	// getenv/setenv/unsetenv need the calling Env's namespace — same
	// closure-capture shape as cd/checkout above. See envvars.go.
	env.Define("getenv", &Builtin{Name: "getenv", Fn: func(args []value.Value) (value.Value, error) {
		return biGetenv(env, args)
	}})
	env.Define("setenv", &Builtin{Name: "setenv", Fn: func(args []value.Value) (value.Value, error) {
		return biSetenv(env, args)
	}})
	env.Define("unsetenv", &Builtin{Name: "unsetenv", Fn: func(args []value.Value) (value.Value, error) {
		return biUnsetenv(env, args)
	}})
	// glob needs the calling Env's namespace — same closure-capture
	// shape as cd/checkout above. See glob.go's biGlob doc comment.
	env.Define("glob", &Builtin{Name: "glob", Fn: func(args []value.Value) (value.Value, error) {
		return biGlob(env, args)
	}})
	// attach needs the calling Env (for PassthroughBlocked's "not inside
	// the TUI yet" guard) — same closure-capture shape as cd/checkout
	// above. See attach.go's biAttach doc comment.
	env.Define("hosts_run", &Builtin{Name: "hosts_run", Fn: func(args []value.Value) (value.Value, error) {
		return biHostsRun(env, args)
	}})
	env.Define("dial", &Builtin{Name: "dial", Fn: func(args []value.Value) (value.Value, error) {
		return biDial(env, args)
	}})
	env.Define("attach", &Builtin{Name: "attach", Fn: func(args []value.Value) (value.Value, error) {
		return biAttach(env, args)
	}})
	// exit_code needs the calling Env's LastExitCode -- bash's $?
	// equivalent; see Env.SetLastExitCode's doc comment.
	env.Define("exit_code", &Builtin{Name: "exit_code", Fn: func(args []value.Value) (value.Value, error) {
		if len(args) != 0 {
			return nil, fmt.Errorf("exit_code: expected no arguments, got %d", len(args))
		}
		code := env.LastExitCode()
		if code == nil {
			return value.Null{}, nil
		}
		return value.Int(*code), nil
	}})
	// stat/ls need the calling Env's namespace — same closure-capture
	// shape as glob/checkout above. See stat.go's biStat/biLs doc
	// comments.
	env.Define("stat", &Builtin{Name: "stat", Fn: func(args []value.Value) (value.Value, error) {
		return biStat(env, args)
	}})
	env.Define("ls", &Builtin{Name: "ls", Fn: func(args []value.Value) (value.Value, error) {
		return biLs(env, args)
	}})
	// vars/unset need the calling Env itself (to walk/mutate its scope
	// chain) — same closure-capture shape as cd/checkout above. See
	// vars.go's biVars/biUnset doc comments.
	env.Define("vars", &Builtin{Name: "vars", Fn: func(args []value.Value) (value.Value, error) {
		return biVars(env, args)
	}})
	env.Define("unset", &Builtin{Name: "unset", Fn: func(args []value.Value) (value.Value, error) {
		return biUnset(env, args)
	}})
	// find needs the calling Env's namespace — same closure-capture shape
	// as glob/checkout above. See find.go's biFind doc comment.
	env.Define("find", &Builtin{Name: "find", Fn: func(args []value.Value) (value.Value, error) {
		return biFind(env, args)
	}, Source: func(p *pipeline, args []value.Value) (value.Value, error) {
		return findSource(env, p, args)
	}})
	// cat/cp need the calling Env's namespace — same closure-capture
	// shape as glob/checkout above. See cat.go's biCat, cp.go's biCp doc
	// comments.
	// echo writes to the calling Env's output sink — same closure-capture
	// shape as cat below. See echo.go's biEcho doc comment.
	env.Define("echo", &Builtin{Name: "echo", Fn: func(args []value.Value) (value.Value, error) {
		return biEcho(env, args)
	}})
	env.Define("cat", &Builtin{Name: "cat", Fn: func(args []value.Value) (value.Value, error) {
		return biCat(env, args)
	}, Source: func(p *pipeline, args []value.Value) (value.Value, error) {
		return catSource(env, p, args)
	}})
	env.Define("write", &Builtin{Name: "write", Fn: func(args []value.Value) (value.Value, error) {
		return biWrite(env, args)
	}})
	env.Define("append", &Builtin{Name: "append", Fn: func(args []value.Value) (value.Value, error) {
		return biAppend(env, args)
	}})
	env.Define("cp", &Builtin{Name: "cp", Fn: func(args []value.Value) (value.Value, error) {
		return biCp(env, args)
	}})
	// rm/mv need the calling Env's namespace — same closure-capture shape
	// as cp above. See rm.go's biRm, mv.go's biMv doc comments.
	env.Define("rm", &Builtin{Name: "rm", Fn: func(args []value.Value) (value.Value, error) {
		return biRm(env, args)
	}})
	env.Define("mv", &Builtin{Name: "mv", Fn: func(args []value.Value) (value.Value, error) {
		return biMv(env, args)
	}})
	// mkdir/rmdir need the calling Env's namespace — same closure-capture
	// shape as rm/mv above. See mkdir.go's biMkdir, rmdir.go's biRmdir doc
	// comments.
	env.Define("mkdir", &Builtin{Name: "mkdir", Fn: func(args []value.Value) (value.Value, error) {
		return biMkdir(env, args)
	}})
	env.Define("rmdir", &Builtin{Name: "rmdir", Fn: func(args []value.Value) (value.Value, error) {
		return biRmdir(env, args)
	}})
	// source_config/reset_config need the calling Env itself (to re-run
	// the startup-config hook, and for reset_config, to walk/mutate its
	// scope chain and namespace) — same closure-capture shape as
	// vars/unset above. See source.go's biSourceConfig, biResetConfig doc
	// comments.
	env.Define("source_config", &Builtin{Name: "source_config", Fn: func(args []value.Value) (value.Value, error) {
		return biSourceConfig(env, args)
	}})
	env.Define("reset_config", &Builtin{Name: "reset_config", Fn: func(args []value.Value) (value.Value, error) {
		return biResetConfig(env, args)
	}})
	// history/history_delete/history_clear need the calling Env itself
	// (to reach whatever registered an Env.HistoryAccess hook) — same
	// closure-capture shape as source_config/reset_config above. See
	// history.go's biHistory, biHistoryDelete, biHistoryClear doc
	// comments.
	env.Define("history", &Builtin{Name: "history", Fn: func(args []value.Value) (value.Value, error) {
		return biHistory(env, args)
	}})
	env.Define("history_delete", &Builtin{Name: "history_delete", Fn: func(args []value.Value) (value.Value, error) {
		return biHistoryDelete(env, args)
	}})
	env.Define("history_clear", &Builtin{Name: "history_clear", Fn: func(args []value.Value) (value.Value, error) {
		return biHistoryClear(env, args)
	}})
	// exit/quit stop the current script, or the session at the prompt —
	// see exit.go's ExitSignal.
	for _, name := range []string{"exit", "quit"} {
		env.Define(name, &Builtin{Name: name, Fn: func(args []value.Value) (value.Value, error) {
			return biExit(name, args)
		}})
	}
	// wrap reaches the REPL's Env.WrapAccess hook the same way — see
	// wrap.go's biWrap.
	env.Define("wrap", &Builtin{Name: "wrap", Fn: func(args []value.Value) (value.Value, error) {
		return biWrap(env, args)
	}})
	// ps needs the calling Env's namespace — same closure-capture shape
	// as glob/checkout above. See ps.go's biPs doc comment.
	env.Define("ps", &Builtin{Name: "ps", Fn: func(args []value.Value) (value.Value, error) {
		return biPs(env, args)
	}})
	// source runs a namespace file against this (global) Env — see
	// sourcefile.go's biSource.
	env.Define("source", &Builtin{Name: "source", Fn: func(args []value.Value) (value.Value, error) {
		return biSource(env, args)
	}})
	// bind_log reads /ns/log.json through the namespace — see bindlog.go.
	env.Define("bind_log", &Builtin{Name: "bind_log", Fn: func(args []value.Value) (value.Value, error) {
		return biBindLog(env, args)
	}})
	// which_bind needs the calling Env's namespace — see whichbind.go.
	env.Define("which_bind", &Builtin{Name: "which_bind", Fn: func(args []value.Value) (value.Value, error) {
		return biWhichBind(env, args)
	}})
	// host_path needs the calling Env's namespace — see hostpath.go.
	env.Define("host_path", &Builtin{Name: "host_path", Fn: func(args []value.Value) (value.Value, error) {
		return biHostPath(env, args)
	}})
	// binds needs the calling Env's namespace, same as ps — see binds.go.
	env.Define("binds", &Builtin{Name: "binds", Fn: func(args []value.Value) (value.Value, error) {
		return biBinds(env, args)
	}})
	return env
}

// Eval runs a full program and returns the value of its last statement.
func Eval(prog *ast.Program, env *Env) (value.Value, error) {
	return EvalTo(prog, env, nil)
}

// EvalTo is Eval for a caller that shows the result. When the last
// statement is a pipe or a command, what it produces goes to out as it
// is produced, nothing of it is kept, and the returned value is Null.
// Any other result is returned, as from Eval.
func EvalTo(prog *ast.Program, env *Env, out Output) (value.Value, error) {
	defer syncJobLimits(env)
	return evalBlockTo(prog.Stmts, env, out)
}

// syncJobLimits hands job_output_limit and finished_jobs_limit to the
// local job manager (job.Manager.SetLimits). It runs after every
// top-level evaluation — config.ky, startup files, each prompt line, a
// script — on the evaluating goroutine, which is the only place kyu
// variables are safe to read: the manager uses the values from server
// goroutines (a job starting or finishing, maybe at a peer's request),
// so it keeps its own copy instead of reading the variables itself. A
// change typed at the prompt takes effect as soon as that line is done.
//
// Unset means the default; a value that isn't a non-negative Int is
// ignored (the default again), the same leniency fullscreen_programs
// gets, so a typo in config.ky can't break job control.
func syncJobLimits(env *Env) {
	mgr := env.LocalJobManager()
	if mgr == nil {
		return
	}
	mgr.SetLimits(
		intSetting(env, "job_output_limit", job.DefaultOutputLimit),
		intSetting(env, "finished_jobs_limit", job.DefaultFinishedLimit),
	)
}

// DefaultTranscriptLimit is transcript_limit's default: as many lines as
// a full-screen program's own scrollback keeps.
const DefaultTranscriptLimit = 10000

// TranscriptLimit reads transcript_limit: how many lines the TUI's
// transcript keeps, 0 for no limit. Like the job limits, unset or
// unusable means the default.
func TranscriptLimit(env *Env) int {
	return intSetting(env, "transcript_limit", DefaultTranscriptLimit)
}

func intSetting(env *Env, name string, def int) int {
	v, ok := env.Get(name)
	if !ok {
		return def
	}
	n, ok := v.(value.Int)
	if !ok || n < 0 {
		return def
	}
	return int(n)
}

func evalBlock(stmts []ast.Stmt, env *Env) (value.Value, error) {
	return evalBlockTo(stmts, env, nil)
}

// evalBlockTo runs stmts. The last one's value is the block's, and goes
// to out if there is one; see evalTo. Nothing uses the value of those
// before it, so a pipe there runs without being kept.
func evalBlockTo(stmts []ast.Stmt, env *Env, out Output) (value.Value, error) {
	var result value.Value = value.Null{}
	for i, s := range stmts {
		to := out
		if i < len(stmts)-1 {
			to = discard{}
		}
		var v value.Value
		var err error
		if st, ok := s.(*ast.ExprStmt); ok {
			v, err = evalTo(st.X, env, to)
		} else {
			v, err = evalStmt(s, env)
		}
		if err != nil {
			return nil, err
		}
		result = v
	}
	return result, nil
}

func evalStmt(s ast.Stmt, env *Env) (value.Value, error) {
	switch st := s.(type) {
	case *ast.ExprStmt:
		return evalExpr(st.X, env)
	case *ast.DefineStmt:
		v, err := evalExpr(st.Val, env)
		if err != nil {
			return nil, err
		}
		env.Define(st.Name, v)
		return value.Null{}, nil
	case *ast.AssignStmt:
		return evalAssign(st, env)
	case *ast.BindStmt:
		return evalBindStmt(st, env)
	case *ast.UnbindStmt:
		return evalUnbindStmt(st, env)
	default:
		return nil, fmt.Errorf("eval: unknown statement type %T", s)
	}
}

func evalAssign(st *ast.AssignStmt, env *Env) (value.Value, error) {
	v, err := evalExpr(st.Val, env)
	if err != nil {
		return nil, err
	}
	switch tgt := st.Target.(type) {
	case *ast.Ident:
		if !env.Set(tgt.Name, v) {
			return nil, fmt.Errorf("undefined variable %q (use ':=' to define it)", tgt.Name)
		}
	case *ast.FieldAccess:
		recvVal, err := evalExpr(tgt.Recv, env)
		if err != nil {
			return nil, err
		}
		rec, ok := recvVal.(*value.Record)
		if !ok {
			return nil, fmt.Errorf("cannot assign field %q on a %s", tgt.Field, recvVal.Kind())
		}
		if err := rec.SetField(tgt.Field, v); err != nil {
			return nil, fmt.Errorf("cannot assign field %q: %w", tgt.Field, err)
		}
	default:
		return nil, fmt.Errorf("eval: invalid assignment target %T", st.Target)
	}
	return value.Null{}, nil
}

// evalTo evaluates e for someone who wants its result shown (or
// dropped) rather than kept. A pipe's or a command's output goes to out
// piece by piece, and the result is then Null. So does that of whatever
// runs a block and gives its last value: a pipe inside `@host { ... }`
// is shown live too. Any other value is returned, for the caller to
// deal with. A nil out is evalExpr.
func evalTo(e ast.Expr, env *Env, out Output) (value.Value, error) {
	if out == nil {
		return evalExpr(e, env)
	}
	switch x := e.(type) {
	case *ast.PipeExpr, *ast.ExternalCall:
		p := newPipeline(env)
		defer p.close()
		v, err := evalStage(p, x, env)
		if err != nil {
			return nil, err
		}
		_, isPipe := x.(*ast.PipeExpr)
		_, isStream := v.(*stream)
		_, isList := v.(*value.List)
		if isStream || (isPipe && isList) {
			return value.Null{}, p.run(v, out)
		}
		return v, nil
	case *ast.ErrCheck:
		v, err := evalTo(x.X, env, out)
		if err != nil {
			return nil, err
		}
		return escalate(v)
	case *ast.IfExpr:
		return evalIf(x, env, out)
	case *ast.AtHost:
		return evalAtHost(x, env, out)
	case *ast.InNS:
		return evalInNS(x, env, out)
	case *ast.Call:
		fn, args, err := evalCallee(x, env)
		if err != nil {
			return nil, err
		}
		if c, ok := fn.(*ClosureVal); ok {
			return callClosureTo(c, args, out)
		}
		return call(fn, args)
	}
	return evalExpr(e, env)
}

func evalExpr(e ast.Expr, env *Env) (value.Value, error) {
	switch x := e.(type) {
	case *ast.IntLit:
		return value.Int(x.Val), nil
	case *ast.FloatLit:
		return value.Float(x.Val), nil
	case *ast.StringLit:
		return value.String(x.Val), nil
	case *ast.BoolLit:
		return value.Bool(x.Val), nil
	case *ast.NullLit:
		return value.Null{}, nil
	case *ast.DurationLit:
		return value.Duration(x.Nanos), nil
	case *ast.PathLit:
		return value.Path(x.Val), nil
	case *ast.Ident:
		v, ok := env.Get(x.Name)
		if !ok {
			return nil, fmt.Errorf("undefined variable %q", x.Name)
		}
		return v, nil
	case *ast.RecordLit:
		return evalRecordLit(x, env)
	case *ast.TableLit:
		return evalListLike(x.Rows, env)
	case *ast.ListLit:
		return evalListLike(x.Elements, env)
	case *ast.Closure:
		return &ClosureVal{Node: x, Env: env}, nil
	case *ast.FieldAccess:
		return evalFieldAccess(x, env)
	case *ast.Call:
		return evalCall(x, env)
	case *ast.ExternalCall, *ast.PipeExpr:
		p := newPipeline(env)
		defer p.close()
		v, err := evalStage(p, x, env)
		if err != nil {
			return nil, err
		}
		return p.collect(v)
	case *ast.BinaryExpr:
		return evalBinary(x, env)
	case *ast.UnaryExpr:
		return evalUnary(x, env)
	case *ast.ErrCheck:
		return evalErrCheck(x, env)
	case *ast.IfExpr:
		return evalIf(x, env, nil)
	case *ast.WhileExpr:
		return evalWhile(x, env)
	case *ast.BreakExpr:
		return nil, breakSignal{}
	case *ast.ContinueExpr:
		return nil, continueSignal{}
	case *ast.AtHost:
		return evalAtHost(x, env, nil)
	case *ast.InNS:
		return evalInNS(x, env, nil)
	case *ast.Background:
		return evalBackground(x, env)
	default:
		return nil, fmt.Errorf("eval: unknown expression type %T", e)
	}
}

func evalRecordLit(x *ast.RecordLit, env *Env) (value.Value, error) {
	rec := value.NewRecord()
	for _, f := range x.Fields {
		v, err := evalExpr(f.Value, env)
		if err != nil {
			return nil, err
		}
		rec.Set(f.Name, v)
	}
	return rec, nil
}

func evalListLike(elems []ast.Expr, env *Env) (value.Value, error) {
	vals := make([]value.Value, len(elems))
	for i, e := range elems {
		v, err := evalExpr(e, env)
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	return value.NewList(vals), nil
}

func evalFieldAccess(x *ast.FieldAccess, env *Env) (value.Value, error) {
	recvVal, err := evalExpr(x.Recv, env)
	if err != nil {
		return nil, err
	}
	rec, ok := recvVal.(*value.Record)
	if !ok {
		return nil, fmt.Errorf("cannot access field %q on a %s", x.Field, recvVal.Kind())
	}
	v, ok := rec.Get(x.Field)
	if !ok {
		return nil, fmt.Errorf("record has no field %q", x.Field)
	}
	return v, nil
}

func evalArgs(args []ast.Expr, env *Env) ([]value.Value, error) {
	vals := make([]value.Value, len(args))
	for i, a := range args {
		v, err := evalExpr(a, env)
		if err != nil {
			return nil, err
		}
		vals[i] = v
	}
	return vals, nil
}

func evalCall(x *ast.Call, env *Env) (value.Value, error) {
	fn, args, err := evalCallee(x, env)
	if err != nil {
		return nil, err
	}
	return call(fn, args)
}

func evalCallee(x *ast.Call, env *Env) (fn value.Value, args []value.Value, err error) {
	if fn, err = evalExpr(x.Fn, env); err != nil {
		return nil, nil, err
	}
	args, err = evalArgs(x.Args, env)
	return fn, args, err
}

// evalStage evaluates e as part of the pipe p. The result may be a
// *stream, which only p's own stages and whoever runs p may see.
func evalStage(p *pipeline, e ast.Expr, env *Env) (value.Value, error) {
	switch x := e.(type) {
	case *ast.ExternalCall:
		return runExternal(p, x, nil, env)
	case *ast.AtHost:
		return atHostStage(p, x, env)
	case *ast.PipeExpr:
		in, err := evalStage(p, x.Left, env)
		if err != nil {
			return nil, err
		}
		return evalPipeInto(p, in, x.Right, env)
	case *ast.ErrCheck:
		v, err := evalStage(p, x.X, env)
		if err != nil {
			return nil, err
		}
		return escalate(v)
	case *ast.Call:
		fn, args, err := evalCallee(x, env)
		if err != nil {
			return nil, err
		}
		if b, ok := fn.(*Builtin); ok && b.Source != nil {
			return b.Source(p, args)
		}
		return call(fn, args)
	}
	return evalExpr(e, env)
}

// evalPipeInto gives in to the stage right. An ExternalCall reads it as
// its stdin. Anything else is a function, which gets it as its last
// argument: `t | where(p)` runs where(p, t). A list function takes it
// item by item; any other function, one written in kyu included, gets it
// collected, so it can use its parameter as often as it likes.
//
// An error value, such as a command that couldn't be started, is the
// result of the whole pipe, rather than data for the stages after it.
// Only echo, which shows things, and kyu functions, which can check, are
// given one.
func evalPipeInto(p *pipeline, in value.Value, right ast.Expr, env *Env) (value.Value, error) {
	_, failed := in.(value.ErrorVal)
	if x, ok := right.(*ast.ExternalCall); ok {
		if failed {
			return in, nil
		}
		return runExternal(p, x, in, env)
	}
	var fn value.Value
	var args []value.Value
	var err error
	if x, ok := right.(*ast.Call); ok {
		fn, args, err = evalCallee(x, env)
	} else {
		fn, err = evalExpr(right, env)
	}
	if err != nil {
		return nil, err
	}
	if b, ok := fn.(*Builtin); ok {
		if failed && b.Name != "echo" {
			return in, nil
		}
		if b.Stream != nil {
			items, err := p.items(in, b.Name)
			if err != nil {
				return nil, err
			}
			return b.Stream(p, items, args)
		}
	}
	if in, err = p.collect(in); err != nil {
		return nil, err
	}
	return call(fn, append(args, in))
}

func evalIf(x *ast.IfExpr, env *Env, out Output) (value.Value, error) {
	cond, err := evalExpr(x.Cond, env)
	if err != nil {
		return nil, err
	}
	if value.Truthy(cond) {
		return evalBlockTo(x.Then, NewEnv(env), out)
	}
	if x.Else != nil {
		return evalBlockTo(x.Else, NewEnv(env), out)
	}
	return value.Null{}, nil
}

// breakSignal/continueSignal are sentinel errors evalWhile uses to unwind
// out of a loop body when it hits `break`/`continue` — the same
// "ordinary Go error propagates up through evalBlock/evalStmt until
// something catches it" mechanism evalErrCheck already relies on for
// abort-on-first-error, just caught here specifically instead of
// surfacing to the caller. A break/continue outside any loop propagates
// all the way up as an ordinary eval error, which is the right behavior
// — there's nothing valid to unwind to.
type breakSignal struct{}

func (breakSignal) Error() string { return "break outside a loop" }

type continueSignal struct{}

func (continueSignal) Error() string { return "continue outside a loop" }

// evalWhile runs ast.WhileExpr: re-evaluates Cond before each iteration,
// running Body in a fresh child scope (matching evalIf's Then/Else) as
// long as it's truthy. A nested while's break/continue is caught by its
// own innermost evalWhile — it never bubbles out to an enclosing loop.
//
// Checks env.CancelContext() at the top of every iteration — nil for
// ordinary (non-backgrounded) evaluation, where this is a no-op; set by
// evalBackgroundInproc on an in-process background job's own private
// Env, this is what actually makes a backgrounded `while true {}`
// killable (see CancelContext's own doc comment for why: Go can't
// force-kill a goroutine the way a real process can be signaled, so the
// loop has to check for itself).
func evalWhile(x *ast.WhileExpr, env *Env) (value.Value, error) {
	for {
		if ctx := env.CancelContext(); ctx != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
		}
		cond, err := evalExpr(x.Cond, env)
		if err != nil {
			return nil, err
		}
		if !value.Truthy(cond) {
			return value.Null{}, nil
		}
		_, err = evalBlockTo(x.Body, NewEnv(env), discard{})
		if err != nil {
			if _, ok := err.(breakSignal); ok {
				return value.Null{}, nil
			}
			if _, ok := err.(continueSignal); ok {
				continue
			}
			return nil, err
		}
	}
}

// evalErrCheck implements postfix `?`: an ErrorVal result becomes a hard
// Go error (aborting the pipeline); anything else passes through unchanged.
func evalErrCheck(x *ast.ErrCheck, env *Env) (value.Value, error) {
	v, err := evalExpr(x.X, env)
	if err != nil {
		return nil, err
	}
	return escalate(v)
}

func escalate(v value.Value) (value.Value, error) {
	if ev, ok := v.(value.ErrorVal); ok {
		return nil, fmt.Errorf("%s", ev.Msg)
	}
	return v, nil
}

func evalUnary(x *ast.UnaryExpr, env *Env) (value.Value, error) {
	v, err := evalExpr(x.X, env)
	if err != nil {
		return nil, err
	}
	switch x.Op {
	case token.NOT:
		return value.Bool(!value.Truthy(v)), nil
	case token.MINUS:
		switch n := v.(type) {
		case value.Int:
			return -n, nil
		case value.Float:
			return -n, nil
		default:
			return nil, fmt.Errorf("cannot negate a %s", v.Kind())
		}
	default:
		return nil, fmt.Errorf("eval: unknown unary operator %s", x.Op)
	}
}

func evalBinary(x *ast.BinaryExpr, env *Env) (value.Value, error) {
	// && and || short-circuit, so the right side is evaluated lazily.
	if x.Op == token.AND || x.Op == token.OR {
		return evalLogical(x, env)
	}
	if x.Op == token.COALESCE {
		return evalCoalesce(x, env)
	}
	l, err := evalExpr(x.Left, env)
	if err != nil {
		return nil, err
	}
	r, err := evalExpr(x.Right, env)
	if err != nil {
		return nil, err
	}
	switch x.Op {
	case token.EQ:
		return value.Bool(value.Equal(l, r)), nil
	case token.NEQ:
		return value.Bool(!value.Equal(l, r)), nil
	case token.LT, token.GT, token.LE, token.GE:
		return evalComparison(x.Op, l, r)
	case token.PLUS, token.MINUS, token.STAR, token.SLASH, token.MOD:
		return evalArith(x.Op, l, r)
	default:
		return nil, fmt.Errorf("eval: unknown binary operator %s", x.Op)
	}
}

// evalCoalesce implements `a ?? b`: a's value, unless that is null or
// an error value, in which case b's — evaluated only then. A hard error
// evaluating a (an undefined name, a missing field) is not caught: it
// stops evaluation as it would anywhere else, so a typo can't hide
// behind a default.
func evalCoalesce(x *ast.BinaryExpr, env *Env) (value.Value, error) {
	l, err := evalExpr(x.Left, env)
	if err != nil {
		return nil, err
	}
	switch l.(type) {
	case value.Null, value.ErrorVal:
		return evalExpr(x.Right, env)
	}
	return l, nil
}

// evalLogical implements `&&`/`||`, short-circuiting on the same
// "truth" evalTruth computes for each operand — ordinary value.Truthy
// for a plain expression, but a bare %cmd operand's truth is its own
// exit code instead (see evalTruth's doc comment): `%grep "x" f &&
// %echo "found"` only echoes if grep actually exited 0, not merely
// because it produced some (possibly empty, always-truthy-as-Bytes)
// stdout. Always returns a plain Bool, in both modes — restructure
// with `if` if you want the actual value of whichever side ran.
func evalLogical(x *ast.BinaryExpr, env *Env) (value.Value, error) {
	lOK, err := evalTruth(x.Left, env)
	if err != nil {
		return nil, err
	}
	if x.Op == token.AND && !lOK {
		return value.Bool(false), nil
	}
	if x.Op == token.OR && lOK {
		return value.Bool(true), nil
	}
	rOK, err := evalTruth(x.Right, env)
	if err != nil {
		return nil, err
	}
	return value.Bool(rOK), nil
}

// evalTruth evaluates e and reports its "truth" for `&&`/`||`. A bare
// %cmd call (*ast.ExternalCall) — checked at the AST level, not by
// inspecting the runtime value, so a %cmd result already captured in a
// variable (`x := %cmd1; x && ...`) is unaffected and uses ordinary
// value.Truthy like anything else — is true only if it actually exited
// 0: a failure to even start the process is an ErrorVal (checked
// directly, since a start failure never updates LastExitCode at all),
// and a process that started but exited non-zero is checked via
// env.LastExitCode(), which the same evalExpr call just below updated
// synchronously (runExternalDirect/startCommand/runExternalFullscreen
// all set it before returning). This composes correctly across a
// longer chain (`%cmd1 && %cmd2 && %cmd3`, parsed left-associatively as
// `(%cmd1 && %cmd2) && %cmd3`) without any special-casing beyond
// "check whichever operand a given evalLogical call is looking at".
func evalTruth(e ast.Expr, env *Env) (bool, error) {
	_, isCmd := e.(*ast.ExternalCall)
	var out Output
	if isCmd {
		out = discard{} // only how it ended matters
	}
	v, err := evalTo(e, env, out)
	if err != nil {
		return false, err
	}
	if isCmd {
		if _, isErr := v.(value.ErrorVal); isErr {
			return false, nil
		}
		code := env.LastExitCode()
		return code != nil && *code == 0, nil
	}
	return value.Truthy(v), nil
}

func evalComparison(op token.Kind, l, r value.Value) (value.Value, error) {
	c, err := value.Compare(l, r)
	if err != nil {
		return nil, err
	}
	switch op {
	case token.LT:
		return value.Bool(c < 0), nil
	case token.GT:
		return value.Bool(c > 0), nil
	case token.LE:
		return value.Bool(c <= 0), nil
	case token.GE:
		return value.Bool(c >= 0), nil
	default:
		return nil, fmt.Errorf("eval: unknown comparison operator %s", op)
	}
}

// nsUnion special-cases '+' between two paths (or a union and a path) as
// namespace-union construction (`ns := /a + /b`) rather than arithmetic —
// checked before the numeric path in evalArith since Path/NSUnion aren't
// numbers at all.
func nsUnion(l, r value.Value) (value.Value, bool) {
	var paths []value.Path
	switch lv := l.(type) {
	case value.Path:
		paths = append(paths, lv)
	case value.NSUnion:
		paths = append(paths, lv.Paths...)
	default:
		return nil, false
	}
	switch rv := r.(type) {
	case value.Path:
		paths = append(paths, rv)
	case value.NSUnion:
		paths = append(paths, rv.Paths...)
	default:
		return nil, false
	}
	return value.NSUnion{Paths: paths}, true
}

func evalArith(op token.Kind, l, r value.Value) (value.Value, error) {
	if op == token.PLUS {
		if u, ok := nsUnion(l, r); ok {
			return u, nil
		}
		// Path + String appends a segment (`/n + name`), same as
		// join_path(/n, name). Path + Path is namespace union (nsUnion
		// above), so a String on the right is what says "a name", not
		// another namespace. The Path goes on the left: kyu never
		// implicitly turns a String into a Path.
		if lp, ok := l.(value.Path); ok {
			if rs, ok := r.(value.String); ok {
				return joinPath(lp, string(rs)), nil
			}
		}
		if _, ok := l.(value.String); ok {
			if _, ok := r.(value.Path); ok {
				return nil, fmt.Errorf(`cannot apply + to string and path (put the path on the left: /base + "name", or convert with path(str))`)
			}
		}
		if ls, ok := l.(value.String); ok {
			if rs, ok := r.(value.String); ok {
				return ls + rs, nil
			}
		}
		// List + List concatenates -- the documented way to extend a
		// config-driven list variable (fullscreen_programs,
		// native_programs: `x := x + ["mytool"]`, per config/config.go's
		// and cmd/9sh/main.go's own doc comments) without redeclaring it
		// whole. A pre-existing gap surfaced while building
		// native_programs: this was already claimed working for
		// fullscreen_programs before this session, but List+List had no
		// case here at all.
		if ll, ok := l.(*value.List); ok {
			if rl, ok := r.(*value.List); ok {
				elems := make([]value.Value, 0, len(ll.Elems)+len(rl.Elems))
				elems = append(elems, ll.Elems...)
				elems = append(elems, rl.Elems...)
				return value.NewList(elems), nil
			}
		}
	}
	li, liOK := l.(value.Int)
	ri, riOK := r.(value.Int)
	if liOK && riOK {
		switch op {
		case token.PLUS:
			return li + ri, nil
		case token.MINUS:
			return li - ri, nil
		case token.STAR:
			return li * ri, nil
		case token.SLASH:
			if ri == 0 {
				return nil, fmt.Errorf("division by zero")
			}
			return li / ri, nil
		case token.MOD:
			if ri == 0 {
				return nil, fmt.Errorf("division by zero")
			}
			return li % ri, nil
		}
	}
	lf, lok := toFloat(l)
	rf, rok := toFloat(r)
	if !lok || !rok {
		return nil, fmt.Errorf("cannot apply %s to %s and %s", op, l.Kind(), r.Kind())
	}
	switch op {
	case token.PLUS:
		return value.Float(lf + rf), nil
	case token.MINUS:
		return value.Float(lf - rf), nil
	case token.STAR:
		return value.Float(lf * rf), nil
	case token.SLASH:
		if rf == 0 {
			return nil, fmt.Errorf("division by zero")
		}
		return value.Float(lf / rf), nil
	default:
		return nil, fmt.Errorf("eval: operator %s not defined for float operands", op)
	}
}

func toFloat(v value.Value) (float64, bool) {
	switch n := v.(type) {
	case value.Int:
		return float64(n), true
	case value.Float:
		return float64(n), true
	default:
		return 0, false
	}
}
