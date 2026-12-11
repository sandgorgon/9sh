package eval

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sandgorgon/9p/server"
	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/value"
)

// syncBuffer is bytes.Buffer plus a mutex: attachCopyLoop writes to its
// "out" from a background goroutine (see attach.go's own doc comment
// on why job -> out is never synchronized with the caller's return), so
// a test that also reads the buffer from its own goroutine (to poll for
// output) needs real synchronization -- a bare bytes.Buffer would be a
// genuine data race here, unlike production's real os.Stdout target.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// --- fakes: server.File stand-ins for a job's stdin and stdout ---

// recordFile records everything written to it (a job's stdin).
type recordFile struct {
	server.File
	mu  sync.Mutex
	buf bytes.Buffer
}

func (f *recordFile) Write(ctx context.Context, off int64, p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Write(p)
}

func (f *recordFile) String() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.String()
}

// scriptedOut serves data (a job's stdout), then either ends (io.EOF,
// the program exited) or, with block, waits like a live job until ctx
// is cancelled.
type scriptedOut struct {
	server.File
	data  []byte
	block bool
}

func (f *scriptedOut) Read(ctx context.Context, off int64, p []byte) (int, error) {
	if off < int64(len(f.data)) {
		return copy(p, f.data[off:]), nil
	}
	if f.block {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	return 0, io.EOF
}

func fakePtyFiles(out *scriptedOut, escapes bool) (*jobPtyFiles, *recordFile) {
	in := &recordFile{}
	return newJobPtyFiles(context.Background(), in, out, nil, escapes), in
}

// --- the "~." detach sequence ---

func TestAttachEscapeSequence(t *testing.T) {
	cases := []struct {
		name     string
		writes   []string
		escapes  bool
		want     string
		detached bool
	}{
		{"plain text passes", []string{"hello\r"}, true, "hello\r", false},
		{"~. at session start detaches", []string{"~."}, true, "", true},
		{"~. mid-line is text", []string{"ab~."}, true, "ab~.", false},
		{"~. after Enter detaches", []string{"ab\r~."}, true, "ab\r", true},
		{"~. after newline detaches", []string{"ab\n~.zz"}, true, "ab\n", true},
		{"split across writes", []string{"\r", "~", "."}, true, "\r", true},
		{"~~ sends one ~", []string{"~~x"}, true, "~x", false},
		{"~~. is ~ then text", []string{"~~."}, true, "~.", false},
		{"~ then other key sends both", []string{"~x"}, true, "~x", false},
		{"held ~ released by next write", []string{"\r~", "q"}, true, "\r~q", false},
		{"escapes off passes everything", []string{"~.", "\r~."}, false, "~.\r~.", false},
		{"Ctrl-] is an ordinary key now", []string{"\x1d"}, true, "\x1d", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files, in := fakePtyFiles(&scriptedOut{block: true}, c.escapes)
			for _, w := range c.writes {
				if _, err := files.Write([]byte(w)); err != nil {
					t.Fatalf("Write(%q): %v", w, err)
				}
				if files.Detached() {
					break
				}
			}
			if got := in.String(); got != c.want {
				t.Errorf("job received %q, want %q", got, c.want)
			}
			if files.Detached() != c.detached {
				t.Errorf("detached = %v, want %v", files.Detached(), c.detached)
			}
		})
	}
}

