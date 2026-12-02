package orchicon

import (
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// streamidle.go — the transport-side idle-read watchdog for provider streams.

const defaultStreamIdleTimeout = 5 * time.Minute

// ErrStreamIdle is the typed error surfaced when the stream body stays
// silent past the idle budget (from construction, and per chunk afterwards).
var ErrStreamIdle = errors.New("orchicon: stream idle timeout (no bytes from the provider within the idle budget)")

// streamIdleTimeout reads ORCHICON_STREAM_IDLE_TIMEOUT (Go duration).
// Invalid values fall back to the default; "0" disables.
func streamIdleTimeout() time.Duration {
	if v := os.Getenv("ORCHICON_STREAM_IDLE_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return defaultStreamIdleTimeout
}

// idleWatchBody wraps a stream body: every delivered chunk re-arms an idle timer that aborts the
// connection on silence.
type idleWatchBody struct {
	rc   io.ReadCloser
	idle time.Duration
	ch   chan idleRead
	errc chan error

	// pend holds the unconsumed remainder of a pumped chunk when the consumer's buffer is smaller than
	// the chunk (short reads are legal io.Reader semantics.
	pend []byte

	fireOnce sync.Once
	fired    chan struct{} // closed exactly once when the watchdog trips
	gen      atomic.Uint64 // bumped per chunk delivery; timer owners check it

	pumpDone chan struct{} // closed when the pump goroutine exits
	stopOnce sync.Once
	stopped  chan struct{} // closed by Close/teardown
}

type idleRead struct {
	buf []byte
}

// newIdleWatchBody arms the watchdog when idle > 0; idle == 0 returns the
// body unchanged (watchdog disabled). The timer is armed HERE, before any byte
// arrives, so an upstream that sends 200 OK headers and then goes silent (which
// already satisfies ResponseHeaderTimeout) aborts with ErrStreamIdle instead of
// hanging until the stall monitor fires.
func newIdleWatchBody(rc io.ReadCloser, idle time.Duration) io.ReadCloser {
	if idle <= 0 {
		return rc
	}
	w := &idleWatchBody{
		rc:   rc,
		idle: idle,
		// UNBUFFERED handoff: the pump can only be one read ahead of the consumer, so a terminal body error
		// (io.EOF) is only queued AFTER the previous chunk was received.
		ch:       make(chan idleRead),
		errc:     make(chan error, 1),
		fired:    make(chan struct{}),
		pumpDone: make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	// Prime the watchdog for the pre-first-byte window: headers are already received, so the connect and
	// ResponseHeaderTimeout guards no longer cover a silent upstream. arm() bumps gen to 1, so the first
	// chunk's arm() in Read (gen 2) supersedes this timer and per-chunk semantics are unchanged.
	w.arm()
	go w.pump()
	return w
}

// pump performs the blocking reads off-body; each chunk or terminal error is handed to the single
// consumer.
func (w *idleWatchBody) pump() {
	defer close(w.pumpDone)
	buf := make([]byte, 64*1024)
	for {
		n, err := w.rc.Read(buf)
		select {
		case <-w.stopped:
			return
		default:
		}
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			select {
			case w.ch <- idleRead{buf: chunk}:
			case <-w.stopped:
				return
			}
		}
		if err != nil {
			select {
			case w.errc <- err:
			case <-w.stopped:
			}
			return
		}
	}
}

// arm schedules the idle fire for the current generation.
func (w *idleWatchBody) arm() {
	gen := w.gen.Add(1)
	time.AfterFunc(w.idle, func() {
		if w.gen.Load() == gen {
			w.fire()
		}
	})
}

// fire is the watchdog callback: tear the body down (unblocking the pump)
// and signal the fired channel exactly once.
func (w *idleWatchBody) fire() {
	w.fireOnce.Do(func() {
		close(w.fired)
		_ = w.rc.Close()
	})
}

// Read yields one pumped chunk, re-arming the idle timer per delivery.
func (w *idleWatchBody) Read(p []byte) (int, error) {
	if len(w.pend) > 0 {
		// Leftover from a previous short read: drain it first (no new chunk delivery, no re-arm — the timer
		// for the original chunk still governs).
		n := copy(p, w.pend)
		w.pend = w.pend[n:]
		return n, nil
	}
	select {
	case r := <-w.ch:
		w.arm()
		n := copy(p, r.buf)
		if n < len(r.buf) {
			w.pend = r.buf[n:] // short read: keep the tail for the next call
		}
		return n, nil
	case err := <-w.errc:
		// The watchdog's fire CLOSES the body, which makes the pump's in-flight Read return an error — so
		// when both are ready, the idle signal is the root cause and must win over the raw close-induced.
		select {
		case <-w.fired:
			return 0, ErrStreamIdle
		default:
		}
		return 0, err // io.EOF passes through unchanged
	case <-w.fired:
		return 0, ErrStreamIdle
	case <-w.stopped:
		return 0, io.ErrClosedPipe
	}
}

// stop tears down the pump and the body (Close/terminal path).
func (w *idleWatchBody) stop() {
	w.stopOnce.Do(func() {
		close(w.stopped)
		w.gen.Add(1) // invalidate any outstanding timer
		_ = w.rc.Close()
	})
}

// Close stops the watchdog and closes the underlying body.
func (w *idleWatchBody) Close() error {
	w.stop()
	<-w.pumpDone
	return nil
}
