package eval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/sandgorgon/9p/server"

	"github.com/sandgorgon/9sh/kyu/value"
)

// A pipe (`a | b | c`) moves items along as they are produced. Inside
// this package a stage's result may therefore be a *stream, but a
// stream never leaves the pipe it belongs to: whatever keeps the result
// collects it into an ordinary value (see evalExpr), so kyu code never
// holds one and can't use one twice.
//
// Streams are pulled. The end of the pipe asks the stage before it for
// an item, which asks the one before that. All kyu code in a pipe runs
// this way, on the one goroutine doing the evaluating, as the rest of
// this package assumes. Only external commands run beside it (see
// command.go).
//
// poll never waits for a command. It can answer pollWait, "nothing
// yet", which travels down the pipe to whoever is driving it, and that
// waits for whichever command is ready first (pipeline.wait). Otherwise
// a stage asking a quiet command for its next line would hide output
// that another command in the same pipe has ready.

type pollState int

const (
	pollItem pollState = iota
	pollWait           // nothing yet; ask again after pipeline.wait
	pollEnd
)

type streamKind int

const (
	itemStream  streamKind = iota // kyu values
	bytesStream                   // value.Bytes chunks, cut anywhere; a command's output
	textStream                    // the same, but collected into a String (cat)
)

type stream struct {
	kind streamKind
	poll func() (value.Value, pollState, error)

	// stop says no more items are wanted, so commands feeding this
	// stream can end. May be nil, and may be called more than once.
	stop func()

	// cmd is set when this is a command's output that nothing has read
	// from yet, so it can be connected straight to another command.
	cmd *command
}

func (*stream) Kind() string   { return "stream" }
func (*stream) String() string { return "<stream>" }

func (s *stream) halt() {
	if s.stop != nil {
		s.stop()
	}
}

// then is a stream of items computed from s's, stopping s when it is
// stopped itself.
func (s *stream) then(poll func() (value.Value, pollState, error)) *stream {
	return &stream{poll: poll, stop: s.stop}
}

// pipeline is one running pipe: the commands in it, and the way they
// tell the evaluator that one of them has something new.
type pipeline struct {
	env  *Env // nil when a list function is called outside a pipe
	wake chan struct{}

	mu   sync.Mutex
	cmds []*command // in pipe order

	restoreInterrupt func()
	onClose          []func() // what sources need undone
}

// newPipeline starts a pipe. The caller must close it, which leaves
// nothing running however the pipe ended.
func newPipeline(env *Env) *pipeline {
	return &pipeline{env: env, wake: make(chan struct{}, 1)}
}

// signal wakes the evaluator if it's waiting, or keeps its next wait
// from waiting.
func (p *pipeline) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// add registers a started command. The first one makes Ctrl+C reach the
// pipe: it interrupts every command in it, and whatever outer pipe this
// one is running inside of.
func (p *pipeline) add(c *command) {
	p.mu.Lock()
	p.cmds = append(p.cmds, c)
	first := len(p.cmds) == 1
	p.mu.Unlock()
	if !first {
		return
	}
	outer := p.env.InterruptHandler()
	p.env.SetInterruptHandler(func() {
		p.mu.Lock()
		cmds := append([]*command(nil), p.cmds...)
		p.mu.Unlock()
		for _, c := range cmds {
			c.interrupt()
		}
		if outer != nil {
			outer()
		}
	})
	p.restoreInterrupt = func() { p.env.SetInterruptHandler(outer) }
}

// close stops whatever is still running, and makes the last command's
// exit code the one exit_code() gives.
func (p *pipeline) close() {
	for _, fn := range p.onClose {
		fn()
	}
	if len(p.cmds) == 0 {
		return
	}
	for i := len(p.cmds) - 1; i >= 0; i-- {
		p.cmds[i].close()
	}
	p.restoreInterrupt()
	if last := p.cmds[len(p.cmds)-1]; last.exit != nil {
		p.env.SetLastExitCode(last.exit)
	}
}

