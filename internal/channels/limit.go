// limit.go — the two in-memory, per-process limiters the inbound gatekeeper uses
// (Messaging epic, task 2). Both are keyed by "connectionID\x00platformUserID", take an injectable
// clock for tests, and prune expired entries when they grow past 4096 keys. State resets on a
// restart, which only ever errs toward one extra generic reply — acceptable for a single-plane
// process.
package channels

import (
	"sync"
	"time"
)

// pruneOver is the key count past which a limiter prunes expired entries.
const pruneOver = 4096

// FailureWindow records failed pairing attempts: at most Max failures per key per Window. The
// window starts at the FIRST failure inside it (a rolling window anchored by first failure).
type FailureWindow struct {
	Max    int
	Window time.Duration
	// Now is injectable for tests; zero means time.Now.
	Now func() time.Time

	mu sync.Mutex
	m  map[string]*failureWindowEntry
}

type failureWindowEntry struct {
	start time.Time
	count int
}

func (f *FailureWindow) clock() func() time.Time {
	if f.Now != nil {
		return f.Now
	}
	return time.Now
}

// Blocked reports whether the key has reached Max failures inside an open window.
func (f *FailureWindow) Blocked(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.countLocked(key) >= f.Max
}

// Fail records one failure and returns the key's failure count inside the current window.
func (f *FailureWindow) Fail(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock()()
	if f.m == nil {
		f.m = map[string]*failureWindowEntry{}
	}
	e, ok := f.m[key]
	if !ok || !now.Before(e.start.Add(f.Window)) {
		e = &failureWindowEntry{start: now, count: 1}
		f.m[key] = e
	} else {
		e.count++
	}
	if len(f.m) > pruneOver {
		f.pruneLocked(now)
	}
	return e.count
}

// Reset clears a key (a successful pairing resets the window).
func (f *FailureWindow) Reset(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.m, key)
}

func (f *FailureWindow) countLocked(key string) int {
	e, ok := f.m[key]
	if !ok {
		return 0
	}
	if !f.clock()().Before(e.start.Add(f.Window)) {
		return 0
	}
	return e.count
}

func (f *FailureWindow) pruneLocked(now time.Time) {
	for k, e := range f.m {
		if !now.Before(e.start.Add(f.Window)) {
			delete(f.m, k)
		}
	}
}

// OncePer allows an action at most once per key per Period (the gatekeeper's 24h-once reply).
type OncePer struct {
	// Period is the window; zero means never allow.
	Period time.Duration
	// Now is injectable for tests; zero means time.Now.
	Now func() time.Time

	mu sync.Mutex
	m  map[string]time.Time
}

// Allow reports whether the action is permitted now, recording it when it is.
func (o *OncePer) Allow(key string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	if o.Period <= 0 {
		return false
	}
	if o.m == nil {
		o.m = map[string]time.Time{}
	}
	if last, ok := o.m[key]; ok && now.Sub(last) < o.Period {
		return false
	}
	o.m[key] = now
	if len(o.m) > pruneOver {
		for k, last := range o.m {
			if now.Sub(last) >= o.Period {
				delete(o.m, k)
			}
		}
	}
	return true
}
