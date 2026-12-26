//go:build linux || darwin || windows

package nodes

import (
	"net/http"
	"sync"
	"time"
)

const fileWorkRests = 30 * time.Second

type fileWork struct {
	mu    sync.Mutex
	open  int
	last  time.Time
	clock func() time.Time
}

func (f *fileWork) now() time.Time {
	if f.clock != nil {
		return f.clock()
	}
	return time.Now()
}

func (f *fileWork) watch(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		f.note(1)
		defer f.note(-1)
		next.ServeHTTP(w, r)
	})
}

func (f *fileWork) note(change int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open += change
	f.last = f.now()
}

func (f *fileWork) busy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open > 0 || !f.last.IsZero() && f.now().Sub(f.last) < fileWorkRests
}

func (b *activityBoard) watchFiles(next http.Handler) http.Handler {
	if b == nil {
		return next
	}
	return b.files.watch(next)
}

func (b *activityBoard) busy() bool { return b.files.busy() || len(b.running()) > 0 }