func TestAttachDetachEndsReadAndLaterWrites(t *testing.T) {
	files, _ := fakePtyFiles(&scriptedOut{block: true}, true)
	readErr := make(chan error, 1)
	go func() {
		_, err := files.Read(make([]byte, 16))
		readErr <- err
	}()
	time.Sleep(20 * time.Millisecond) // let the Read block on the live job
	if _, err := files.Write([]byte("~.")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	select {
	case err := <-readErr:
		if err != io.EOF {
			t.Fatalf("blocked Read after detach returned %v, want io.EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("detach didn't unblock a pending Read")
	}
	if _, err := files.Write([]byte("x")); err != errDetached {
		t.Fatalf("Write after detach = %v, want errDetached", err)
	}
}

// --- attachCopyLoop ---

// pipeSource feeds attachCopyLoop from a channel of chunks, and, like
// the real pollingStdin, gives up with io.EOF once done is closed.
func pipeSource(chunks <-chan string) stdinSource {
	return func(p []byte, done <-chan struct{}) (int, error) {
		select {
		case c, ok := <-chunks:
			if !ok {
				return 0, io.EOF
			}
			return copy(p, c), nil
		case <-done:
			return 0, io.EOF
		}
	}
}

func runCopyLoop(t *testing.T, in stdinSource, out io.Writer, files *jobPtyFiles) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		attachCopyLoop(in, out, files)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("attachCopyLoop didn't return")
	}
}

func TestAttachCopyLoopForwardsBothWaysAndDetaches(t *testing.T) {
	files, in := fakePtyFiles(&scriptedOut{data: []byte("job says hi"), block: true}, true)
	var localOut syncBuffer
	chunks := make(chan string)
	go func() {
		chunks <- "hello"
		// Detach only once the job's output has reached the screen.
		deadline := time.Now().Add(2 * time.Second)
		for localOut.String() != "job says hi" && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		chunks <- "\r~."
	}()
	runCopyLoop(t, pipeSource(chunks), &localOut, files)

	if got := localOut.String(); got != "job says hi" {
		t.Fatalf("local output = %q, want %q", got, "job says hi")
	}
	if got := in.String(); got != "hello\r" {
		t.Fatalf("job received %q, want %q", got, "hello\r")
	}
	if !files.Detached() {
		t.Fatal("loop returned without detaching")
	}
}

// The program exiting ends the session by itself: no extra keystroke
// needed (the old loop waited for one).
func TestAttachCopyLoopEndsWhenJobExits(t *testing.T) {
	files, _ := fakePtyFiles(&scriptedOut{data: []byte("bye")}, false)
	var localOut syncBuffer
	runCopyLoop(t, pipeSource(make(chan string)), &localOut, files)
	if got := localOut.String(); got != "bye" {
		t.Fatalf("local output = %q, want %q", got, "bye")
	}
	if files.Detached() {
		t.Fatal("a job that exited isn't a detach")
	}
}

// --- jobPtyFiles: end-to-end against a real &pty job ---

// attachTestJob starts a real &pty job (argv) and returns a *jobPtyFiles
// wired to its actual server.File handles -- the same in-process Walk a
// real ns.Namespace-backed kyu job record reaches under the hood
// (jobPtyFilesFor, via buildJobRecord's own opened files), just built
// directly against package job here instead of through the full kyu
// eval/namespace machinery, which this package's own tests don't set up.
func attachTestJob(t *testing.T, argv []string) *jobPtyFiles {
	t.Helper()
	mgr := job.NewManager()
	j := mgr.AllocSubprocess()
	if err := j.SetArgv(argv); err != nil {
		t.Fatalf("SetArgv: %v", err)
	}
	if err := j.Ctl("pty"); err != nil {
		t.Fatalf("ctl pty: %v", err)
	}
	if err := j.Ctl("start"); err != nil {
		t.Fatalf("start: %v", err)
	}

	// A real deadline, not context.Background() (what biAttach's own
	// production ctx would be — an attach session waits indefinitely by
	// design): growBuf.Read honors ctx cancellation, so a hung read here
	// fails this test promptly instead of blocking until the whole test
	// binary's own timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	root, err := job.New(mgr).Attach(ctx, "u", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	dir, err := root.Walk(ctx, strconv.Itoa(j.ID))
	if err != nil {
		t.Fatalf("walk job dir: %v", err)
	}
	stdin, err := dir.Walk(ctx, "stdin")
	if err != nil {
		t.Fatalf("walk stdin: %v", err)
	}
	stdout, err := dir.Walk(ctx, "stdout")
	if err != nil {
		t.Fatalf("walk stdout: %v", err)
	}
	ctl, err := dir.Walk(ctx, "ctl")
	if err != nil {
		t.Fatalf("walk ctl: %v", err)
	}
	return newJobPtyFiles(ctx, stdin, stdout, ctl, true)
}

// TestJobPtyFilesEndToEnd is attach's own version of job.TestPtyJobResize
// and job.TestPtyJobResize's kyu-level sibling (eval_test.go's
// TestBackgroundPtyResize): resize through jobPtyFiles.Resize, script
// through jobPtyFiles.Write, read through jobPtyFiles.Read -- the exact
// three operations attachCopyLoop drives, proven here against a real
// pty job rather than a fake one.
func TestJobPtyFilesEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not on PATH")
	}
	if _, err := exec.LookPath("stty"); err != nil {
		t.Skip("stty not on PATH")
	}
	files := attachTestJob(t, []string{"sh", "-c", "read x; stty size; echo got $x"})

	if err := files.Resize(40, 120); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if _, err := files.Write([]byte("hello\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	out, err := readUntilContains(t, files, "got hello", 5*time.Second)
	if err != nil {
		t.Fatalf("reading output: %v", err)
	}
	if !strings.Contains(out, "40 120") {
		t.Fatalf("output %q should contain the resized \"40 120\"", out)
	}
	if !strings.Contains(out, "got hello") {
		t.Fatalf("output %q should contain \"got hello\"", out)
	}
}

// readUntilContains reads from files until its accumulated output
// contains want or the deadline passes.
func readUntilContains(t *testing.T, files *jobPtyFiles, want string, timeout time.Duration) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	deadline := time.Now().Add(timeout)
	p := make([]byte, 256)
	for time.Now().Before(deadline) {
		n, err := files.Read(p)
		if n > 0 {
			buf.Write(p[:n])
			if strings.Contains(buf.String(), want) {
				return buf.String(), nil
			}
		}
		if err != nil {
			return buf.String(), err
		}
	}
	return buf.String(), errors.New("timed out waiting for output")
}

