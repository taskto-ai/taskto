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
	data, state := fetch(ctx, r.dir, FileName, r.owner)
	if state != StateCurrent {
		return Result{State: state}
	}
	report, err := Parse(data)
	if err != nil {
		slog.Warn("capacity: the host report breaks the format")
		return Result{State: StateInvalid}
	}
	return Classify(report, now)
}

func fetch(ctx context.Context, dir, name string, owner uint32) ([]byte, State) {
	if ctx.Err() != nil {
		return nil, StateUnavailable
	}
	data, err := readFile(dir, name, owner)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return nil, StateMissing
	case errors.Is(err, errOwner), errors.Is(err, errNotRegular), errors.Is(err, errTooLarge):
		slog.Warn("capacity: a host report is refused", "file", name)
		return nil, StateInvalid
	default:
		slog.Warn("capacity: a host report cannot be read", "file", name)
		return nil, StateUnavailable
	}
	if ctx.Err() != nil {
		return nil, StateUnavailable
	}
	return data, StateCurrent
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