// cancelled returns an error once the evaluation has been cancelled.
func (p *pipeline) cancelled() error {
	if p.env == nil {
		return nil
	}
	if ctx := p.env.CancelContext(); ctx != nil {
		return ctx.Err()
	}
	return nil
}

// wait blocks until a command, or a file being read, has something new.
// Ctrl+C doesn't cut it short while there are commands: those are
// interrupted, and given the chance to end and have their last output
// read (ping's summary). Where nobody interrupts them, in a killed
// background job or a host of hosts_run, the pipe is abandoned instead
// and close stops them.
func (p *pipeline) wait() error {
	var done <-chan struct{}
	var ctx context.Context
	if p.env != nil && (len(p.cmds) == 0 || p.env.CancelFunc() == nil) {
		if ctx = p.env.CancelContext(); ctx != nil {
			done = ctx.Done()
		}
	}
	select {
	case <-p.wake:
		return nil
	case <-done:
		return ctx.Err()
	}
}

// errEnough is returned by an each function that wants no more items.
var errEnough = errors.New("enough")

// each runs s to its end, or until fn returns an error or errEnough.
func (p *pipeline) each(s *stream, fn func(value.Value) error) error {
	for {
		v, st, err := s.poll()
		if err != nil {
			return err
		}
		switch st {
		case pollEnd:
			return nil
		case pollWait:
			if err := p.wait(); err != nil {
				return err
			}
		case pollItem:
			if err := fn(v); err != nil {
				if err == errEnough {
					s.halt()
					return nil
				}
				return err
			}
		}
	}
}

