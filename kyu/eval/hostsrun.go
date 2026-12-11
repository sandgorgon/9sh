package eval

import (
	"context"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/sandgorgon/9p/ns"

	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/9sh/remote"
)

// maxHostsRunParallel bounds how many hosts hosts_run works on at once.
const maxHostsRunParallel = 32

// hostTarget is one entry of hosts_run's host list, resolved.
type hostTarget struct {
	label string   // the entry as given, for the result's host field
	mount []string // mount point segments, e.g. ["n", "web1"]
	err   error    // set when the entry couldn't be resolved or dialed
}

// biHostsRun implements hosts_run(hosts, block[, parallel]): runs block
// once per host as if inside @host { ... }, in parallel by default, and
// returns one row per host (host, ok, exit_code, output, error) in the
// order given.
//
// A host is a bound mount's name ("web1" is /n/web1), a mount Path
// (/mnt/ci), or an address to dial for this call only ("web1:2049", a
// socket path, "unix:..."). Every block runs in one private copy of the
// namespace (in_ns's), which is where dialed addresses are bound: when
// hosts_run returns, nothing it bound, or any block bound, is left.
// Connections it dialed are closed.
//
// In parallel each host's block runs on its own snapshot of the
// session's variables, like a backgrounded { ... } & job, so assigning a
// variable inside the block doesn't reach the session or other hosts;
// the result table is how values come back. One after another
// (parallel false), the block runs in the session's own scope. Either
// way a fullscreen program is refused inside it: several hosts can't
// share one screen.
//
// Arguments are told apart by kind, so the piped form works too:
// hosts | hosts_run({ %uptime }).
func biHostsRun(env *Env, args []value.Value) (value.Value, error) {
	var hosts value.Value
	var block *ClosureVal
	parallel := true
	sawParallel := false
	for _, a := range args {
		switch v := a.(type) {
		case *value.List:
			if hosts != nil {
				return nil, fmt.Errorf("hosts_run: more than one host list given")
			}
			hosts = v
		case *ClosureVal:
			if block != nil {
				return nil, fmt.Errorf("hosts_run: more than one block given")
			}
			block = v
		case value.Bool:
			if sawParallel {
				return nil, fmt.Errorf("hosts_run: more than one parallel flag given")
			}
			parallel, sawParallel = bool(v), true
		default:
			return nil, fmt.Errorf("hosts_run: unexpected %s argument; usage: hosts_run(hosts, { ... }[, parallel])", a.Kind())
		}
	}
	if hosts == nil || block == nil {
		return nil, fmt.Errorf("hosts_run: usage: hosts_run(hosts, { ... }[, parallel]) — a list of hosts and a block")
	}
	if len(block.Node.Params) > 1 {
		return nil, fmt.Errorf("hosts_run: the block takes at most one parameter (the host), got %d", len(block.Node.Params))
	}
	namespace := env.Namespace()
	if namespace == nil {
		return nil, fmt.Errorf("hosts_run: no namespace attached to this environment")
	}

	private := namespace.Clone()
	targets, conns := resolveHostTargets(env, private, hosts.(*value.List))
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()

	rows := make([]value.Value, len(targets))
	if parallel {
		var wg sync.WaitGroup
		sem := make(chan struct{}, maxHostsRunParallel)
		for i, t := range targets {
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				rows[i] = runOnHost(snapshotEnv(env, block.Env, private), block, t)
			}()
		}
		wg.Wait()
	} else {
		prev := env.SwapNamespace(private)
		defer env.SwapNamespace(prev)
		prevCode := env.LastExitCode()
		blocked := env.PassthroughBlocked()
		env.SetPassthroughBlocked("hosts_run: a fullscreen program can't run inside hosts_run — several hosts can't share one screen")
		defer env.SetPassthroughBlocked(blocked)
		for i, t := range targets {
			rows[i] = runOnHost(block.Env, block, t)
		}
		env.SetLastExitCode(prevCode)
	}
	return value.NewList(rows), nil
}

// resolveHostTargets turns hosts_run's host list into mount points in
// private, dialing addresses (one at a time, so a trust prompt never
// competes with another) and binding them there.
func resolveHostTargets(env *Env, private *ns.Namespace, hosts *value.List) ([]hostTarget, []*remote.Conn) {
	var targets []hostTarget
	var conns []*remote.Conn
	used := map[string]bool{}
	for _, h := range hosts.Elems {
		switch v := h.(type) {
		case value.Path:
			clean := path.Clean(string(v))
			t := hostTarget{label: string(v)}
			if clean == "/" {
				t.err = fmt.Errorf("the namespace root is not a host's mount (name one, e.g. /n/web1)")
			} else {
				t.mount = strings.Split(strings.Trim(clean, "/"), "/")
			}
			targets = append(targets, t)
		case value.String:
			s := string(v)
			if !isHostAddress(s) {
				t := hostTarget{label: s, mount: []string{"n", s}}
				if s == "" || strings.Contains(s, "/") {
					t.err = fmt.Errorf("%q isn't a host name (give a bound name like \"web1\", a Path like /n/web1, or an address like \"web1:2049\")", s)
				}
				targets = append(targets, t)
				continue
			}
			t := hostTarget{label: s}
			opts := remote.DialOptions{Prompt: os.Stdin}
			if env.PassthroughBlocked() != "" {
				opts.Prompt = nil // the TUI owns the keyboard; see biDial
			}
			conn, err := remote.DialWith(context.Background(), s, opts)
			if err != nil {
				t.err = fmt.Errorf("dial: %w", err)
				targets = append(targets, t)
				continue
			}
			conns = append(conns, conn)
			name := uniqueMountName(addressMountName(s), used)
			if err := private.BindFS(conn.FS(), "", "/n/"+name, ns.Replace); err != nil {
				t.err = fmt.Errorf("binding %s: %w", s, err)
			} else {
				t.mount = []string{"n", name}
			}
			targets = append(targets, t)
		default:
			targets = append(targets, hostTarget{label: h.String(), err: fmt.Errorf("a host is a name, a Path or an address, not a %s", h.Kind())})
		}
	}
	return targets, conns
}

