package eval

import (
	"fmt"

	"github.com/sandgorgon/9sh/kyu/token"
	"github.com/sandgorgon/9sh/kyu/value"
)

// streamFn is a list function that takes its input item by item. args
// are the call's own arguments, without the input. The result is another
// stream (where), or a value once the input has been read (sum).
//
// A function that needs its whole input at once (sort_by) is an ordinary
// BuiltinFn instead, and gets it collected.
type streamFn func(p *pipeline, in *stream, args []value.Value) (value.Value, error)

var streamFns map[string]streamFn

// newStreamFns is called by builtins' init, which needs the result.
func newStreamFns() map[string]streamFn {
	return map[string]streamFn{
		"where":   stWhere,
		"each":    stEach,
		"select":  stSelect,
		"take":    stTake,
		"skip":    stSkip,
		"flatten": stFlatten,
		"uniq":    stUniq,
		"zip":     stZip,
		"lines":   stLines,
		"first":   stFirst,
		"last":    stLast,
		"count":   stCount,
		"sum":     stSum,
		"min":     stMin,
		"max":     stMax,
		"avg":     stAvg,
		"any":     stAny,
		"all":     stAll,
	}
}

// plainFn makes a streamFn callable outside a pipe, as where(pred, xs):
// the input is the last argument and the result is an ordinary value.
func plainFn(name string, fn streamFn) BuiltinFn {
	return func(args []value.Value) (value.Value, error) {
		if len(args) == 0 {
			return nil, fmt.Errorf("%s: missing input", name)
		}
		p := newPipeline(nil)
		in, err := p.items(args[len(args)-1], name)
		if err != nil {
			return nil, err
		}
		v, err := fn(p, in, args[:len(args)-1])
		if err != nil {
			return nil, err
		}
		return p.collect(v)
	}
}

func noArgs(name string, args []value.Value) error {
	if len(args) != 0 {
		return fmt.Errorf("%s: expected no arguments besides input, got %d", name, len(args))
	}
	return nil
}

func oneArg(name, what string, args []value.Value) (value.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("%s: expected 1 %s argument, got %d", name, what, len(args))
	}
	return args[0], nil
}

func countArg(name string, v value.Value) (int, error) {
	n, ok := v.(value.Int)
	if !ok {
		return 0, fmt.Errorf("%s: count argument must be an int, got %s", name, v.Kind())
	}
	if n < 0 {
		return 0, fmt.Errorf("%s: count must be >= 0, got %d", name, n)
	}
	return int(n), nil
}

// mapItems is the stream of fn's result for each item, without those
// where fn reports false.
func mapItems(in *stream, fn func(value.Value) (value.Value, bool, error)) *stream {
	return in.then(func() (value.Value, pollState, error) {
		for {
			v, st, err := in.poll()
			if err != nil || st != pollItem {
				return nil, st, err
			}
			out, keep, err := fn(v)
			if err != nil {
				return nil, pollEnd, err
			}
			if keep {
				return out, pollItem, nil
			}
		}
	})
}

func stWhere(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	pred, err := oneArg("where", "predicate", args)
	if err != nil {
		return nil, err
	}
	return mapItems(in, func(v value.Value) (value.Value, bool, error) {
		res, err := call(pred, []value.Value{v})
		if err != nil {
			return nil, false, err
		}
		return v, value.Truthy(res), nil
	}), nil
}

func stEach(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	fn, err := oneArg("each", "closure", args)
	if err != nil {
		return nil, err
	}
	return mapItems(in, func(v value.Value) (value.Value, bool, error) {
		out, err := call(fn, []value.Value{v})
		return out, true, err
	}), nil
}

