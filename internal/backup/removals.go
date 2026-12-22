package backup

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"taskto.ai/taskto/internal/db"
)

const (
	removalsName    = "taskto-removals.log"
	maxRemovalsSize = 256 << 20
	removalsUnknown = "removals_log_unknown"
)

type RemovalsCopy struct {
	Log      []byte
	Problem  string
	Adoption string
}

const (
	problemRecord  = "TASKTO.removals-problem"
	adoptionRecord = "TASKTO.removals-adoption"
)

type RemovalsSource func(ctx context.Context, database string) (RemovalsCopy, error)

var ErrNoRemovalsLog = errors.New("the backup carries no removals log")

var (
	removalsProblem  = regexp.MustCompile(`^removals_log_[a-z_]{1,40}$`)
	removalsAdoption = regexp.MustCompile(`^[A-Z2-7]{26}$`)
)

func removalsRecords(c RemovalsCopy) map[string]string {
	records := map[string]string{}
	if c.Problem != "" {
		records[problemRecord] = c.Problem
	}
	if c.Adoption != "" {
		records[adoptionRecord] = c.Adoption
	}
	return records
}

func removalsOf(hdr *tar.Header) RemovalsCopy {
	var c RemovalsCopy
	if a := hdr.PAXRecords[adoptionRecord]; removalsAdoption.MatchString(a) {
		c.Adoption = a
	}
	if p := hdr.PAXRecords[problemRecord]; removalsProblem.MatchString(p) {
		c.Problem = p
	} else if p != "" {
		c.Problem = removalsUnknown
	}
	return c
}

func addRemovals(ctx context.Context, tw *tar.Writer, source RemovalsSource, database string) (added bool, code string, err error) {
	if source == nil {
		return false, "", nil
	}
	c, err := source(ctx, database)
	if err != nil {
		return false, "", fmt.Errorf("copy the removals log: %w", err)
	}
	if len(c.Log) == 0 {
		return false, c.Problem, nil
	}
	hdr := &tar.Header{Name: removalsName, Mode: 0o600, Size: int64(len(c.Log)), Typeflag: tar.TypeReg, PAXRecords: removalsRecords(c)}
	if err := tw.WriteHeader(hdr); err != nil {
		return false, "", err
	}
	_, err = tw.Write(c.Log)
	return true, c.Problem, err
}

func ReadRemovals(ctx context.Context, r io.Reader) (Manifest, RemovalsCopy, error) {
	a, m, err := openArchive(r)
	if err != nil {
		return m, RemovalsCopy{}, err
	}
	previous := ""
	for {
		if err := ctx.Err(); err != nil {
			return m, RemovalsCopy{}, err
		}
		hdr, err := a.tar.Next()
		if errors.Is(err, io.EOF) {
			return m, RemovalsCopy{}, errors.New("the backup is incomplete: its end is missing (was it cut short?)")
		}
		if err != nil {
			return m, RemovalsCopy{}, fmt.Errorf("read the backup: %w", err)
		}
		switch hdr.Name {
		case endName:
			return m, RemovalsCopy{}, ErrNoRemovalsLog
		case removalsName:
			if previous != db.FileName {
				break
			}
			if hdr.Typeflag != tar.TypeReg || hdr.Size > maxRemovalsSize {
				return m, RemovalsCopy{}, errors.New("the backup's removals log isn't a file of a size this version writes")
			}
			raw, err := io.ReadAll(a.tar)
			if err != nil {
				return m, RemovalsCopy{}, fmt.Errorf("read the backup's removals log: %w", err)
			}
			c := removalsOf(hdr)
			c.Log = raw
			return m, c, nil
		}
		previous = hdr.Name
	}
}
