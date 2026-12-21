package hostreport

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"time"
)

const (
	DrillFileName   = "drill.json"
	DrillStaleAfter = 45 * 24 * time.Hour
)

type DrillResultCode string

const (
	DrillPassed        DrillResultCode = "passed"
	DrillNoSnapshot    DrillResultCode = "no_snapshot"
	DrillRestoreFailed DrillResultCode = "restore_failed"
	DrillVerifyFailed  DrillResultCode = "verify_failed"
	DrillNotHealthy    DrillResultCode = "not_healthy"
	DrillNoOwner       DrillResultCode = "no_owner"
	DrillCleanupFailed DrillResultCode = "cleanup_failed"
	DrillInterrupted   DrillResultCode = "interrupted"
)

var drillResults = map[string]DrillResultCode{
	"passed":         DrillPassed,
	"no_snapshot":    DrillNoSnapshot,
	"restore_failed": DrillRestoreFailed,
	"verify_failed":  DrillVerifyFailed,
	"not_healthy":    DrillNotHealthy,
	"no_owner":       DrillNoOwner,
	"cleanup_failed": DrillCleanupFailed,
	"interrupted":    DrillInterrupted,
}

type Drill struct {
	Collected          time.Time
	Result             DrillResultCode
	SnapshotAgeSeconds *int64
	FetchMS            *int64
	RestoreMS          *int64
	VerifyMS           *int64
	HealthyMS          *int64
	Bytes              *int64
}

type DrillOutcome struct {
	State State
	Drill *Drill
}

func (d Drill) TotalMS() (int64, bool) {
	var total int64
	known := false
	for _, n := range []*int64{d.FetchMS, d.RestoreMS, d.VerifyMS, d.HealthyMS} {
		if n != nil {
			total += *n
			known = true
		}
	}
	return total, known
}

func ParseDrill(data []byte) (Drill, error) {
	if len(data) > MaxBytes || !json.Valid(data) {
		return Drill{}, errInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out Drill
	var version, collected, result bool
	integers := map[string]**int64{
		"snapshot_age_seconds": &out.SnapshotAgeSeconds,
		"fetch_ms":             &out.FetchMS,
		"restore_ms":           &out.RestoreMS,
		"verify_ms":            &out.VerifyMS,
		"healthy_ms":           &out.HealthyMS,
		"bytes":                &out.Bytes,
	}
	err := readObject(dec, func(key string) error {
		switch key {
		case "version":
			n, err := readInteger(dec)
			if err != nil || n != Version {
				return errInvalid
			}
			version = true
			return nil
		case "collected":
			at, err := readCollected(dec)
			if err != nil {
				return err
			}
			out.Collected, collected = at, true
			return nil
		case "result":
			code, err := readDrillResult(dec)
			out.Result, result = code, err == nil
			return err
		}
		dst, ok := integers[key]
		if !ok {
			return errInvalid
		}
		n, err := readInteger(dec)
		*dst = &n
		return err
	})
	if err != nil || !version || !collected || !result {
		return Drill{}, errInvalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return Drill{}, errInvalid
	}
	if out.Result == DrillPassed && !out.complete() {
		return Drill{}, errInvalid
	}
	return out, nil
}

func (d Drill) complete() bool {
	for _, n := range []*int64{d.SnapshotAgeSeconds, d.FetchMS, d.RestoreMS, d.VerifyMS, d.HealthyMS, d.Bytes} {
		if n == nil {
			return false
		}
	}
	return true
}

func readDrillResult(dec *json.Decoder) (DrillResultCode, error) {
	tok, err := dec.Token()
	text, ok := tok.(string)
	if err != nil || !ok {
		return "", errInvalid
	}
	code, known := drillResults[text]
	if !known {
		return "", errInvalid
	}
	return code, nil
}

func ClassifyDrill(d Drill, now time.Time) DrillOutcome {
	age := now.Sub(d.Collected)
	switch {
	case age < -MaxClockAhead:
		return DrillOutcome{State: StateInvalid}
	case age > DrillStaleAfter:
		return DrillOutcome{State: StateStale, Drill: &d}
	}
	return DrillOutcome{State: StateCurrent, Drill: &d}
}

type DrillReader struct {
	dir   string
	owner uint32
}

func NewDrillReader(dir string, owner uint32) *DrillReader {
	return &DrillReader{dir: dir, owner: owner}
}

func (r *DrillReader) ReadDrill(ctx context.Context, now time.Time) DrillOutcome {
	if r == nil || r.dir == "" {
		return DrillOutcome{State: StateMissing}
	}
	data, state := fetch(ctx, r.dir, DrillFileName, r.owner)
	if state != StateCurrent {
		return DrillOutcome{State: state}
	}
	drill, err := ParseDrill(data)
	if err != nil {
		slog.Warn("capacity: the restore drill report breaks the format")
		return DrillOutcome{State: StateInvalid}
	}
	return ClassifyDrill(drill, now)
}
