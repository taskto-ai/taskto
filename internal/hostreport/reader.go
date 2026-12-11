package hostreport

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"time"
)

type Reader struct {
	dir   string
	owner uint32
}

func New(dir string, owner uint32) *Reader {
	return &Reader{dir: dir, owner: owner}
}

var (
	errOwner      = errors.New("the host report is not owned by the expected owner")
	errNotRegular = errors.New("the host report is not a regular file")
	errTooLarge   = errors.New("the host report is larger than allowed")
)

func (r *Reader) Read(ctx context.Context, now time.Time) Result {
	if r == nil || r.dir == "" {
		return Result{State: StateMissing}
	}
	if ctx.Err() != nil {
		return Result{State: StateUnavailable}
	}
	data, err := readFile(r.dir, FileName, r.owner)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return Result{State: StateMissing}
	case errors.Is(err, errOwner), errors.Is(err, errNotRegular), errors.Is(err, errTooLarge), refusedOpen(err):
		slog.Warn("capacity: the host report is refused")
		return Result{State: StateInvalid}
	default:
		slog.Warn("capacity: the host report cannot be read")
		return Result{State: StateUnavailable}
	}
	if ctx.Err() != nil {
		return Result{State: StateUnavailable}
	}
	report, err := Parse(data)
	if err != nil {
		slog.Warn("capacity: the host report breaks the format")
		return Result{State: StateInvalid}
	}
	return Classify(report, now)
}

func readLimited(f io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, errTooLarge
	}
	return data, nil
}
