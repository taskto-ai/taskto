package ptyio

import (
	"errors"
	"os"
	"time"
)

const (
	HistorySize = 256 << 10
	Chunk       = 32 << 10
	ResizeHold  = 5 * time.Second

	maxSide = 1000
)

var (
	ErrSize        = errors.New("invalid terminal size")
	ErrUnsupported = errors.New("terminals are not supported on this system")
)

type Size struct {
	Cols, Rows uint16
}

func (s Size) Valid() bool {
	return s.Cols > 0 && s.Rows > 0 && s.Cols <= maxSide && s.Rows <= maxSide
}

func Settle(master *os.File, want Size, until, now time.Time) {
	if !now.Before(until) {
		return
	}
	if size, err := SizeOf(master); err == nil && size != want {
		_ = Resize(master, want)
	}
}

type History []byte

func NewHistory() History { return make(History, HistorySize) }

func (h History) Append(end int64, data []byte) int64 {
	size := int64(len(h))
	if over := int64(len(data)) - size; over > 0 {
		end += over
		data = data[over:]
	}
	n := copy(h[end%size:], data)
	copy(h, data[n:])
	return end + int64(len(data))
}

func (h History) Read(after, floor, end int64) (start int64, data []byte) {
	size := int64(len(h))
	start = max(after, floor, end-size)
	data = make([]byte, min(end-start, Chunk))
	n := copy(data, h[start%size:])
	copy(data[n:], h)
	return start, data
}
