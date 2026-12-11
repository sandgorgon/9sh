package eval

import (
	"context"
	"fmt"
	"iter"
	"path"
	"sort"

	"github.com/sandgorgon/9p/server"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/kyu/value"
)

// biFind implements `find(dir, pattern)`: like glob(pattern), but walks
// every subdirectory beneath dir recursively, matching pattern
// (path.Match syntax) against each entry's base name at every depth —
// the recursive walk glob deliberately doesn't do (see biGlob's own doc
// comment: no **, single directory only). Kept as a separate
// two-argument builtin rather than widening glob's single-pattern-string
// syntax with a ** convention, per this codebase's "prefer a builtin
// over new grammar" principle — an explicit directory argument plus an
// ordinary path.Match pattern needs no new mini-syntax at all.
//
// Namespace-native for the same reason glob/ls/stat are: most of what's
// worth searching recursively (/jobs, a remote /n/host mount) has no
// real OS path to hand filepath.WalkDir.
//
// Both directories and files are eligible to match pattern (same as
// Unix find's default), and a matching directory is still recursed
// into. No bind-cycle detection — matches glob's own scope, and a
// namespace union has no structural reason to cycle back on itself.
//
// Matches come directory by directory, each one's entries in name order.
func biFind(env *Env, args []value.Value) (value.Value, error) {
	walk, bad, err := findStart(env, args)
	if err != nil || bad != nil {
		return bad, err
	}
	var out []value.Value
	for v, err := range walk {
		if err != nil {
			return value.ErrorVal{Msg: fmt.Sprintf("find: %v", err)}, nil
		}
		out = append(out, v)
	}
	return value.NewList(out), nil
}

// findSource is find at the start of a pipe: matches go on as they're
// found, and take(1) ends the search.
func findSource(env *Env, p *pipeline, args []value.Value) (value.Value, error) {
	walk, bad, err := findStart(env, args)
	if err != nil || bad != nil {
		return bad, err
	}
	next, stop := iter.Pull2(walk)
	p.onClose = append(p.onClose, stop)
	return p.source(func() (value.Value, bool, error) {
		v, err, ok := next()
		if err != nil {
			return nil, false, fmt.Errorf("find: %w", err)
		}
		return v, ok, nil
	}), nil
}

// findStart checks find's arguments and returns its matches as a
// sequence, which ends at the first error. bad is the error value for a
// directory that isn't there.
func findStart(env *Env, args []value.Value) (walk iter.Seq2[value.Value, error], bad value.Value, err error) {
	if len(args) != 2 {
		return nil, nil, fmt.Errorf("find: expected 2 arguments (a directory path, a name pattern), got %d", len(args))
	}
	dirPath, ok := args[0].(value.Path)
	if !ok {
		return nil, nil, fmt.Errorf("find: first argument must be a path, got %s", args[0].Kind())
	}
	pattern, ok := args[1].(value.String)
	if !ok {
		return nil, nil, fmt.Errorf("find: second argument must be a string pattern, got %s", args[1].Kind())
	}
	namespace := env.Namespace()
	if namespace == nil {
		return nil, nil, fmt.Errorf("find: no namespace attached to this environment")
	}
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "9sh", "")
	if err != nil {
		return nil, nil, err
	}
	dir, err := walkAll(ctx, root, splitPath(string(dirPath)))
	if err != nil {
		return nil, value.ErrorVal{Msg: fmt.Sprintf("find: %v", err)}, nil
	}
	if _, err := path.Match(string(pattern), ""); err != nil {
		return nil, value.ErrorVal{Msg: fmt.Sprintf("find: %v", err)}, nil
	}
	return func(yield func(value.Value, error) bool) {
		findWalk(ctx, dir, string(dirPath), string(pattern), yield)
	}, nil, nil
}

// findWalk recursively walks dir (whose full namespace path is dirPath,
// no trailing slash except at the root "/"), yielding every descendant
// whose base name matches pattern. It returns false once it should stop:
// after an error, or when yield says so.
func findWalk(ctx context.Context, dir server.File, dirPath, pattern string, yield func(value.Value, error) bool) bool {
	entries, err := ns.ReadDirEntries(ctx, dir)
	if err != nil {
		yield(nil, err)
		return false
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	for _, ent := range entries {
		full := dirPath + "/" + ent.Name
		if dirPath == "/" {
			full = "/" + ent.Name
		}
		ok, err := path.Match(pattern, ent.Name)
		if err != nil {
			yield(nil, err)
			return false
		}
		if ok && !yield(value.Path(full), nil) {
			return false
		}
		if ent.Qid.IsDir() {
			child, err := dir.Walk(ctx, ent.Name)
			if err != nil {
				yield(nil, fmt.Errorf("%s: %w", full, err))
				return false
			}
			if !findWalk(ctx, child, full, pattern, yield) {
				return false
			}
		}
	}
	return true
}
