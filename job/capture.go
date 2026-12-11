package job

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	p9 "github.com/sandgorgon/9p"
)

// A job in capture mode (ctl `capture`, before start) has one reader
// that gets every byte of its output: whatever the command is piped
// into. Its stdout and stderr go to a captureBuf each, read through the
// /jobs files "capture" and "capture_err", as well as to the usual
// growBufs, which keep only the recent part for anyone looking.
//
// The difference is what happens when the reader is slow. A growBuf
// drops its oldest output; a captureBuf makes the command wait, so
// nothing is lost and nothing piles up.

// captureWindow is how much unread output a captured job holds before
// the command has to wait for its reader.
const captureWindow = 1 << 20

// stopGrace is how long a command gets to end by itself once its reader
// is gone; see readerGone.
const stopGrace = 2 * time.Second

var errReaderGone = errors.New("the reader of this output is gone")

// captureBuf holds the output its one reader hasn't read yet. A read at
// offset N says everything before N has arrived (the same offsets 9P
// reads carry), so that part is let go and the writer may continue.
type captureBuf struct {
	mu     sync.Mutex
	cond   *sync.Cond
	data   []byte
	base   int64 // offset of data[0]
	closed bool  // the job ended; what's left can still be read

	// Set once nobody will read the rest, so a write must never wait.
	// Then writes fail with gone, or are dropped if it's nil.
	released bool
	gone     error

	taken bool // its one reader opened it
}

func newCaptureBuf() *captureBuf {
	b := &captureBuf{}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *captureBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	written := 0
	for written < len(p) {
		for len(b.data) >= captureWindow && !b.released && !b.closed {
			b.cond.Wait()
		}
		if b.closed {
			return written, io.ErrClosedPipe
		}
		if b.released {
			if b.gone != nil {
				return written, b.gone
			}
			return len(p), nil
		}
		n := min(len(p)-written, captureWindow-len(b.data))
		b.data = append(b.data, p[written:written+n]...)
		written += n
		b.cond.Broadcast()
	}
	return written, nil
}

func (b *captureBuf) Read(ctx context.Context, offset int64, p []byte) (int, error) {
	stop := context.AfterFunc(ctx, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.cond.Broadcast()
	})
	defer stop()
	b.mu.Lock()
	defer b.mu.Unlock()
	if offset < b.base || offset > b.base+int64(len(b.data)) {
		return 0, errors.New("a capture can only be read in order")
	}
	if offset > b.base {
		b.data = b.data[offset-b.base:]
		b.base = offset
		b.cond.Broadcast()
	}
	for len(b.data) == 0 {
		if b.closed {
			return 0, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		b.cond.Wait()
	}
	return copy(p, b.data), nil
}

// close marks the end of the output, once the job has ended.
func (b *captureBuf) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	b.cond.Broadcast()
}

// release makes sure no write waits from now on; gone is what a write
// then fails with, or nil to drop its bytes.
func (b *captureBuf) release(gone error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.released {
		return
	}
	b.released, b.gone = true, gone
	b.cond.Broadcast()
}

// SetCapture opts a not yet started subprocess job into capture mode.
func (j *Job) SetCapture() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	switch {
	case j.kind != KindSubprocess:
		return errors.New("ctl: capture: not supported for in-process jobs")
	case j.state != StatePending:
		return errors.New("ctl: capture: must be set before start")
	case j.usePty:
		return errors.New("ctl: capture: not supported for a pty job")
	}
	if j.capOut == nil {
		j.capOut, j.capErr = newCaptureBuf(), newCaptureBuf()
	}
	return nil
}

// captures returns the job's two capture buffers, nil outside capture
// mode.
func (j *Job) captures() (out, errOut *captureBuf) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.capOut, j.capErr
}

func (j *Job) releaseCaptures(gone error) {
	out, errOut := j.captures()
	if out != nil {
		out.release(gone)
		errOut.release(nil)
	}
}

// readerGone stops a captured job whose stdout reader left before the
// end: the pipe it writes to is closed and it is sent SIGPIPE, what a
// command in any shell's pipe gets. Sending it, not only leaving it for
// the next write, also ends one that is quiet (tail -f). One that
// ignores SIGPIPE is asked to end with SIGTERM a little later.
func (j *Job) readerGone() {
	j.releaseCaptures(errReaderGone)
	j.mu.Lock()
	proc, pipes, terminal := j.proc, j.pipes, j.state.Terminal()
	j.mu.Unlock()
	if pipes != nil {
		pipes.abandon()
	}
	if terminal || proc == nil || proc.Process == nil {
		return
	}
	proc.Process.Signal(syscall.SIGPIPE)
	time.AfterFunc(stopGrace, func() {
		select {
		case <-j.waitCh:
		default:
			proc.Process.Signal(syscall.SIGTERM)
		}
	})
}

