package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandgorgon/9p/server"
	"github.com/sandgorgon/9sh/kyu/value"
	"github.com/sandgorgon/tui/term"
)

// attach()'s detach key is ssh's escape sequence: Enter, then '~', then
// '.' ("~." at the start of a line). A '~' at the start of a line is held
// back until the next key decides: '.' detaches, a second '~' sends one
// literal '~', anything else sends the held '~' followed by that key.
// The start of the session counts as the start of a line.
//
// It replaced Ctrl-] (telnet's key), which collides with vim's
// jump-to-tag and so cost a remote vim a common key. "~." consumes no
// control key at all, and ssh users already know it.
const detachHelp = "Enter ~. to detach"

var errDetached = errors.New("attach: detached")

// jobPtyFiles is attach's view of a &pty job: the same server.File
// handles the job record's own "stdin"/"stdout"/"ctl" fields already
// opened (via buildJobRecord), reached through value.Record.Backing
// rather than reopening fresh ones from a path — those are already
// correctly rooted even for an @host-remote job, which reconstructing
// a path from the calling Env's *current* JobRoot could get wrong once
// the @host{} block that built the job has since ended (see
// evalBackgroundSubprocess's own note on the same "the record, not the
// environment, is the source of truth" reasoning).
//
// It owns a context of its own (derived from the record's), so detaching
// can cancel a Read blocked on the job's output without touching the
// record: Read then reports io.EOF, which ends both the plain-terminal
// copy loop and, in the TUI, widget.Terminal's read loop (its OnExit
// brings the prompt back). Close likewise only cancels that context and
// never clunks the record's files, so the same record can be attached
// again later.
//
// escapes turns the "~." detach sequence on (attach()) or off (a
// foreground fullscreen program run on a remote host — see
// runExternalFullscreenRemote — which, like a local %vim, gets every key
// and ends only when the program does).
type jobPtyFiles struct {
	ctx       context.Context
	cancel    context.CancelFunc
	stdin     server.File
	stdout    server.File
	stdoutOff int64
	ctl       server.File
	status    server.File // nil in unit tests with fake files

	// redraw: the view starts after output the job dropped (see
	// job_output_limit), so the first Resize also asks the program to
	// redraw (SIGWINCH): the kept tail can start mid-screen.
	redraw     bool
	redrawOnce sync.Once

	escapes bool

	mu          sync.Mutex // guards the escape state below and orders Writes
	atLineStart bool
	sawTilde    bool
	detached    atomic.Bool

	// Output is read on a goroutine of its own (readOnce starts it) and
	// handed to Read through chunks, so Read can stop waiting the moment
	// done closes. Cancelling ctx alone isn't enough: a read of a remote
	// job's stdout is a 9P request that stays blocked until the job
	// prints again, cancelled or not.
	readOnce  sync.Once
	chunks    chan outChunk
	pending   []byte
	done      chan struct{}
	closeOnce sync.Once
}

type outChunk struct {
	b   []byte
	err error
}

// newJobPtyFiles wraps a job's raw files; ctx is the record's own.
func newJobPtyFiles(ctx context.Context, stdin, stdout, ctl server.File, escapes bool) *jobPtyFiles {
	ctx, cancel := context.WithCancel(ctx)
	return &jobPtyFiles{
		ctx: ctx, cancel: cancel,
		stdin: stdin, stdout: stdout, ctl: ctl,
		escapes: escapes, atLineStart: true,
		chunks: make(chan outChunk), done: make(chan struct{}),
	}
}

// jobPtyFilesFor extracts a &pty job's raw files from rec, or a clear
// error if rec isn't a pty job record at all (not a job, or a job
// without a pty — see job.SetPty/the kyu &pty syntax).
func jobPtyFilesFor(rec *value.Record, escapes bool) (*jobPtyFiles, error) {
	statusV, ok := rec.Get("status")
	if !ok {
		return nil, errors.New("attach: expected a job record (no status field)")
	}
	status, ok := statusV.(*value.Record)
	if !ok {
		return nil, errors.New("attach: expected a job record (status isn't a record)")
	}
	if ptyV, _ := status.Get("pty"); ptyV != value.Bool(true) {
		return nil, errors.New("attach: job has no pty — start it with &pty (or `ctl pty` before `ctl start`)")
	}

	stdinF, err := jobFileBacking(rec, "stdin")
	if err != nil {
		return nil, err
	}
	stdoutF, err := jobFileBacking(rec, "stdout")
	if err != nil {
		return nil, err
	}
	ctlF, err := jobFileBacking(rec, "ctl")
	if err != nil {
		return nil, err
	}
	statusF, err := jobFileBacking(rec, "status")
	if err != nil {
		return nil, err
	}
	files := newJobPtyFiles(stdinF.ctx, stdinF.file, stdoutF.file, ctlF.file, escapes)
	files.status = statusF.file
	// Start at the oldest kept byte: with job_output_limit, the ones
	// before it are gone.
	if v, ok := status.Get("output_start"); ok {
		if n, ok := v.(value.Int); ok && n > 0 {
			files.stdoutOff = int64(n)
			files.redraw = true
		}
	}
	return files, nil
}

