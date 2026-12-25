package nodefolders

import (
	"sync"
	"time"
)

const readMemory = 5 * time.Minute

type readKey struct{ folder, path string }

type begunReads struct {
	mu   sync.Mutex
	last map[readKey]time.Time
	now  func() time.Time
}

func newBegunReads() *begunReads {
	return &begunReads{last: map[readKey]time.Time{}, now: time.Now}
}

func (b *begunReads) served(folder, path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	for key, at := range b.last {
		if now.Sub(at) > readMemory {
			delete(b.last, key)
		}
	}
	b.last[readKey{folder, path}] = now
}

func (b *begunReads) continues(folder, path string, offset int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	at, ok := b.last[readKey{folder, path}]
	return ok && offset > 0 && b.now().Sub(at) <= readMemory
}