// --- job_output_limit / finished_jobs_limit reach the job manager ---

func TestJobLimitSettingsReachTheManager(t *testing.T) {
	env, mgr := jobsEnvWithManager(t)
	runEnv(t, `1`, env)
	if mgr.OutputLimit() != job.DefaultOutputLimit || mgr.FinishedLimit() != job.DefaultFinishedLimit {
		t.Fatalf("unset: limits %d/%d, want the defaults", mgr.OutputLimit(), mgr.FinishedLimit())
	}
	runEnv(t, `job_output_limit := 5000`, env)
	runEnv(t, `finished_jobs_limit := 0`, env)
	if mgr.OutputLimit() != 5000 || mgr.FinishedLimit() != 0 {
		t.Fatalf("after setting: limits %d/%d, want 5000/0", mgr.OutputLimit(), mgr.FinishedLimit())
	}
	// A bad value falls back to the default instead of breaking anything.
	runEnv(t, `job_output_limit := "big"`, env)
	runEnv(t, `finished_jobs_limit := -3`, env)
	if mgr.OutputLimit() != job.DefaultOutputLimit || mgr.FinishedLimit() != job.DefaultFinishedLimit {
		t.Fatalf("bad values: limits %d/%d, want the defaults", mgr.OutputLimit(), mgr.FinishedLimit())
	}
}

