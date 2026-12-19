package cliworker

import (
	"errors"
	"fmt"
	"net/http"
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

type uploadFences struct {
	fenceMu sync.Mutex
	fences  map[int64]*sync.RWMutex
}

func (b *uploadFences) fence(conversation int64) *sync.RWMutex {
	b.fenceMu.Lock()
	defer b.fenceMu.Unlock()
	if b.fences == nil {
		b.fences = map[int64]*sync.RWMutex{}
	}
	f, ok := b.fences[conversation]
	if !ok {
		f = &sync.RWMutex{}
		b.fences[conversation] = f
	}
	return f
}