// rawBackedField is the common shape bytesField and textField (both in
// namespace.go) share under the hood — just enough for attach to reach
// their already-open file and ctx, whichever concrete type backs name.
type rawBackedField struct {
	ctx  context.Context
	file server.File
}

func jobFileBacking(rec *value.Record, name string) (rawBackedField, error) {
	b, ok := rec.Backing(name)
	if !ok {
		return rawBackedField{}, fmt.Errorf("attach: job record has no %q field", name)
	}
	switch f := b.(type) {
	case *bytesField:
		return rawBackedField{ctx: f.ctx, file: f.file}, nil
	case *textField:
		return rawBackedField{ctx: f.ctx, file: f.file}, nil
	case *jsonField:
		return rawBackedField{ctx: f.ctx, file: f.file}, nil
	default:
		return rawBackedField{}, fmt.Errorf("attach: %q field has unexpected backing %T", name, b)
	}
}

// Read implements io.Reader against the job's live stdout stream —
// blocking for more output exactly like growBuf.Read already does for
// every other reader of a job's stdout (see job/growbuf.go), which is
// what makes this behave like a real pty's own blocking read. After a
// detach it reports io.EOF: the stream has ended for this viewer, even
// though the job itself goes on.
func (f *jobPtyFiles) Read(p []byte) (int, error) {
	if len(f.pending) > 0 {
		n := copy(p, f.pending)
		f.pending = f.pending[n:]
		return n, nil
	}
	f.readOnce.Do(func() { go f.readOutput() })
	select {
	case c := <-f.chunks:
		if c.err != nil {
			if f.detached.Load() {
				return 0, io.EOF
			}
			return 0, c.err
		}
		n := copy(p, c.b)
		f.pending = c.b[n:]
		return n, nil
	case <-f.done:
		return 0, io.EOF
	}
}

// readOutput feeds the job's stdout to Read through chunks until it ends
// or this view is done. After a detach it may stay blocked in a remote
// read until the job's next output; it then sees done and exits.
func (f *jobPtyFiles) readOutput() {
	buf := make([]byte, 4096)
	for {
		n, err := f.stdout.Read(f.ctx, f.stdoutOff, buf)
		f.stdoutOff += int64(n)
		if n > 0 {
			select {
			case f.chunks <- outChunk{b: append([]byte(nil), buf[:n]...)}:
			case <-f.done:
				return
			}
		}
		if err != nil {
			// Fell behind a job_output_limit trim (the job printed more
			// than the limit faster than it reached us): skip to the
			// oldest kept byte instead of ending. Only forward, so this
			// can't loop.
			if start := f.outputStart(); start > f.stdoutOff {
				f.stdoutOff = start
				continue
			}
			select {
			case f.chunks <- outChunk{err: err}:
			case <-f.done:
			}
			return
		}
	}
}

// outputStart reads the job's status for the offset of its oldest kept
// output byte, or 0 if it can't (no status file, unreadable).
func (f *jobPtyFiles) outputStart() int64 {
	if f.status == nil {
		return 0
	}
	b, err := readAllFile(f.ctx, f.status)
	if err != nil {
		return 0
	}
	var st struct {
		OutputStart int64 `json:"output_start"`
	}
	if json.Unmarshal(b, &st) != nil {
		return 0
	}
	return st.OutputStart
}

