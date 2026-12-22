package snapshot

import (
	"sync"

	"github.com/google/uuid"
)

// subscribers wakes streams when what they serve may have changed. A wake-up
// carries nothing: the woken stream looks up its key again, which both
// checks the key is still valid and gets the latest snapshot. Each channel
// holds at most one pending wake-up, so a slow stream never blocks a writer
// and never falls more than one look-up behind.
type subscribers struct {
	mu    sync.Mutex
	byEnv map[uuid.UUID]map[chan struct{}]struct{}
}

// Subscribe returns a channel that receives a wake-up whenever the
// environment's snapshot is replaced or the SDK keys are reloaded. Call
// cancel when done.
func (s *Store) Subscribe(env uuid.UUID) (wake <-chan struct{}, cancel func()) {
	ch := make(chan struct{}, 1)
	s.subs.mu.Lock()
	defer s.subs.mu.Unlock()
	if s.subs.byEnv == nil {
		s.subs.byEnv = map[uuid.UUID]map[chan struct{}]struct{}{}
	}
	if s.subs.byEnv[env] == nil {
		s.subs.byEnv[env] = map[chan struct{}]struct{}{}
	}
	s.subs.byEnv[env][ch] = struct{}{}
	return ch, func() {
		s.subs.mu.Lock()
		defer s.subs.mu.Unlock()
		delete(s.subs.byEnv[env], ch)
		if len(s.subs.byEnv[env]) == 0 {
			delete(s.subs.byEnv, env)
		}
	}
}

// Subscribers returns the number of open subscriptions.
func (s *Store) Subscribers() int {
	s.subs.mu.Lock()
	defer s.subs.mu.Unlock()
	n := 0
	for _, chs := range s.subs.byEnv {
		n += len(chs)
	}
	return n
}

// wake wakes the subscribers of the given environments, or of every
// environment if envs is nil.
func (s *Store) wake(envs []uuid.UUID) {
	s.subs.mu.Lock()
	defer s.subs.mu.Unlock()
	send := func(chs map[chan struct{}]struct{}) {
		for ch := range chs {
			select {
			case ch <- struct{}{}:
			default: // already has a wake-up pending
			}
		}
	}
	if envs == nil {
		for _, chs := range s.subs.byEnv {
			send(chs)
		}
		return
	}
	for _, id := range envs {
		send(s.subs.byEnv[id])
	}
}