// collect turns a stage's result into an ordinary value: all of a
// stream's items as a List, or a command's output as one Bytes.
func (p *pipeline) collect(v value.Value) (value.Value, error) {
	s, ok := v.(*stream)
	if !ok {
		return v, nil
	}
	if s.kind == itemStream {
		var out []value.Value
		err := p.each(s, func(v value.Value) error {
			out = append(out, v)
			return nil
		})
		if err != nil {
			return nil, err
		}
		return value.NewList(out), nil
	}
	var buf bytes.Buffer
	err := p.each(s, func(v value.Value) error {
		buf.Write(v.(value.Bytes))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if s.kind == textStream {
		return value.String(buf.String()), nil
	}
	return value.Bytes(buf.Bytes()), nil
}

// items gives a list function its input, item by item: a list's
// elements, or the lines of a text (see lines).
func (p *pipeline) items(v value.Value, fnName string) (*stream, error) {
	switch x := v.(type) {
	case *stream:
		if x.kind == itemStream {
			return x, nil
		}
		return lineStream(x), nil
	case *value.List:
		return p.listStream(x.Elems), nil
	case value.Bytes, value.String:
		return p.listStream(textLines(v)), nil
	}
	return nil, fmt.Errorf("%s: expected a list/table input, got %s", fnName, v.Kind())
}

// cancelEvery is how many items a source produces between checks for
// Ctrl+C.
const cancelEvery = 256

// source is a stream of what next produces, until it reports false.
func (p *pipeline) source(next func() (value.Value, bool, error)) *stream {
	n, stopped := 0, false
	return &stream{
		poll: func() (value.Value, pollState, error) {
			if stopped {
				return nil, pollEnd, nil
			}
			if n++; n%cancelEvery == 0 {
				if err := p.cancelled(); err != nil {
					return nil, pollEnd, err
				}
			}
			v, ok, err := next()
			if err != nil || !ok {
				stopped = true
				return nil, pollEnd, err
			}
			return v, pollItem, nil
		},
		stop: func() { stopped = true },
	}
}

// fileStream is f's content as it is read, which may be as slow as a
// running job's output. It closes f.
func (p *pipeline) fileStream(f server.File, kind streamKind, label string) *stream {
	ctx, cancel := context.WithCancel(context.Background())
	p.onClose = append(p.onClose, cancel)
	out := make(chan []byte, outputChunks)
	var readErr error // set before out is closed
	go func() {
		readErr = copyFile(ctx, f, func(b []byte) bool {
			select {
			case out <- append([]byte(nil), b...):
				p.signal()
				return true
			case <-ctx.Done():
				return false
			}
		})
		close(out)
		p.signal()
	}()
	return &stream{kind: kind, stop: cancel, poll: func() (value.Value, pollState, error) {
		select {
		case b, ok := <-out:
			if ok {
				return value.Bytes(b), pollItem, nil
			}
			if readErr != nil {
				return nil, pollEnd, fmt.Errorf("%s: %w", label, readErr)
			}
			return nil, pollEnd, nil
		default:
			return nil, pollWait, nil
		}
	}}
}

func (p *pipeline) listStream(elems []value.Value) *stream {
	i := 0
	return p.source(func() (value.Value, bool, error) {
		if i >= len(elems) {
			return nil, false, nil
		}
		i++
		return elems[i-1], true, nil
	})
}

// textLines is a String's or a Bytes's lines, as Strings without their
// newlines. A final newline ends the last line rather than starting an
// empty one.
func textLines(v value.Value) []value.Value {
	var b []byte
	switch v := v.(type) {
	case value.String:
		b = []byte(v)
	case value.Bytes:
		b = v
	}
	var out []value.Value
	for len(b) > 0 {
		line, rest, _ := bytes.Cut(b, []byte{'\n'})
		out = append(out, value.String(line))
		b = rest
	}
	return out
}

// lineStream is textLines for output that is still arriving.
func lineStream(s *stream) *stream {
	var buf []byte  // read but not yet handed out
	var scanned int // of buf, known to hold no newline
	ended := false
	return s.then(func() (value.Value, pollState, error) {
		for {
			if i := bytes.IndexByte(buf[scanned:], '\n'); i >= 0 {
				line := value.String(buf[:scanned+i])
				buf, scanned = buf[scanned+i+1:], 0
				return line, pollItem, nil
			}
			scanned = len(buf)
			if ended {
				if len(buf) == 0 {
					return nil, pollEnd, nil
				}
				line := value.String(buf)
				buf, scanned = nil, 0
				return line, pollItem, nil
			}
			v, st, err := s.poll()
			if err != nil || st == pollWait {
				return nil, st, err
			}
			if st == pollEnd {
				ended = true
				continue
			}
			buf = append(buf, v.(value.Bytes)...)
		}
	})
}

// Output receives what a pipe produces when nothing in the program keeps
// it: at the prompt, as a script's last statement, or as a background
// job's result. See EvalTo. Its methods are called on the evaluating
// goroutine.
type Output interface {
	// Bytes is the next part of a command's output, cut anywhere.
	Bytes(p []byte)
	// Item is the next value of a pipe of kyu values.
	Item(v value.Value)
}

// discard is the Output of a statement whose value nothing uses.
type discard struct{}

func (discard) Bytes([]byte)     {}
func (discard) Item(value.Value) {}

// run sends all of v, a pipe's result, to out.
func (p *pipeline) run(v value.Value, out Output) error {
	if list, ok := v.(*value.List); ok {
		for _, e := range list.Elems {
			out.Item(e)
		}
		return nil
	}
	s := v.(*stream)
	return p.each(s, func(v value.Value) error {
		if s.kind == itemStream {
			out.Item(v)
		} else {
			out.Bytes(v.(value.Bytes))
		}
		return nil
	})
}

// TextOutput is an Output that writes to w: a command's bytes as they
// are, and each item on a line of its own, as the prompt shows a value.
// Null items, which is what echo returns, are left out.
type TextOutput struct {
	w       io.Writer
	midLine bool
}

func NewTextOutput(w io.Writer) *TextOutput { return &TextOutput{w: w} }

func (t *TextOutput) Bytes(b []byte) {
	if len(b) > 0 {
		t.w.Write(b)
		t.midLine = b[len(b)-1] != '\n'
	}
}

func (t *TextOutput) Item(v value.Value) {
	if _, null := v.(value.Null); !null {
		io.WriteString(t.w, strings.TrimSuffix(echoText(v), "\n")+"\n")
	}
}

// EndLine ends a last line the output left unfinished.
func (t *TextOutput) EndLine() {
	if t.midLine {
		io.WriteString(t.w, "\n")
		t.midLine = false
	}
}