func stSelect(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("select: expected at least 1 field name argument")
	}
	fields := make([]string, len(args))
	for i, a := range args {
		s, ok := a.(value.String)
		if !ok {
			return nil, fmt.Errorf("select: field name argument %d must be a string, got %s", i, a.Kind())
		}
		fields[i] = string(s)
	}
	row := -1
	return mapItems(in, func(v value.Value) (value.Value, bool, error) {
		row++
		rec, ok := v.(*value.Record)
		if !ok {
			return nil, false, fmt.Errorf("select: row %d is a %s, not a record", row, v.Kind())
		}
		projected := value.NewRecord()
		for _, f := range fields {
			v, ok := rec.Get(f)
			if !ok {
				return nil, false, fmt.Errorf("select: row %d has no field %q", row, f)
			}
			projected.Set(f, v)
		}
		return projected, true, nil
	}), nil
}

// stTake stops its input as soon as it has the last item it wants,
// rather than when it's asked for one more: the next might never come.
func stTake(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	arg, err := oneArg("take", "count", args)
	if err != nil {
		return nil, err
	}
	left, err := countArg("take", arg)
	if err != nil {
		return nil, err
	}
	if left == 0 {
		in.halt()
	}
	return in.then(func() (value.Value, pollState, error) {
		if left == 0 {
			return nil, pollEnd, nil
		}
		v, st, err := in.poll()
		if err != nil || st != pollItem {
			return nil, st, err
		}
		if left--; left == 0 {
			in.halt()
		}
		return v, pollItem, nil
	}), nil
}

func stSkip(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	arg, err := oneArg("skip", "count", args)
	if err != nil {
		return nil, err
	}
	n, err := countArg("skip", arg)
	if err != nil {
		return nil, err
	}
	return mapItems(in, func(v value.Value) (value.Value, bool, error) {
		if n > 0 {
			n--
			return nil, false, nil
		}
		return v, true, nil
	}), nil
}

// stFlatten splices one level of nested Lists into the items; anything
// else passes through unchanged. Not recursive: a List nested two levels
// deep still comes out one level deep.
func stFlatten(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("flatten", args); err != nil {
		return nil, err
	}
	var inner []value.Value
	return in.then(func() (value.Value, pollState, error) {
		for {
			if len(inner) > 0 {
				v := inner[0]
				inner = inner[1:]
				return v, pollItem, nil
			}
			v, st, err := in.poll()
			if err != nil || st != pollItem {
				return nil, st, err
			}
			list, ok := v.(*value.List)
			if !ok {
				return v, pollItem, nil
			}
			inner = list.Elems
		}
	}), nil
}

// stUniq drops duplicates (value.Equal), keeping the first of each.
// Strings, which is what a command's lines are, are looked up; anything
// else is compared with what came before.
func stUniq(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("uniq", args); err != nil {
		return nil, err
	}
	strs := map[value.String]bool{}
	var others []value.Value
	return mapItems(in, func(v value.Value) (value.Value, bool, error) {
		if s, ok := v.(value.String); ok {
			seen := strs[s]
			strs[s] = true
			return v, !seen, nil
		}
		for _, o := range others {
			if value.Equal(o, v) {
				return nil, false, nil
			}
		}
		others = append(others, v)
		return v, true, nil
	}), nil
}

// stZip pairs items with ys by position, stopping at the shorter of the
// two. Pairs are [x, y], matching how `xs | zip(ys)` reads.
func stZip(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("zip: expected 2 lists (the piped input and one argument), got %d arguments", len(args)+1)
	}
	ys, ok := args[0].(*value.List)
	if !ok {
		return nil, fmt.Errorf("zip: expected a list, got %s", args[0].Kind())
	}
	paired, err := stTake(p, in, []value.Value{value.Int(len(ys.Elems))})
	if err != nil {
		return nil, err
	}
	i := 0
	return mapItems(paired.(*stream), func(x value.Value) (value.Value, bool, error) {
		i++
		return value.NewList([]value.Value{x, ys.Elems[i-1]}), true, nil
	}), nil
}

// stLines is for saying out loud what every list function does with
// text: take it line by line. A list is already items.
func stLines(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	return in, noArgs("lines", args)
}

