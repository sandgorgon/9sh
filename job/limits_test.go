package job

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

// pattern is the byte a test stream holds at absolute offset i, so a
// read can check it got the right bytes, not just the right count.
func pattern(i int64) byte { return byte('a' + i%26) }

func fill(b *growBuf, from, n int64) {
	p := make([]byte, n)
	for i := range p {
		p[i] = pattern(from + int64(i))
	}
	b.Write(p)
}

func TestGrowBufLimitKeepsTheTailWithAbsoluteOffsets(t *testing.T) {
	b := newGrowBuf()
	const limit = 8192
	b.setLimit(limit)
	fill(b, 0, 30000)

	start := b.Start()
	if start == 0 {
		t.Fatal("nothing dropped from 30000 bytes with an 8192 limit")
	}
	if kept := 30000 - start; kept < limit || kept > limit+int64(limitSlack(limit)) {
		t.Fatalf("kept %d bytes, want between %d and %d", kept, limit, limit+limitSlack(limit))
	}

	var de *DroppedError
	if _, err := b.Read(context.Background(), 0, make([]byte, 10)); !errors.As(err, &de) || de.Start != start {
		t.Fatalf("read at a dropped offset: err %v, want DroppedError{Start: %d}", err, start)
	}
	p := make([]byte, 100)
	n, err := b.Read(context.Background(), start+5, p)
	if err != nil {
		t.Fatalf("read at a kept offset: %v", err)
	}
	for i := 0; i < n; i++ {
		if p[i] != pattern(start+5+int64(i)) {
			t.Fatalf("byte at offset %d = %q, want %q", start+5+int64(i), p[i], pattern(start+5+int64(i)))
		}
	}
}

func TestGrowBufWithoutLimitKeepsEverything(t *testing.T) {
	b := newGrowBuf()
	fill(b, 0, 300000)
	if b.Start() != 0 {
		t.Fatalf("Start = %d with no limit, want 0", b.Start())
	}
	if n, err := b.Read(context.Background(), 0, make([]byte, 10)); err != nil || n != 10 {
		t.Fatalf("read at 0: n=%d err=%v", n, err)
	}
}

func TestGrowBufSetLimitTrimsAtOnce(t *testing.T) {
	b := newGrowBuf()
	fill(b, 0, 50000)
	b.setLimit(10000)
	if got := b.Start(); got != 40000 {
		t.Fatalf("Start after setLimit(10000) on 50000 bytes = %d, want exactly 40000", got)
	}
}

