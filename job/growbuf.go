package job

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// growBuf is an append-only byte buffer with blocking, offset-based reads:
// a Read past the current length blocks until more data is written or the
// buffer is closed, at which point it returns io.EOF. This is what gives
// stdout/stderr/events multiple independent readers at their own offset,
// each seeing a live tail, for free — a grown-buffer-plus-offset-Read is
// exactly the shape server.File.Read already wants.
//
// A short (non-empty) read with a nil error is intentional here, not a
// bug: server.File.Read's contract (see p9/server's doc comment) is
// io.ReaderAt-like, and per io.ReaderAt's actual contract a conforming
// implementation blocks for *all* of len(p) or an error — which doesn't
// fit an indefinitely-growing live stream. Consumers must read this kind
// of file with the client's plain Read (or io.Copy through it), not
// ReadAt, exactly as the two client methods are meant to be used
// differently.
//
// With a limit (setLimit, > 0) it keeps only the most recent output:
// once it holds more than the limit plus some slack (limitSlack), the
// oldest bytes are dropped. Offsets stay absolute — base counts the
// dropped bytes, so data holds [base, base+len(data)) — and a read at
// an offset that was dropped fails with *DroppedError instead of
// returning the wrong bytes. Only a pty job's stdout gets a limit (see
// Job.startSubprocessPty): a terminal session only ever needs its
// recent screen, while a plain job's output is data that must arrive
// whole.
type growBuf struct {
	mu     sync.Mutex
	cond   *sync.Cond
	data   []byte
	base   int64 // bytes dropped from the front so far
	limit  int   // 0: keep everything
	closed bool
}

// DroppedError is a read at an offset whose bytes a limited buffer
// already dropped. Start is where the kept output now begins.
type DroppedError struct{ Start int64 }

func (e *DroppedError) Error() string {
	return fmt.Sprintf("output before byte %d was dropped (pty_output_limit); it now starts there", e.Start)
}

// limitSlack is how far past its limit a buffer may grow before the
// oldest bytes are dropped: trimming on every write would move the whole
// buffer for each keystroke echo. So a limited buffer holds between
// limit and limit+limitSlack(limit) bytes.
func limitSlack(limit int) int {
	return max(limit/4, 4096)
}

// setLimit sets (or, with 0, removes) the limit, trimming at once if the
// buffer is already over it.
func (b *growBuf) setLimit(limit int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limit = max(limit, 0)
	b.trimLocked(true)
}

// trimLocked drops the oldest bytes down to the limit, when over it by
// more than the slack (or at all, with now). Copies into a fresh slice
// so the dropped bytes are really freed.
func (b *growBuf) trimLocked(now bool) {
	if b.limit == 0 || len(b.data) <= b.limit {
		return
	}
	if !now && len(b.data) <= b.limit+limitSlack(b.limit) {
		return
	}
	drop := len(b.data) - b.limit
	kept := make([]byte, b.limit, b.limit+limitSlack(b.limit))
	copy(kept, b.data[drop:])
	b.data = kept
	b.base += int64(drop)
}

// Start is the offset of the oldest byte still kept: 0 unless a limit
// has dropped some.
func (b *growBuf) Start() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.base
}

func newGrowBuf() *growBuf {
	b := &growBuf{}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *growBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, io.ErrClosedPipe
	}
	b.data = append(b.data, p...)
	b.trimLocked(false)
	b.cond.Broadcast()
	return len(p), nil
}

func (b *growBuf) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	b.cond.Broadcast()
}

// Read blocks until offset < len(data) or the buffer is closed, then
// returns whatever's available from offset (possibly less than len(p)).
// It honors ctx cancellation (a Tflush arrives as ctx.Done()) by racing a
// watcher goroutine against the blocking cond.Wait.
func (b *growBuf) Read(ctx context.Context, offset int64, p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for {
		// Checked on every pass: a burst of output can trim past a
		// reader's offset while it waits.
		if offset < b.base {
			return 0, &DroppedError{Start: b.base}
		}
		if offset < b.base+int64(len(b.data)) {
			break
		}
		if b.closed {
			return 0, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		woken := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				b.cond.Broadcast()
			case <-woken:
			}
		}()
		b.cond.Wait()
		close(woken)
	}
	return copy(p, b.data[offset-b.base:]), nil
}
