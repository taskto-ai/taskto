package cliworker

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"sync"
	"time"
)

const (
	UploadChunk       = 8 << 20
	DefaultMaxUpload  = 4 << 30
	DefaultMaxStaging = 8 << 30
	MaxOpenUploads    = 8
	UploadLifetime    = 24 * time.Hour
	NodeMaxUploadBody = 16 << 10
	partialDir        = ".partial"
)

var (
	ErrUploadOffset  = errors.New("the upload holds another offset")
	ErrUploadHash    = errors.New("the upload's bytes are not the SHA-256 that was declared")
	ErrUploadFull    = errors.New("the computer has no room for another upload now")
	ErrUploadMissing = errors.New("the computer holds no such upload")
	ErrUploadExists  = errors.New("the file is already in the working folder")
)

type UploadOffsetError struct{ Held int64 }

func (e *UploadOffsetError) Error() string {
	return fmt.Sprintf("%v: %d", ErrUploadOffset, e.Held)
}

func (e *UploadOffsetError) Is(target error) bool { return target == ErrUploadOffset }

type UploadSpec struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type UploadState struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
}

type UploadProgress struct {
	Offset int64 `json:"offset"`
}

type uploadRefusal struct {
	Error  string `json:"error"`
	Code   string `json:"code"`
	Offset *int64 `json:"offset,omitempty"`
}

var uploadIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func ValidUploadID(id string) bool { return uploadIDPattern.MatchString(id) }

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

type ContentRange struct {
	Start, End, Total int64
}

var contentRangePattern = regexp.MustCompile(`^bytes (0|[1-9][0-9]{0,15})-(0|[1-9][0-9]{0,15})/(0|[1-9][0-9]{0,15})$`)

func ParseContentRange(h string) (ContentRange, bool) {
	m := contentRangePattern.FindStringSubmatch(h)
	if m == nil {
		return ContentRange{}, false
	}
	var v [3]int64
	for i := range v {
		n, err := strconv.ParseInt(m[i+1], 10, 64)
		if err != nil {
			return ContentRange{}, false
		}
		v[i] = n
	}
	r := ContentRange{Start: v[0], End: v[1], Total: v[2]}
	return r, r.End >= r.Start && r.End < r.Total && r.End-r.Start < UploadChunk
}

func (r ContentRange) Length() int64 { return r.End - r.Start + 1 }

func (r ContentRange) String() string {
	return "bytes " + strconv.FormatInt(r.Start, 10) + "-" + strconv.FormatInt(r.End, 10) + "/" + strconv.FormatInt(r.Total, 10)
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
	mu         sync.Mutex
	stageMu    sync.Mutex
	maxUpload  int64
	maxStaging int64
	reserved   int64
	open       map[string]*upload
	finished   map[string]finishedUpload
	order      []string
	fences     map[int64]*sync.RWMutex
}

func newUploadBook(m NodeMode) *uploadBook {
	b := &uploadBook{maxUpload: m.MaxUpload, maxStaging: m.MaxStaging, open: map[string]*upload{}, finished: map[string]finishedUpload{}, fences: map[int64]*sync.RWMutex{}}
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

func (b *uploadBook) fence(conversation int64) *sync.RWMutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	f, ok := b.fences[conversation]
	if !ok {
		f = &sync.RWMutex{}
		b.fences[conversation] = f
	}
	return f
}

func uploadStatus(sentinel error) int {
	switch {
	case errors.Is(sentinel, ErrUploadOffset), errors.Is(sentinel, ErrUploadExists):
		return http.StatusConflict
	case errors.Is(sentinel, ErrUploadHash):
		return http.StatusUnprocessableEntity
	case errors.Is(sentinel, ErrUploadFull):
		return http.StatusInsufficientStorage
	case errors.Is(sentinel, ErrUploadMissing):
		return http.StatusNotFound
	}
	return 0
}
