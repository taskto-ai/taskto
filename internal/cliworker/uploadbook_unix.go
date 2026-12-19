//go:build unix

package cliworker

import (
	"errors"
	"os"
	"sync"
	"time"
)

func (s UploadSpec) check(max int64) error {
	switch {
	case checkFilePath(s.Path) != nil:
		return badRequest{errors.New("invalid path")}
	case !validSHA256(s.SHA256) || s.Size < 0:
		return badRequest{errors.New("invalid upload")}
	case s.Size > max:
		return ErrFilesLimit
	}
	return nil
}

type upload struct {
	id           string
	conversation int64
	spec         UploadSpec
	touched      time.Time
	ready        bool
	busy         bool
	doomed       bool
}

type finishedUpload struct {
	conversation int64
	state        FileState
	info         os.FileInfo
}

type uploadBook struct {
	uploadFences
	mu         sync.Mutex
	stageMu    sync.Mutex
	maxUpload  int64
	maxStaging int64
	reserved   int64
	open       map[string]*upload
	finished   map[string]finishedUpload
	order      []string
}

func newUploadBook(m NodeMode) *uploadBook {
	b := &uploadBook{maxUpload: m.MaxUpload, maxStaging: m.MaxStaging, open: map[string]*upload{}, finished: map[string]finishedUpload{}}
	if b.maxUpload <= 0 {
		b.maxUpload = DefaultMaxUpload
	}
	if b.maxStaging <= 0 {
		b.maxStaging = DefaultMaxStaging
	}
	return b
}

func (b *uploadBook) begin(id string, conversation int64, spec UploadSpec, now time.Time) (*upload, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, u := range b.open {
		if u.conversation == conversation && u.spec == spec && !u.doomed {
			if !u.ready || u.busy {
				return nil, false, ErrBusy
			}
			return u, true, nil
		}
	}
	if len(b.open) >= MaxOpenUploads || b.reserved+spec.Size > b.maxStaging {
		return nil, false, ErrUploadFull
	}
	u := &upload{id: id, conversation: conversation, spec: spec, touched: now}
	b.open[id] = u
	b.reserved += spec.Size
	return u, false, nil
}

func (b *uploadBook) adopt(id string, conversation int64, spec UploadSpec, touched time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.open) >= MaxOpenUploads || b.reserved+spec.Size > b.maxStaging {
		return false
	}
	b.open[id] = &upload{id: id, conversation: conversation, spec: spec, touched: touched, ready: true}
	b.reserved += spec.Size
	return true
}

func (b *uploadBook) ready(u *upload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u.ready = true
}

func (b *uploadBook) drop(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if u, ok := b.open[id]; ok {
		b.reserved -= u.spec.Size
		delete(b.open, id)
	}
}

func (b *uploadBook) claim(conversation int64, id string, now time.Time) (*upload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, ok := b.open[id]
	if !ok || !u.ready || u.doomed || u.conversation != conversation {
		return nil, ErrUploadMissing
	}
	if u.busy {
		return nil, ErrBusy
	}
	if now.Sub(u.touched) > UploadLifetime {
		u.doomed = true
		return nil, ErrUploadMissing
	}
	u.busy = true
	return u, nil
}

func (b *uploadBook) release(u *upload, touched time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u.busy = false
	if !touched.IsZero() {
		u.touched = touched
	}
}

func (b *uploadBook) doom(match func(*upload) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, u := range b.open {
		if !u.busy && match(u) {
			u.doomed = true
		}
	}
}

func (b *uploadBook) condemn(u *upload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u.doomed, u.busy = true, false
}

func (b *uploadBook) doomedList() []*upload {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []*upload
	for _, u := range b.open {
		if u.doomed && !u.busy {
			out = append(out, u)
		}
	}
	return out
}

const maxFinished = 64

func (b *uploadBook) remember(id string, rec finishedUpload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.finished[id]; !ok {
		b.order = append(b.order, id)
	}
	b.finished[id] = rec
	for len(b.order) > maxFinished {
		delete(b.finished, b.order[0])
		b.order = b.order[1:]
	}
}

func (b *uploadBook) finishedOf(conversation int64, id string) (finishedUpload, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.finished[id]
	return rec, ok && rec.conversation == conversation
}

func (b *uploadBook) forget(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.finished, id)
}