// A command that ends without reading all its input must not hang the
// prompt, and its output still counts.
func TestCommandEndingBeforeItsInputIsRead(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	env.Define("big", value.Bytes(bytes.Repeat([]byte("x"), 3<<20)))
	done := make(chan value.Value, 1)
	go func() { done <- runEnv(t, `big | %sh "-c" "echo done"`, env) }()
	select {
	case got := <-done:
		if b, ok := got.(value.Bytes); !ok || string(b) != "done\n" {
			t.Errorf("got %v, want the command's output", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("hung")
	}
}

// --- attach after output was dropped ---

// droppingOut is a pty job's stdout after job_output_limit dropped
// everything before start: reads below it fail, as growBuf's do.
type droppingOut struct {
	server.File
	start int64
	data  string // the bytes from start on
}

func (f *droppingOut) Read(ctx context.Context, off int64, p []byte) (int, error) {
	if off < f.start {
		return 0, &job.DroppedError{Start: f.start}
	}
	if i := off - f.start; i < int64(len(f.data)) {
		return copy(p, f.data[i:]), nil
	}
	return 0, io.EOF
}

type statusFile struct {
	server.File
	json string
}

func (f *statusFile) Read(ctx context.Context, off int64, p []byte) (int, error) {
	if off >= int64(len(f.json)) {
		return 0, io.EOF
	}
	return copy(p, f.json[off:]), nil
}

// A reader that fell behind skips to the oldest kept byte instead of
// ending the session.
func TestAttachSkipsAheadPastDroppedOutput(t *testing.T) {
	files := newJobPtyFiles(context.Background(), &recordFile{}, &droppingOut{start: 5000, data: "kept tail"}, nil, false)
	files.status = &statusFile{json: `{"id":1,"state":"running","output_start":5000}`}
	out, err := io.ReadAll(files)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(out) != "kept tail" {
		t.Fatalf("read %q, want the kept tail", out)
	}
}

// With no status to say where output starts, a dropped read is an error,
// not a silent loop.
func TestAttachDroppedWithoutStatusIsAnError(t *testing.T) {
	files := newJobPtyFiles(context.Background(), &recordFile{}, &droppingOut{start: 5000, data: "x"}, nil, false)
	if _, err := io.ReadAll(files); err == nil {
		t.Fatal("expected an error")
	}
}

// End to end through a real job record: a &pty job that printed past
// its limit is attached from the oldest kept byte, and the program is
// asked to redraw.
func TestAttachRecordStartsAtOutputStartAndAsksForRedraw(t *testing.T) {
	skipUnlessOnPath(t, "sh")
	skipUnlessOnPath(t, "head")
	env, mgr := jobsEnvWithManager(t)
	runEnv(t, `job_output_limit := 8192`, env)
	v := runEnv(t, `%sh "-c" "n=0; trap 'n=$((n+1)); echo winch-$n' WINCH; head -c 60000 /dev/zero | tr '\\0' x; echo; echo tail-end; while true; do sleep 0.05; done" &pty`, env)
	rec := v.(*value.Record)
	t.Cleanup(func() {
		for _, j := range mgr.List() {
			j.Ctl("kill")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	var start int64
	for time.Now().Before(deadline) {
		if j := mgr.List(); len(j) == 1 {
			if st := j[0].Status(); st.OutputStart > 0 {
				start = st.OutputStart
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if start == 0 {
		t.Fatal("the job never dropped output past its 8192-byte limit")
	}
	// Give the job its size now, so attaching doesn't change it: the
	// kernel's own SIGWINCH (winch-1, from this resize) must not be what
	// the test sees, only attach's explicit redraw request (winch-2).
	if err := mgr.List()[0].Ctl("resize 24 80"); err != nil {
		t.Fatalf("resize: %v", err)
	}
	time.Sleep(300 * time.Millisecond) // let "tail-end" and winch-1 land

	files, err := jobPtyFilesFor(rec, true)
	if err != nil {
		t.Fatalf("jobPtyFilesFor: %v", err)
	}
	defer files.Close()
	if files.stdoutOff < start {
		t.Fatalf("attach starts at %d, before the oldest kept byte %d", files.stdoutOff, start)
	}
	if err := files.Resize(24, 80); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Reads block while the job is quiet; closing the view after the
	// deadline makes them end, so a missing redraw fails instead of hanging.
	timer := time.AfterFunc(5*time.Second, func() { files.Close() })
	defer timer.Stop()
	out, err := readUntilContains(t, files, "winch-2", 5*time.Second)
	if err != nil {
		t.Fatalf("no redraw request reached the program: %v (output ends %q)", err, out[max(0, len(out)-80):])
	}
	if !strings.Contains(out, "tail-end") {
		t.Fatalf("kept tail %q should include the latest output", out)
	}
}
