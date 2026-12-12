package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	p9 "github.com/sandgorgon/9p"
	"github.com/sandgorgon/9p/server"

	"github.com/sandgorgon/9sh/kyu/value"
)

// command is an external command running as one stage of a pipe, as a
// job under /jobs like every other command (the local one, or a peer's
// inside @host{}). The job is in capture mode (see job/capture.go): this
// is the one reader that gets all of its output, and the command waits
// when this falls behind.
//
// Up to three goroutines move its bytes: one reads its output, one its
// stderr, and one writes its input. None of them runs kyu code.
type command struct {
	p       *pipeline
	name    string
	argv    []string
	jobRoot []string
	id      string
	root    server.File
	started time.Time

	ctx    context.Context // ends with stop; unblocks the two readers
	cancel context.CancelFunc

	out     chan []byte // its output; closed at the end, or once stopped
	readErr error       // why out was closed, if not the end; set before that
	errDone chan struct{}

	in *inputQueue // what's written to its stdin; nil if nothing is
	up *stream     // where the evaluator gets that from; nil if it doesn't

	// from is the command whose output is connected straight to this
	// one's input.
	from *command

	ended    bool // finish ran: it ended by itself and was read to the end
	stopOnce sync.Once
	exit     *int
}

const (
	outputChunk  = 64 << 10 // how much output is read at a time
	outputChunks = 4        // how many of those wait to be used
	inputWindow  = 64 << 10 // how much input waits to be written
)

// startCommand starts argv as the next stage of p, under env's job root
// (an @host{} block's differs from the pipe's own), with in as its stdin:
// nil for none, a stream, or a value (see renderForExternal). The result
// is the stream of its output, or an ErrorVal if it couldn't start.
func startCommand(p *pipeline, env *Env, name string, argv []string, in value.Value) (value.Value, error) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &command{
		p: p, name: name, argv: argv, jobRoot: env.JobRoot(), started: time.Now(),
		ctx: ctx, cancel: cancel,
		out: make(chan []byte, outputChunks), errDone: make(chan struct{}),
	}
	ok := false
	defer func() {
		if !ok {
			cancel()
		}
	}()

	root, err := env.Namespace().Attach(ctx, "9sh", "")
	if err != nil {
		return nil, err
	}
	c.root = root
	clone, err := openFile(ctx, root, p9.OREAD, jobPath(c.jobRoot, "clone")...)
	if err != nil {
		return nil, fmt.Errorf("%%%s: %w (is %s bound?)", name, err, jobPathStr(c.jobRoot))
	}
	idBytes, err := readAllFile(ctx, clone)
	if err != nil {
		return nil, fmt.Errorf("%%%s: reading job id: %w", name, err)
	}
	clone.Close()
	c.id = strings.TrimSpace(string(idBytes))

	if err := c.put("argv", strings.Join(argv, "\n")); err != nil {
		return nil, err
	}
	// A prior cd(...) overrides the job's default cwd (its own process's
	// os.Getwd(), see job.New), and /env's contents its environment.
	// Without either, the job's own defaults stand.
	cwd, envVars, err := jobCwdAndEnv(ctx, env, c.jobRoot)
	if err != nil {
		return nil, fmt.Errorf("%%%s: reading /env: %w", name, err)
	}
	if cwd != "" {
		if err := c.put("cwd", cwd); err != nil {
			return nil, err
		}
	}
	if envVars != nil {
		if err := c.put("env", strings.Join(envVars, "\n")); err != nil {
			return nil, err
		}
	}
	if err := c.put("ctl", "capture"); err != nil {
		return nil, fmt.Errorf("%w (is that host running an older 9sh?)", err)
	}
	stdout, err := c.open(p9.OREAD, "capture")
	if err != nil {
		return nil, err
	}
	stderr, err := c.open(p9.OREAD, "capture_err")
	if err != nil {
		stdout.Close()
		return nil, err
	}
	abandon := func() { stderr.Close(); stdout.Close() }

	if err := c.put("ctl", "start"); err != nil {
		abandon()
		return nil, err
	}
	// The start itself never fails: a command that couldn't be started
	// (no such file, no permission) is a job that failed at once. That is
	// an error value, not a Go error, so `??` can handle it.
	st, err := c.status("status")
	if err != nil {
		abandon()
		return nil, err
	}
	if st.State == "failed" {
		abandon()
		return value.ErrorVal{Msg: fmt.Sprintf("%%%s: %s", name, st.Err)}, nil
	}
	stdin, err := c.open(p9.OWRITE, "stdin")
	if err != nil {
		abandon()
		return nil, err
	}

	ok = true
	p.add(c)
	// Reading starts before any input is written: a command that answers
	// as it reads would otherwise wait for us while we wait for it.
	go c.readOutput(stdout)
	go c.readStderr(stderr)
	switch v := in.(type) {
	case nil:
		stdin.Close()
	case *stream:
		if v.cmd != nil {
			c.from = v.cmd
			go c.connect(stdin)
			break
		}
		c.in, c.up = newInputQueue(), v
		go c.writeInput(stdin)
	default:
		c.in = newInputQueue()
		c.in.add(renderForExternal(v))
		c.in.finish()
		go c.writeInput(stdin)
	}
	return &stream{kind: bytesStream, poll: c.poll, stop: c.stop, cmd: c}, nil
}