// tee writes to recent, which never blocks, then to capture, which may.
type tee struct {
	recent  *growBuf
	capture *captureBuf
}

func (t tee) Write(p []byte) (int, error) {
	if _, err := t.recent.Write(p); err != nil {
		return 0, err
	}
	return t.capture.Write(p)
}

// outputPipes are what a plain subprocess's stdout and stderr go
// through. os/exec can do this itself, but then the job lasts until
// every process holding the pipes is gone, which a child that the
// command started and left behind can make forever. That wait is right
// for a job left alone (the output may still be coming), not for one
// told to stop.
type outputPipes struct {
	r, w   [2]*os.File // stdout, stderr
	to     [2]io.Writer
	copied sync.WaitGroup

	mu        sync.Mutex
	exited    bool
	abandoned bool
}

// abandonDrain is how long the last output of a job that was stopped may
// take to be read.
const abandonDrain = 100 * time.Millisecond

func (j *Job) connectOutput(cmd *exec.Cmd) (*outputPipes, error) {
	o := &outputPipes{to: [2]io.Writer{j.stdout, j.stderr}}
	if out, errOut := j.captures(); out != nil {
		o.to = [2]io.Writer{tee{j.stdout, out}, tee{j.stderr, errOut}}
	}
	for i := range o.r {
		var err error
		if o.r[i], o.w[i], err = os.Pipe(); err != nil {
			o.close()
			return nil, err
		}
	}
	cmd.Stdout, cmd.Stderr = o.w[0], o.w[1]
	return o, nil
}

// close is for a command that couldn't be started.
func (o *outputPipes) close() {
	for i := range o.r {
		o.r[i].Close() // nil is fine
		o.w[i].Close()
	}
}

// start copies the output once the command has its own ends.
func (o *outputPipes) start() {
	for i := range o.r {
		o.w[i].Close()
		o.copied.Go(func() {
			io.Copy(o.to[i], o.r[i])
			// Also when nobody wants the rest: whoever still writes gets
			// SIGPIPE.
			o.r[i].Close()
		})
	}
}

// wait is called when the command itself has exited, and returns once
// its output has been read.
func (o *outputPipes) wait() {
	o.mu.Lock()
	o.exited = true
	o.cutLocked()
	o.mu.Unlock()
	o.copied.Wait()
}

// abandon says the job was told to stop, so nothing is to wait for
// output from processes the command leaves behind.
func (o *outputPipes) abandon() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.abandoned = true
	o.cutLocked()
}

func (o *outputPipes) cutLocked() {
	if o.exited && o.abandoned {
		for _, r := range o.r {
			r.SetReadDeadline(time.Now().Add(abandonDrain))
		}
	}
}

// connectStdin feeds the job's stdin to cmd from a goroutine of its
// own. Leaving it to os/exec (cmd.Stdin = j.stdinR) would make Wait sit
// until the writer closes its end, even after the command is gone: in a
// pipe the writer may have nothing to say for hours.
func (j *Job) connectStdin(cmd *exec.Cmd) error {
	w, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	go func() {
		io.Copy(w, j.stdinR)
		w.Close()
		// The command closed its stdin or ended: whoever is still
		// writing should stop.
		j.stdinR.Close()
	}()
	return nil
}

// captureFile is /jobs/<id>/capture or capture_err. Only one reader can
// have it open, since what it reads is gone for anyone else.
type captureFile struct {
	baseFile
	job    *Job
	stderr bool
	opened *captureBuf
}

func (f *captureFile) Open(ctx context.Context, mode p9.Mode) error {
	out, errOut := f.job.captures()
	buf := out
	if f.stderr {
		buf = errOut
	}
	if buf == nil {
		return fmt.Errorf("jobfs: %s: job %d isn't being captured", f.name, f.job.ID)
	}
	buf.mu.Lock()
	defer buf.mu.Unlock()
	if buf.taken {
		return fmt.Errorf("jobfs: %s: already has a reader", f.name)
	}
	buf.taken = true
	f.opened = buf
	return nil
}

func (f *captureFile) Read(ctx context.Context, offset int64, p []byte) (int, error) {
	if f.opened == nil {
		return 0, fmt.Errorf("jobfs: %s: not open", f.name)
	}
	return f.opened.Read(ctx, offset, p)
}

func (f *captureFile) Write(ctx context.Context, offset int64, p []byte) (int, error) {
	return 0, fmt.Errorf("jobfs: %s: read-only", f.name)
}

// Close also covers a reader whose connection dropped: the 9P server
// closes every file a lost client had open.
func (f *captureFile) Close() error {
	if f.opened == nil {
		return nil
	}
	f.opened = nil
	if f.stderr {
		_, errOut := f.job.captures()
		errOut.release(nil)
		return nil
	}
	f.job.readerGone()
	return nil
}
