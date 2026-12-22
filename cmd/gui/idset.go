package main

import "sync"

// idSet is a goroutine-safe set of mount IDs. The zero value is ready to
// use. It backs the two pieces of auto-mount state that must survive
// between network-monitor polls: which mounts the user stopped by hand
// (userStopped) and which mounts were live right before the last
// disconnect (reconnect) — see automount.go.
type idSet struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (s *idSet) add(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[string]bool{}
	}
	s.ids[id] = true
}

func (s *idSet) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
}

// addAll adds every id in ids.
func (s *idSet) addAll(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids == nil {
		s.ids = map[string]bool{}
	}
	for _, id := range ids {
		s.ids[id] = true
	}
}

// snapshot returns a copy the caller may read without holding the lock.
func (s *idSet) snapshot() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]bool, len(s.ids))
	for id := range s.ids {
		out[id] = true
	}
	return out
}