// A reader waiting at the end, overtaken by a burst bigger than the
// limit, learns it fell behind instead of reading the wrong bytes.
func TestGrowBufWaitingReaderOvertaken(t *testing.T) {
	b := newGrowBuf()
	b.setLimit(8192)
	fill(b, 0, 100)
	errc := make(chan error, 1)
	go func() {
		_, err := b.Read(context.Background(), 100, make([]byte, 10))
		errc <- err
	}()
	time.Sleep(20 * time.Millisecond)
	fill(b, 100, 20000) // one write, trimmed before the reader wakes
	select {
	case err := <-errc:
		var de *DroppedError
		if !errors.As(err, &de) {
			t.Fatalf("overtaken reader got %v, want a DroppedError", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reader never woke")
	}
}

func finishInproc(t *testing.T, mgr *Manager) *Job {
	t.Helper()
	j := mgr.AllocInproc(func(context.Context, io.Reader, io.Writer, io.Writer) error { return nil })
	if err := j.Ctl("start"); err != nil {
		t.Fatalf("start: %v", err)
	}
	j.closeStdin()
	if _, err := j.WaitFor(withTimeout(t)); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	return j
}

func listedIDs(mgr *Manager) []int {
	var out []int
	for _, j := range mgr.List() {
		out = append(out, j.ID)
	}
	return out
}

func TestFinishedJobsPrunedPastLimitAfterGrace(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(DefaultPtyOutputLimit, 2)
	var jobs []*Job
	for range 5 {
		jobs = append(jobs, finishInproc(t, mgr))
	}
	// All finished just now: inside the grace period, nothing goes.
	if got := len(mgr.List()); got != 5 {
		t.Fatalf("%d jobs listed right after finishing, want all 5 (grace period)", got)
	}

	skipPastGrace(mgr)
	mgr.pruneFinished()
	got := listedIDs(mgr)
	if len(got) != 2 || got[0] != jobs[3].ID || got[1] != jobs[4].ID {
		t.Fatalf("listed %v after pruning, want the 2 newest [%d %d]", got, jobs[3].ID, jobs[4].ID)
	}
	// A pruned job's own handle still works.
	if st := jobs[0].Status(); st.State != StateDone {
		t.Fatalf("pruned job's status = %v, want done", st.State)
	}
	if _, ok := mgr.Get(jobs[0].ID); ok {
		t.Fatal("pruned job still reachable by ID")
	}
}

func TestFinishedJobsLimitZeroKeepsAll(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(DefaultPtyOutputLimit, 0)
	for range 4 {
		finishInproc(t, mgr)
	}
	skipPastGrace(mgr)
	mgr.pruneFinished()
	if got := len(mgr.List()); got != 4 {
		t.Fatalf("%d jobs listed with no limit, want 4", got)
	}
}

// Running and pending jobs are never pruned, however many there are.
func TestPruneLeavesUnfinishedJobs(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(DefaultPtyOutputLimit, 1)
	pending := mgr.AllocSubprocess()
	for range 3 {
		finishInproc(t, mgr)
	}
	skipPastGrace(mgr)
	mgr.pruneFinished()
	if _, ok := mgr.Get(pending.ID); !ok {
		t.Fatal("a pending job was pruned")
	}
	if got := len(mgr.List()); got != 2 {
		t.Fatalf("listed %v, want the pending job plus 1 finished", listedIDs(mgr))
	}
}

// startNoisyJob runs a job that prints n bytes and then waits for a line
// on stdin, so it's still running when the test looks at it.
func startNoisyJob(t *testing.T, mgr *Manager, usePty bool, n int) *Job {
	t.Helper()
	if _, err := exec.LookPath("head"); err != nil {
		t.Skip("head not on PATH")
	}
	j := mgr.AllocSubprocess()
	script := "head -c " + strconv.Itoa(n) + " /dev/zero | tr '\\0' x; read line"
	if err := j.SetArgv([]string{"sh", "-c", script}); err != nil {
		t.Fatalf("SetArgv: %v", err)
	}
	if usePty {
		if err := j.Ctl("pty"); err != nil {
			t.Fatalf("ctl pty: %v", err)
		}
	}
	if err := j.Ctl("start"); err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && bufEnd(j.stdout) < int64(n) {
		time.Sleep(10 * time.Millisecond)
	}
	return j
}

func TestPtyJobOutputIsCappedPlainJobIsNot(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(8192, 0)

	ptyJob := startNoisyJob(t, mgr, true, 100000)
	defer ptyJob.Ctl("kill")
	if st := ptyJob.Status(); st.OutputStart == 0 {
		t.Fatal("pty job printed 100000 bytes with an 8192 limit but dropped nothing")
	}

	plain := startNoisyJob(t, mgr, false, 100000)
	defer plain.Ctl("kill")
	if st := plain.Status(); st.OutputStart != 0 {
		t.Fatalf("plain job dropped output (output_start %d); plain jobs must keep all of it", st.OutputStart)
	}
}

func TestSetLimitsReachesARunningPtyJob(t *testing.T) {
	mgr := NewManager()
	mgr.SetLimits(0, 0) // no limit while it prints
	j := startNoisyJob(t, mgr, true, 50000)
	defer j.Ctl("kill")
	if j.Status().OutputStart != 0 {
		t.Fatal("dropped output with no limit set")
	}
	mgr.SetLimits(10000, 0)
	if got := j.Status().OutputStart; got == 0 {
		t.Fatal("lowering the limit didn't trim the running pty job")
	}
}

// bufEnd is the offset just past the newest byte b holds.
func bufEnd(b *growBuf) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.base + int64(len(b.data))
}

// skipPastGrace makes every finished job look older than finishedGrace.
// Under mgr.mu: a job that just finished may still be pruning.
func skipPastGrace(mgr *Manager) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	mgr.now = func() time.Time { return time.Now().Add(2 * finishedGrace) }
}