func (c *command) open(mode p9.Mode, file string) (server.File, error) {
	f, err := openFile(c.ctx, c.root, mode, jobPath(c.jobRoot, c.id, file)...)
	if err != nil {
		return nil, fmt.Errorf("%%%s: %w", c.name, err)
	}
	return f, nil
}

// put writes one of the job's small control files.
func (c *command) put(file, content string) error {
	f, err := c.open(p9.OWRITE, file)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Write(c.ctx, 0, []byte(content)); err != nil {
		return fmt.Errorf("%%%s: writing %s: %w", c.name, file, err)
	}
	return nil
}

// status reads the job's status, or with "wait" its final one.
func (c *command) status(file string) (jobWaitStatus, error) {
	var st jobWaitStatus
	f, err := c.open(p9.OREAD, file)
	if err != nil {
		return st, err
	}
	defer f.Close()
	b, err := readAllFile(c.ctx, f)
	if err != nil {
		return st, fmt.Errorf("%%%s: reading %s: %w", c.name, file, err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%%%s: decoding job status: %w", c.name, err)
	}
	return st, nil
}

// interrupt sends SIGINT, as Ctrl+C does in any shell, so the command
// can end its own way.
func (c *command) interrupt() {
	f, err := openFile(context.Background(), c.root, p9.OWRITE, jobPath(c.jobRoot, c.id, "ctl")...)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(context.Background(), 0, []byte("signal INT"))
}

// copyFile gives f's content to use, from its start to its end, or until
// ctx ends or use returns false, and closes it.
func copyFile(ctx context.Context, f server.File, use func([]byte) bool) error {
	defer f.Close()
	buf := make([]byte, outputChunk)
	var offset int64
	for {
		n, err := f.Read(ctx, offset, buf)
		offset += int64(n)
		if n > 0 && !use(buf[:n]) {
			return nil
		}
		if err == io.EOF || (err == nil && n == 0) {
			return nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil // stopped, not failed
			}
			return err
		}
	}
}

func (c *command) readOutput(f server.File) {
	c.readErr = copyFile(c.ctx, f, func(b []byte) bool {
		select {
		case c.out <- append([]byte(nil), b...):
			c.p.signal()
			return true
		case <-c.ctx.Done():
			return false
		}
	})
	close(c.out)
	c.p.signal()
}

// readStderr passes stderr on as it comes: to the terminal, or to the
// sink when something else owns the screen (see
// Env.SetExternalOutputSink). A sink gets whole lines, so that two
// commands' messages don't end up inside each other.
func (c *command) readStderr(f server.File) {
	defer close(c.errDone)
	sink := c.p.env.ExternalOutputSink()
	if sink == nil {
		copyFile(c.ctx, f, func(b []byte) bool { os.Stderr.Write(b); return true })
		return
	}
	var held []byte
	copyFile(c.ctx, f, func(b []byte) bool {
		held = append(held, b...)
		end := strings.LastIndexByte(string(held), '\n') + 1
		if end == 0 && len(held) > outputChunk {
			end = len(held)
		}
		if end > 0 {
			sink(held[:end])
			held = append([]byte(nil), held[end:]...)
		}
		return true
	})
	if len(held) > 0 {
		sink(held)
	}
}

// connect copies the output of the command before this one into its
// stdin, without involving the evaluator.
func (c *command) connect(stdin server.File) {
	for b := range c.from.out {
		if !writeAll(c.ctx, stdin, b) {
			c.from.stop()
			break
		}
	}
	stdin.Close()
}

// writeAll reports whether all of b was written. It isn't when the
// command closed its stdin or ended, which is ordinary (head).
func writeAll(ctx context.Context, f server.File, b []byte) bool {
	for len(b) > 0 {
		n, err := f.Write(ctx, 0, b[:min(len(b), outputChunk)])
		if err != nil {
			return false
		}
		b = b[n:]
	}
	return true
}

func (c *command) writeInput(stdin server.File) {
	for {
		b, ok := c.in.next()
		if !ok {
			break
		}
		if !writeAll(c.ctx, stdin, b) {
			c.in.refuse()
			c.p.signal()
			break
		}
		c.p.signal() // there's room again
	}
	stdin.Close()
}