// Write sends p to the job's stdin — reaching a real pty job's line
// discipline directly (Ctrl-D becomes EOF, Ctrl-C/Ctrl-Z become real
// signals), exactly like typing at a real terminal — after taking out
// the "~." detach sequence when escapes is on (see detachHelp). offset
// is always 0: job/fs.go's stdinFile.Write ignores it (see
// job.Job.writeStdin). Serialized by mu: inside the TUI, keystrokes and
// widget.Terminal's own replies to terminal queries arrive from
// different goroutines.
func (f *jobPtyFiles) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.detached.Load() {
		return 0, errDetached
	}
	if !f.escapes {
		return f.stdin.Write(f.ctx, 0, p)
	}
	out := make([]byte, 0, len(p)+1)
	for _, b := range p {
		if f.sawTilde {
			f.sawTilde = false
			switch b {
			case '.':
				if len(out) > 0 {
					if _, err := f.stdin.Write(f.ctx, 0, out); err != nil {
						return 0, err
					}
				}
				f.detach()
				return len(p), nil
			case '~':
				out = append(out, '~')
				f.atLineStart = false
				continue
			default:
				out = append(out, '~')
			}
		} else if f.atLineStart && b == '~' {
			f.sawTilde = true
			continue
		}
		out = append(out, b)
		f.atLineStart = b == '\r' || b == '\n'
	}
	if len(out) > 0 {
		if _, err := f.stdin.Write(f.ctx, 0, out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// detach ends this attachment: Detached reports true, and cancelling
// ctx unblocks a Read waiting on the job's output (which then reports
// io.EOF). The job itself is untouched.
func (f *jobPtyFiles) detach() {
	f.detached.Store(true)
	f.finish()
}

// finish ends this view: Read returns io.EOF from now on, and the
// output reader is told to stop.
func (f *jobPtyFiles) finish() {
	f.closeOnce.Do(func() {
		close(f.done)
		f.cancel()
	})
}

// Detached reports whether the user typed the detach sequence.
func (f *jobPtyFiles) Detached() bool { return f.detached.Load() }

// Resize writes `resize ROWS COLS` to the job's ctl file — see
// job.Job.resize's own doc comment for why that order matches stty
// size's own output order.
func (f *jobPtyFiles) Resize(rows, cols int) error {
	_, err := f.ctl.Write(f.ctx, 0, []byte(fmt.Sprintf("resize %d %d", rows, cols)))
	if err == nil && f.redraw {
		f.redrawOnce.Do(func() { _, _ = f.ctl.Write(f.ctx, 0, []byte("signal WINCH")) })
	}
	return err
}

// Close ends this view of the job without touching the job or the job
// record's files (they belong to the record, which can be attached
// again): it only cancels the context, unblocking any pending Read.
func (f *jobPtyFiles) Close() error {
	f.finish()
	return nil
}

var _ AttachStream = (*jobPtyFiles)(nil)

// stdinSource reads local input for attachCopyLoop. done is closed once
// the job's output has ended; a source that can stop waiting then (see
// pollingStdin) returns io.EOF, so the loop ends on its own when the
// program exits instead of waiting for one more keystroke.
type stdinSource func(p []byte, done <-chan struct{}) (int, error)

// pollingStdin is the real terminal's stdinSource: it waits for input
// in short slices (waitReadable, per OS) so it can notice done between
// them. A plain blocking read can't be cancelled portably once started.
func pollingStdin(p []byte, done <-chan struct{}) (int, error) {
	fd := int(os.Stdin.Fd())
	for {
		select {
		case <-done:
			return 0, io.EOF
		default:
		}
		ready, err := waitReadable(fd, 100*time.Millisecond)
		if err != nil {
			return 0, err
		}
		if !ready {
			continue
		}
		// Check again before taking the key: if the program ended while
		// we waited, the key belongs to the prompt that comes back, not
		// to the program that's gone (it would be swallowed).
		select {
		case <-done:
			return 0, io.EOF
		default:
		}
		return os.Stdin.Read(p)
	}
}

// attachCopyLoop shuttles bytes between the attaching terminal (read via
// in, written to out — already in whatever mode the caller wants; the
// real caller puts the terminal in raw mode first) and a job's pty
// until the user detaches, the job's output ends (the program exited),
// local input ends, or writing to the job fails.
func attachCopyLoop(in stdinSource, out io.Writer, job interface {
	io.Reader
	io.Writer
	Detached() bool
}) {
	outDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, job)
		close(outDone)
	}()

	buf := make([]byte, 4096)
	for {
		n, err := in(buf, outDone)
		if n > 0 {
			if _, werr := job.Write(buf[:n]); werr != nil || job.Detached() {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// runAttached shows files' job on the terminal until it ends or the user
// detaches, then calls onDone exactly once. Inside the interactive TUI
// (env.PassthroughBlocked() non-empty — direct stdio inheritance isn't
// safe there, see its own doc comment) it hands files to the
// AttachHandlerFunc package replui registered (a real terminal-emulator
// widget, via tui's pty.Stream seam) and returns at once; onDone runs
// later, when the takeover ends. Otherwise it drives raw-mode
// passthrough on the real terminal itself and returns when done.
// banner prints the attach/detach notes around a plain-terminal session
// (attach() wants them; a foreground program, like a local one, doesn't).
func runAttached(env *Env, files *jobPtyFiles, banner bool, onDone func()) error {
	if err := canAttach(env); err != nil {
		return err
	}
	if env.PassthroughBlocked() != "" {
		env.AttachHandler()(files, func(error) { onDone() })
		return nil
	}
	defer onDone()

	saved, err := term.MakeRaw(os.Stdin)
	if err != nil {
		return err
	}
	defer term.Restore(os.Stdin, saved)

	if sz, err := term.GetSize(os.Stdout); err == nil {
		_ = files.Resize(sz.Rows, sz.Cols)
	}
	watcher := term.NewWatcher()
	defer watcher.Stop()
	resizeQuit := make(chan struct{})
	defer close(resizeQuit)
	go func() {
		for {
			select {
			case <-watcher.Resize():
				if sz, err := term.GetSize(os.Stdout); err == nil {
					_ = files.Resize(sz.Rows, sz.Cols)
				}
			case <-resizeQuit:
				return
			}
		}
	}()

	if banner {
		fmt.Fprintf(os.Stdout, "\r\n[attached — %s]\r\n", detachHelp)
	}
	attachCopyLoop(pollingStdin, os.Stdout, files)
	if banner {
		if files.Detached() {
			fmt.Fprint(os.Stdout, "\r\n[detached]\r\n")
		} else {
			fmt.Fprint(os.Stdout, "\r\n[job ended]\r\n")
		}
	}
	return nil
}

// canAttach reports why runAttached can't show a job here, if it
// can't: in the TUI with no attach handler registered, or outside it
// without a real terminal. Callers that start a job just to show it
// (runExternalFullscreenRemote) check this first, so a failure doesn't
// leave a job running on the host with nothing attached to it.
func canAttach(env *Env) error {
	if reason := env.PassthroughBlocked(); reason != "" {
		if env.AttachHandler() == nil {
			return errors.New(reason)
		}
		return nil
	}
	if !term.IsTerminal(os.Stdin) {
		return errors.New("stdin isn't a terminal")
	}
	return nil
}

// biAttach implements attach(job): takes over the local terminal and
// streams raw bytes directly to/from a &pty job's own pty — the
// "no ssh needed" client for pty jobs (see job.Job.SetPty's own doc
// comment), local or, via @host{}, remote, since jobPtyFilesFor's
// files are already correctly rooted at whichever host built the job
// record regardless of where attach() itself is called from. The "~."
// sequence detaches (see detachHelp); the job keeps running and the same
// record can be attached again. Inside the TUI it takes over the whole
// screen (see runAttached); with no handler registered there it's a
// clear error, not a silent no-op or a corrupted terminal.
func biAttach(env *Env, args []value.Value) (value.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("attach: expected 1 argument (a job), got %d", len(args))
	}
	var rec *value.Record
	switch v := args[0].(type) {
	case *value.Record:
		rec = v
	case value.Path:
		// A job's directory: /jobs/3 here, or /n/srv/jobs/3 on a host.
		// What gets a session back after the record that started it is
		// gone — a restarted 9sh, or another 9mux pane.
		r, err := jobRecordAtPath(env, v)
		if err != nil {
			return nil, fmt.Errorf("attach: %s: %w", v, err)
		}
		rec = r
	default:
		return nil, fmt.Errorf("attach: expected a job record or a job's directory (e.g. /n/host/jobs/3), got %s", args[0].Kind())
	}
	files, err := jobPtyFilesFor(rec, true)
	if err != nil {
		return nil, err
	}
	if err := runAttached(env, files, true, func() {}); err != nil {
		return nil, fmt.Errorf("attach: %w", err)
	}
	return value.Null{}, nil
}

// jobRecordAtPath builds the live record for the job directory at path
// (e.g. /jobs/3 or /n/host/jobs/3), the same record & returned when the
// job was started.
func jobRecordAtPath(env *Env, path value.Path) (*value.Record, error) {
	namespace := env.Namespace()
	if namespace == nil {
		return nil, fmt.Errorf("no namespace attached")
	}
	ctx := context.Background()
	root, err := namespace.Attach(ctx, "9sh", "")
	if err != nil {
		return nil, err
	}
	var parts []string
	for _, p := range strings.Split(string(path), "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	base, err := walkAll(ctx, root, parts)
	if err != nil {
		return nil, err
	}
	// Must look like a job directory: its status file is what every
	// job has and nothing else under a job root does.
	st, err := base.Walk(ctx, "status")
	if err != nil {
		return nil, fmt.Errorf("not a job directory (no status file)")
	}
	st.Close()
	return buildJobRecord(ctx, base)
}