// isHostAddress reports whether s is something to dial (host:port, a
// socket path, unix:...) rather than the name of a bound host.
func isHostAddress(s string) bool {
	return strings.Contains(s, ":") || strings.HasPrefix(s, "/")
}

// addressMountName is the /n/<name> a dialed address is bound at: the
// host part of host:port, or a socket file's base name.
func addressMountName(addr string) string {
	addr = strings.TrimPrefix(addr, "unix:")
	if strings.HasPrefix(addr, "/") {
		return strings.TrimSuffix(path.Base(addr), ".sock")
	}
	if i := strings.LastIndex(addr, ":"); i > 0 {
		addr = addr[:i]
	}
	return strings.Trim(addr, "[]")
}

func uniqueMountName(name string, used map[string]bool) string {
	if name == "" {
		name = "host"
	}
	n := name
	for i := 2; used[n]; i++ {
		n = fmt.Sprintf("%s-%d", name, i)
	}
	used[n] = true
	return n
}

// snapshotEnv builds a parallel host's own environment: a fresh root
// over private (so its exit code, cwd and cancellation are its own),
// holding a copy of every variable visible from the block's scope —
// evalBackgroundInproc's snapshot, for the same reason.
func snapshotEnv(caller, scope *Env, private *ns.Namespace) *Env {
	fresh := NewGlobalEnv(private)
	fresh.SetPassthroughBlocked("hosts_run: a fullscreen program can't run inside hosts_run — several hosts can't share one screen")
	if ctx := caller.CancelContext(); ctx != nil {
		fresh.SetCancelContext(ctx, nil) // Ctrl+C reaches every host
	}
	snap := NewEnv(fresh)
	for _, name := range scope.Names() {
		if _, isBuiltin := fresh.Get(name); isBuiltin {
			continue
		}
		if v, ok := scope.Get(name); ok {
			snap.Define(name, v)
		}
	}
	return snap
}

// runOnHost runs block once for t, in a child of base whose job root is
// the host's /jobs (exactly what @host does), and builds its result row.
func runOnHost(base *Env, block *ClosureVal, t hostTarget) value.Value {
	row := value.NewRecord()
	row.Set("host", value.String(t.label))
	fail := func(err error) value.Value {
		row.Set("ok", value.Bool(false))
		row.Set("exit_code", value.Null{})
		row.Set("output", value.String(""))
		row.Set("error", value.String(err.Error()))
		return row
	}
	if t.err != nil {
		return fail(t.err)
	}
	ctx := context.Background()
	root, err := base.Namespace().Attach(ctx, "9sh", "")
	if err != nil {
		return fail(err)
	}
	jobRoot := append(append([]string(nil), t.mount...), "jobs")
	if _, err := walkAll(ctx, root, jobRoot); err != nil {
		mountPath := "/" + strings.Join(t.mount, "/")
		return fail(fmt.Errorf("%w (is %s bound?)", err, mountPath))
	}

	hostEnv := NewEnv(base)
	hostEnv.jobRoot = jobRoot
	base.SetLastExitCode(nil)
	// The host goes to the block's one parameter, or to _ in a block
	// with none (see callClosure).
	callArgs := []value.Value{value.String(t.label)}
	// What the block echoes belongs to this host's row, not the screen,
	// where several hosts' lines would interleave. base's root is this
	// host's own in parallel, and the caller's (restored after) in turn.
	var echoed strings.Builder
	prevSink := base.OutputSink()
	base.SetOutputSink(func(p []byte) { echoed.Write(p) })
	result, err := callClosure(&ClosureVal{Node: block.Node, Env: hostEnv}, callArgs)
	base.SetOutputSink(prevSink)
	if err != nil {
		return fail(err)
	}
	if ev, ok := result.(value.ErrorVal); ok {
		return fail(fmt.Errorf("%s", ev.Msg))
	}

	var exitCode value.Value = value.Null{}
	ok := true
	if code := base.LastExitCode(); code != nil {
		exitCode = value.Int(*code)
		ok = *code == 0
	}
	output := echoed.String()
	switch v := result.(type) {
	case value.Null:
	case value.Bytes:
		output += string(v)
	case value.String:
		output += string(v)
	default:
		output += v.String()
	}
	row.Set("ok", value.Bool(ok))
	row.Set("exit_code", exitCode)
	row.Set("output", value.String(strings.TrimRight(output, "\n")))
	row.Set("error", value.String(""))
	return row
}