// poll gives the next part of the command's output. While there is none,
// it moves the command's input along.
func (c *command) poll() (value.Value, pollState, error) {
	for {
		select {
		case b, ok := <-c.out:
			if !ok {
				return nil, pollEnd, c.finish()
			}
			return value.Bytes(b), pollItem, nil
		default:
		}
		if c.up == nil {
			return nil, pollWait, nil
		}
		switch c.in.state() {
		case inputFull:
			return nil, pollWait, nil
		case inputRefused:
			c.up.halt()
			c.up = nil
			continue
		}
		v, st, err := c.up.poll()
		if err != nil {
			return nil, pollEnd, err
		}
		switch st {
		case pollWait:
			return nil, pollWait, nil
		case pollEnd:
			c.in.finish()
			c.up = nil
		case pollItem:
			c.in.add(renderItem(v))
		}
	}
}

// finish records how the command ended, once all its output was read. An
// error here means the output is incomplete: this command's, or that of
// one connected to its input.
func (c *command) finish() error {
	if c.ended || c.ctx.Err() != nil {
		return nil
	}
	if c.readErr != nil {
		return fmt.Errorf("%%%s: reading its output: %w", c.name, c.readErr)
	}
	<-c.errDone
	st, err := c.status("wait")
	if err != nil {
		return err
	}
	c.ended = true
	c.exit = st.ExitCode
	if host, ok := isProxyJobRoot(c.jobRoot); ok {
		if rec := c.p.env.ProxyRecorder(); rec != nil {
			remoteID, _ := strconv.Atoi(c.id)
			rec(host, remoteID, c.argv, c.started, time.Now(), st.ExitCode, st.Signal)
		}
	}
	if st.State == "failed" {
		return fmt.Errorf("%%%s: %s", c.name, st.Err)
	}
	if from := c.from; from != nil {
		select {
		case _, open := <-from.out:
			if !open && from.readErr != nil {
				return fmt.Errorf("%%%s: reading its output: %w", from.name, from.readErr)
			}
		default:
		}
	}
	return nil
}

// stop tells the command its output isn't wanted anymore. Closing the
// capture is what ends it; see job.readerGone.
func (c *command) stop() { c.stopOnce.Do(c.cancel) }

// closeWait is how long a pipe that ended waits for a stopped command's
// files to be closed, which is what delivers the stop. Only a host that
// doesn't answer takes noticeable time.
const closeWait = 2 * time.Second

// close is the pipe ending. A command that hasn't ended is stopped.
func (c *command) close() {
	if c.ended {
		c.cancel()
		return
	}
	drained := false
	select {
	case _, open := <-c.out:
		drained = !open && c.ctx.Err() == nil && c.readErr == nil
	default:
	}
	if drained {
		// Connected to the next command, which read all of it.
		if c.finish() == nil {
			c.cancel()
			return
		}
	}
	c.stop()
	c.in.abandon()
	timeout := time.After(closeWait)
	for open := true; open; {
		select {
		case _, open = <-c.out:
		case <-timeout:
			open = false
		}
	}
	select {
	case <-c.errDone:
	case <-timeout:
	}
	// Having enough of a command's output is not its failure.
	zero := 0
	c.exit = &zero
	if host, ok := isProxyJobRoot(c.jobRoot); ok {
		if rec := c.p.env.ProxyRecorder(); rec != nil {
			go recordProxyJobAsync(c.p.env.Namespace(), c.jobRoot, c.id, host, c.argv, c.started, rec)
		}
	}
}

type inputState int

const (
	inputRoom inputState = iota
	inputFull
	inputRefused // the command doesn't read its stdin anymore
)

// inputQueue holds input between the evaluator, which must not block,
// and the goroutine writing it to the command, which does.
type inputQueue struct {
	mu       sync.Mutex
	cond     *sync.Cond
	buf      []byte
	finished bool
	refused  bool
}

func newInputQueue() *inputQueue {
	q := &inputQueue{}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *inputQueue) add(b []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.refused {
		q.buf = append(q.buf, b...)
		q.cond.Broadcast()
	}
}

func (q *inputQueue) finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.finished = true
	q.cond.Broadcast()
}

func (q *inputQueue) refuse() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.refused, q.buf = true, nil
	q.cond.Broadcast()
}

// abandon makes the writer stop. q may be nil.
func (q *inputQueue) abandon() {
	if q != nil {
		q.refuse()
	}
}

func (q *inputQueue) state() inputState {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case q.refused:
		return inputRefused
	case len(q.buf) >= inputWindow:
		return inputFull
	}
	return inputRoom
}

// next waits for input and takes all of it; false means there won't be
// any more.
func (q *inputQueue) next() ([]byte, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.buf) == 0 && !q.finished && !q.refused {
		q.cond.Wait()
	}
	if len(q.buf) == 0 {
		return nil, false
	}
	b := q.buf
	q.buf = nil
	return b, true
}
