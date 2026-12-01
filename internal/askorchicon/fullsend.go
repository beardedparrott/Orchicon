package askorchicon

// fullsend.go — FULLSEND: the operator's per-conversation waiver of the permission PROMPT.

import (
	"sync"
)

// fullsendStore records which conversations are in FULLSEND.
type fullsendStore struct {
	mu     sync.Mutex
	byConv map[string]bool
}

func newFullsendStore() *fullsendStore {
	return &fullsendStore{byConv: make(map[string]bool)}
}

// Set turns FULLSEND on or off for one conversation in the cache.
func (f *fullsendStore) Set(convID string, on bool) {
	if f == nil || convID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.byConv[convID] = on
}

// Lookup reports the cached FULLSEND value for convID and whether the cache holds an entry for it.
func (f *fullsendStore) Lookup(convID string) (on, known bool) {
	if f == nil || convID == "" {
		return false, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	on, known = f.byConv[convID]
	return on, known
}

// Enabled reports whether FULLSEND is on for convID.
func (f *fullsendStore) Enabled(convID string) bool {
	if f == nil || convID == "" {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byConv[convID]
}

// ClearConversation drops the flag for a conversation (conversation end), mirroring
// grantStore.ClearConversation.
func (f *fullsendStore) ClearConversation(convID string) {
	if f == nil || convID == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.byConv, convID)
}
