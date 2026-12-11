package job

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	p9 "github.com/sandgorgon/9p"
)

// captured starts a shell command in capture mode and opens its two
// capture files the way a pipe does.
func captured(t *testing.T, mgr *Manager, script string) (j *Job, stdout, stderr *captureFile) {
	t.Helper()
	j = mgr.AllocSubprocess()
	if err := j.SetArgv([]string{"sh", "-c", script}); err != nil {
		t.Fatal(err)
	}
	if err := j.Ctl("capture"); err != nil {
		t.Fatal(err)
	}
	stdout = &captureFile{job: j}
	stderr = &captureFile{job: j, stderr: true}
	for _, f := range []*captureFile{stdout, stderr} {
		if err := f.Open(context.Background(), p9.OREAD); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.Ctl("start"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Ctl("kill") })
	return j, stdout, stderr
}

func readCapture(f *captureFile, pause time.Duration) (string, error) {
	var out strings.Builder
	buf := make([]byte, 64<<10)
	for {
		n, err := f.Read(context.Background(), int64(out.Len()), buf)
		out.Write(buf[:n])
		if err == io.EOF {
			return out.String(), nil
		}
		if err != nil {
			return out.String(), err
		}
		time.Sleep(pause)
	}
}

func waitEnd(t *testing.T, j *Job) Status {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := j.WaitFor(ctx); err != nil {
		t.Fatalf("job didn't end: %v", err)
	}
	return j.Status()
}

const big = 5 << 20 // several capture windows

// A reader slower than the command gets all of it, though /jobs keeps
// only the recent part.
func TestCaptureLosesNothing(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(8192, 0)
	j, stdout, stderr := captured(t, mgr, "head -c 5242880 /dev/zero; head -c 5242880 /dev/zero >&2; echo end")
	errDone := make(chan int)
	go func() {
		s, _ := readCapture(stderr, time.Millisecond)
		errDone <- len(s)
	}()
	out, err := readCapture(stdout, time.Millisecond)
	if err != nil || len(out) != big+4 || !strings.HasSuffix(out, "end\n") {
		t.Fatalf("read %d bytes, err %v, want %d ending in end", len(out), err, big+4)
	}
	if n := <-errDone; n != big {
		t.Fatalf("read %d bytes of stderr, want %d", n, big)
	}
	if st := waitEnd(t, j); st.State != StateDone || st.OutputStart == 0 {
		t.Fatalf("status %+v, want done with its older output dropped", st)
	}
}

// Nobody reading means the command waits, not that its output piles up.
func TestCaptureHoldsABoundedAmount(t *testing.T) {
	j, stdout, _ := captured(t, NewManager(), "yes")
	time.Sleep(300 * time.Millisecond)
	stdout.opened.mu.Lock()
	held := len(stdout.opened.data)
	stdout.opened.mu.Unlock()
	if held != captureWindow {
		t.Fatalf("holding %d unread bytes, want %d", held, captureWindow)
	}
	// The blocked write must not keep the job from being killed.
	if err := j.Ctl("kill"); err != nil {
		t.Fatal(err)
	}
	if st := waitEnd(t, j); st.State != StateKilled {
		t.Fatalf("state %s, want killed", st.State)
	}
}

func TestClosingACaptureStopsTheCommand(t *testing.T) {
	for name, script := range map[string]string{
		"printing":         "exec yes",
		"quiet":            "exec sleep 60",
		"leaving a child":  "sleep 20; :",
		"ignoring SIGPIPE": "trap '' PIPE; while :; do sleep 0.1; done",
	} {
		t.Run(name, func(t *testing.T) {
			j, stdout, _ := captured(t, NewManager(), script)
			time.Sleep(50 * time.Millisecond)
			stdout.Close()
			waitEnd(t, j)
		})
	}
}

// What a command printed last is still there after it ended.
func TestCaptureCanBeReadAfterTheEnd(t *testing.T) {
	j, stdout, _ := captured(t, NewManager(), "echo one; echo two")
	waitEnd(t, j)
	if out, err := readCapture(stdout, 0); err != nil || out != "one\ntwo\n" {
		t.Fatalf("%q, err %v", out, err)
	}
}

func TestCaptureRules(t *testing.T) {
	mgr := NewManager()
	j, _, _ := captured(t, mgr, "sleep 60")
	if err := (&captureFile{job: j}).Open(context.Background(), p9.OREAD); err == nil {
		t.Error("a second reader could open the capture")
	}
	if err := j.Ctl("capture"); err == nil {
		t.Error("capture was accepted after start")
	}
	if err := (&captureFile{job: mgr.AllocSubprocess()}).Open(context.Background(), p9.OREAD); err == nil {
		t.Error("the capture of a job that isn't captured could be opened")
	}
	in := mgr.AllocInproc(func(context.Context, io.Reader, io.Writer, io.Writer) error { return nil })
	if err := in.Ctl("capture"); err == nil {
		t.Error("capture was accepted for an in-process job")
	}
}

// A reader whose connection is lost counts as one that closed its file.
func TestLosingTheConnectionStopsTheCommand(t *testing.T) {
	c, mgr := dialJobFS(t)
	id, base := cloneJob(t, c, []string{"yes"})
	if err := writeCtl(t, c, base, "capture"); err != nil {
		t.Fatal(err)
	}
	f, err := c.Open(base+"/capture", p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCtl(t, c, base, "start"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Read(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	c.Close()
	j, ok := mgr.Get(id)
	if !ok {
		t.Fatal("job is gone")
	}
	waitEnd(t, j)
}

// An open stdin nobody writes to must not keep a finished job running.
func TestIdleStdinDoesNotHoldUpTheEnd(t *testing.T) {
	j := NewManager().AllocSubprocess()
	j.SetArgv([]string{"true"})
	if err := j.Ctl("start"); err != nil {
		t.Fatal(err)
	}
	waitEnd(t, j)
}

// Reading /jobs/N/stdout from its start gives the part that is kept,
// rather than an error about the part that isn't.
func TestStdoutFromItsStartAfterADrop(t *testing.T) {
	c, mgr := dialJobFS(t)
	mgr.SetLimits(8192, 0)
	id, base := cloneJob(t, c, []string{"sh", "-c", "head -c 100000 /dev/zero; echo end"})
	if err := writeCtl(t, c, base, "start"); err != nil {
		t.Fatal(err)
	}
	j, _ := mgr.Get(id)
	waitEnd(t, j)
	f, err := c.Open(base+"/stdout", p9.OREAD)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(f)
	if err != nil || !strings.HasSuffix(string(out), "end\n") || len(out) < 8192 || len(out) > 100000 {
		t.Fatalf("%d bytes, err %v, want the kept end", len(out), err)
	}
}