func stFirst(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("first", args); err != nil {
		return nil, err
	}
	var first value.Value = value.Null{}
	err := p.each(in, func(v value.Value) error {
		first = v
		return errEnough
	})
	return first, err
}

func stLast(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	switch len(args) {
	case 0:
		var last value.Value = value.Null{}
		err := p.each(in, func(v value.Value) error {
			last = v
			return nil
		})
		return last, err
	case 1:
		n, err := countArg("last", args[0])
		if err != nil {
			return nil, err
		}
		var kept []value.Value
		err = p.each(in, func(v value.Value) error {
			kept = append(kept, v)
			if len(kept) >= 2*n+1024 { // not at every item: it copies
				kept = append([]value.Value(nil), kept[len(kept)-n:]...)
			}
			return nil
		})
		return value.NewList(kept[max(len(kept)-n, 0):]), err
	}
	return nil, fmt.Errorf("last: expected 0 or 1 count argument, got %d", len(args))
}

func stCount(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("count", args); err != nil {
		return nil, err
	}
	n := 0
	err := p.each(in, func(value.Value) error { n++; return nil })
	return value.Int(n), err
}

// sumItems folds evalArith(PLUS, ...) over in, so it promotes Int->Float
// exactly the way kyu's own `+` operator does.
func sumItems(p *pipeline, in *stream, name string) (sum value.Value, n int, err error) {
	sum = value.Int(0)
	err = p.each(in, func(v value.Value) error {
		var err error
		if sum, err = evalArith(token.PLUS, sum, v); err != nil {
			return fmt.Errorf("%s: element %d: %w", name, n, err)
		}
		n++
		return nil
	})
	return sum, n, err
}

func stSum(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("sum", args); err != nil {
		return nil, err
	}
	sum, _, err := sumItems(p, in, "sum")
	return sum, err
}

// stAvg always returns a Float, even for an all-Int list ((1+2)/2 should
// be 1.5, not 1 via integer division). An empty list is an error: a
// silent 0 could be mistaken for a real average.
func stAvg(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	if err := noArgs("avg", args); err != nil {
		return nil, err
	}
	sum, n, err := sumItems(p, in, "avg")
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, fmt.Errorf("avg: empty list")
	}
	f, ok := toFloat(sum)
	if !ok {
		return nil, fmt.Errorf("avg: cannot convert sum to float")
	}
	return value.Float(f / float64(n)), nil
}

func stMin(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	return extreme(p, in, args, "min", func(c int) bool { return c < 0 })
}

func stMax(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	return extreme(p, in, args, "max", func(c int) bool { return c > 0 })
}

// extreme keeps the item better than all before it, null if there are
// none.
func extreme(p *pipeline, in *stream, args []value.Value, name string, better func(cmp int) bool) (value.Value, error) {
	if err := noArgs(name, args); err != nil {
		return nil, err
	}
	var best value.Value
	err := p.each(in, func(v value.Value) error {
		if best == nil {
			best = v
			return nil
		}
		c, err := value.Compare(v, best)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if better(c) {
			best = v
		}
		return nil
	})
	if best == nil {
		best = value.Null{}
	}
	return best, err
}

func stAny(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	return decide(p, in, args, "any", true)
}

// stAll is vacuously true for an empty list: no element fails the
// predicate.
func stAll(p *pipeline, in *stream, args []value.Value) (value.Value, error) {
	return decide(p, in, args, "all", false)
}

// decide stops at the first item whose predicate is found, which is then
// the answer.
func decide(p *pipeline, in *stream, args []value.Value, name string, found bool) (value.Value, error) {
	pred, err := oneArg(name, "predicate", args)
	if err != nil {
		return nil, err
	}
	answer := !found
	err = p.each(in, func(v value.Value) error {
		res, err := call(pred, []value.Value{v})
		if err != nil {
			return err
		}
		if value.Truthy(res) == found {
			answer = found
			return errEnough
		}
		return nil
	})
	return value.Bool(answer), err
}
