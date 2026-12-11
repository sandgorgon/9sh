package eval

import (
	"os"
	"strings"

	"github.com/sandgorgon/9sh/kyu/value"
)

// OutputSinkFunc receives what echo writes, as it is written. See
// SetOutputSink.
type OutputSinkFunc func(p []byte)

// SetOutputSink routes echo's output to fn instead of the real
// os.Stdout, for every Env sharing this one's root, until it is set
// again (nil restores os.Stdout).
//
// Every place a kyu program runs needs its echo output somewhere
// different: a script or -c writes to the real stdout (the default);
// the TUI appends it to its transcript, since a raw write to the
// terminal would desync its diffed renderer (the same reason as
// SetExternalOutputSink); a background job writes it to the job's own
// stdout; hosts_run collects each host's into that host's output
// column. Whoever runs the program sets the sink for the duration.
func (e *Env) SetOutputSink(fn OutputSinkFunc) {
	root := e.root()
	root.mu.Lock()
	root.outputSink = fn
	root.mu.Unlock()
}

// OutputSink returns the sink set by SetOutputSink, or nil if echo
// writes to the real os.Stdout.
func (e *Env) OutputSink() OutputSinkFunc {
	root := e.root()
	root.mu.RLock()
	defer root.mu.RUnlock()
	return root.outputSink
}

// writeOutput sends p to this Env's output sink, or to os.Stdout.
func (e *Env) writeOutput(p []byte) {
	if sink := e.OutputSink(); sink != nil {
		sink(p)
		return
	}
	os.Stdout.Write(p)
}

// biEcho writes its arguments as text, separated by single spaces and
// followed by a newline, to env's output (see SetOutputSink), and
// returns null, so nothing more is shown at the prompt. A String or a
// Bytes (a %cmd's output) is written as its raw text, without quotes;
// a Bytes's own final newline is dropped so it isn't doubled; anything
// else is written the way the prompt shows it. Piped, `x | echo`, the
// piped value is the last argument.
func biEcho(env *Env, args []value.Value) (value.Value, error) {
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = echoText(a)
	}
	env.writeOutput([]byte(strings.Join(parts, " ") + "\n"))
	return value.Null{}, nil
}

func echoText(v value.Value) string {
	switch v := v.(type) {
	case value.String:
		return string(v)
	case value.Bytes:
		return strings.TrimSuffix(string(v), "\n")
	default:
		return v.String()
	}
}
