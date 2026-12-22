package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const (
	StatusDir    = "backup-schedule"
	StatusName   = "status.json"
	WarningsName = "warnings.json"
	lockName     = "lock"
)

func StatusPath(dataDir string) string {
	return filepath.Join(dataDir, StatusDir, StatusName)
}

type Status struct {
	ReportedAt        time.Time `json:"reported_at,omitzero"`
	AttemptDeadline   time.Time `json:"attempt_deadline,omitzero"`
	At                string    `json:"at"`
	EverySeconds      int64     `json:"every_seconds,omitempty"`
	Retries           int       `json:"retries"`
	RetryEverySeconds int64     `json:"retry_every_seconds"`

	LastSuccess  time.Time `json:"last_success,omitzero"`
	LastSnapshot string    `json:"last_snapshot,omitempty"`

	LastSuccessStarted time.Time `json:"last_success_started,omitzero"`

	LastDurationSeconds *float64 `json:"last_duration_seconds,omitempty"`
	LastBytes           *int64   `json:"last_bytes,omitempty"`
	LastAddedBytes      *int64   `json:"last_added_bytes,omitempty"`

	LastAttempt time.Time `json:"last_attempt,omitzero"`
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at,omitzero"`
	Night       time.Time `json:"night,omitzero"`
	Failures    int       `json:"failures,omitempty"`

	NextAttempt time.Time `json:"next_attempt,omitzero"`
	DueBy       time.Time `json:"due_by,omitzero"`

	DamagedRepositories []string `json:"damaged_repositories,omitempty"`
	RemovalsLogProblem  string   `json:"removals_log_problem,omitempty"`
}

func (s Status) Interval() time.Duration {
	if s.EverySeconds == 0 {
		return day
	}
	return time.Duration(s.EverySeconds) * time.Second
}

func (s Status) CoversSince(t time.Time) bool {
	if !s.LastSuccessStarted.IsZero() {
		return s.LastSuccessStarted.After(t)
	}
	return !s.LastSuccess.IsZero() && s.LastAttempt.After(t) && !s.LastSuccess.Before(s.LastAttempt)
}

type Warnings struct {
	Created            time.Time `json:"created"`
	Damaged            []string  `json:"damaged_repositories"`
	RemovalsLogProblem string    `json:"removals_log_problem,omitempty"`
}

func WriteWarnings(dataDir string, w Warnings) error {
	return writeJSON(dataDir, WarningsName, w)
}

func readWarnings(dataDir string) (Warnings, bool) {
	f, err := os.Open(filepath.Clean(filepath.Join(dataDir, StatusDir, WarningsName)))
	if err != nil {
		return Warnings{}, false
	}
	defer f.Close()
	var w Warnings
	if json.NewDecoder(io.LimitReader(f, maxStatusSize)).Decode(&w) != nil {
		return Warnings{}, false
	}
	damaged := make([]string, 0, min(len(w.Damaged), maxWarnings))
	for _, name := range w.Damaged {
		if len(damaged) == maxWarnings {
			break
		}
		if spaceGit.MatchString(name) {
			damaged = append(damaged, name)
		}
	}
	w.Damaged = damaged
	if w.RemovalsLogProblem != "" && !removalsProblem.MatchString(w.RemovalsLogProblem) {
		w.RemovalsLogProblem = removalsUnknown
	}
	return w, true
}

type Health string

const (
	HealthNone       Health = "none"
	HealthPending    Health = "pending"
	HealthOK         Health = "ok"
	HealthIncomplete Health = "incomplete"
	HealthFailing    Health = "failing"
	HealthLate       Health = "late"
)

func (s Status) Health(now time.Time) Health {
	switch {
	case !s.DueBy.IsZero() && now.After(s.DueBy):
		return HealthLate
	case !s.LastErrorAt.IsZero() && s.LastErrorAt.After(s.LastSuccess):
		return HealthFailing
	case s.LastSuccess.IsZero():
		return HealthPending
	case s.RemovalsLogProblem != "":
		return HealthIncomplete
	}
	return HealthOK
}

const (
	maxStatusSize = 1 << 20
	maxWarnings   = 1000
)

func ReadStatus(dataDir string) (s Status, ok bool, err error) {
	f, err := os.Open(StatusPath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return Status{}, false, nil
	}
	if err != nil {
		return Status{}, false, err
	}
	defer f.Close()
	if err := json.NewDecoder(io.LimitReader(f, maxStatusSize)).Decode(&s); err != nil {
		return Status{}, false, fmt.Errorf("the backup status %s: %w", StatusPath(dataDir), err)
	}
	return s, true, nil
}

func writeStatus(dataDir string, s Status) error {
	return writeJSON(dataDir, StatusName, s)
}

func writeJSON(dataDir, name string, v any) error {
	dir := filepath.Join(dataDir, StatusDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
