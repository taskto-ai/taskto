package nodejobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	SuperviseArg = "job-run"
	MaxRunning   = 4
	MaxHours     = 72
	MaxCommand   = 4096
	OutputCap    = 1 << 20
	TailMax      = 8 << 10
	MaxListed    = 64

	keepEnded  = 48 * time.Hour
	maxFile    = 64 << 10
	startWait  = 5 * time.Second
	stopWait   = 10 * time.Second
	killGrace  = 3 * time.Second
	stateName  = "state.json"
	specName   = "spec.json"
	outName    = "out.log"
	stopName   = "stop"
	claimName  = "claim"
	tombName   = "tombstone"
	lockName   = "lock"
	minOutCap  = 4 << 10
	maxEnvSize = 32 << 10
)

var (
	ErrInvalid  = errors.New("the job is not valid")
	ErrLimit    = errors.New("too many jobs are running on this computer")
	ErrExists   = errors.New("another job has this id")
	ErrNotFound = errors.New("no such job")
	ErrStart    = errors.New("the job did not start")
	ErrStopped  = errors.New("the job was stopped before it started")
	ErrNoScope  = errors.New("this computer cannot run a job in a scope of its own")
)

var idPattern = regexp.MustCompile(`^j[0-9a-f]{32}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

func scopeName(id string) string { return "taskto-job-" + id + ".scope" }

type Status string

const (
	Running  Status = "running"
	Exited   Status = "exited"
	Stopped  Status = "stopped"
	TimedOut Status = "timed_out"
	Lost     Status = "lost"
)

func (s Status) Valid() bool {
	switch s {
	case Running, Exited, Stopped, TimedOut, Lost:
		return true
	}
	return false
}

func (s Status) Over() bool { return s.Valid() && s != Running }

type Spec struct {
	ID           string   `json:"id"`
	User         int64    `json:"user"`
	Conversation int64    `json:"conversation"`
	Command      string   `json:"command"`
	Dir          string   `json:"dir"`
	Env          []string `json:"env"`
	Deadline     int64    `json:"deadline"`
	Keep         int64    `json:"keep"`
	KeepAwake    bool     `json:"keep_awake,omitempty"`
}

func (s Spec) Check(now time.Time) error {
	switch {
	case !ValidID(s.ID), s.User <= 0, s.Conversation <= 0:
		return ErrInvalid
	case s.Command == "" || len(s.Command) > MaxCommand || !utf8.ValidString(s.Command) || strings.ContainsRune(s.Command, 0):
		return ErrInvalid
	case !filepath.IsAbs(s.Dir) || filepath.Clean(s.Dir) != s.Dir || strings.ContainsRune(s.Dir, 0):
		return ErrInvalid
	case s.Keep < minOutCap || s.Keep > OutputCap:
		return ErrInvalid
	}
	at := time.UnixMilli(s.Deadline)
	if !at.After(now) || at.After(now.Add(MaxHours*time.Hour+time.Minute)) {
		return ErrInvalid
	}
	size := 0
	for _, kv := range s.Env {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" || strings.ContainsRune(kv, 0) || !utf8.ValidString(kv) {
			return ErrInvalid
		}
		size += len(kv)
	}
	if size > maxEnvSize {
		return ErrInvalid
	}
	return nil
}

type State struct {
	Status    Status `json:"status"`
	PID       int    `json:"pid"`
	Started   int64  `json:"started"`
	Ended     int64  `json:"ended,omitempty"`
	Exit      *int   `json:"exit,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`

	Group      int    `json:"group,omitempty"`
	GroupStart string `json:"group_start,omitempty"`
	Cgroup     string `json:"cgroup,omitempty"`
}

type Mark struct {
	Group int
	Start string
}

type Info struct {
	ID           string `json:"id"`
	Conversation int64  `json:"conversation"`
	Status       Status `json:"status"`
	Started      int64  `json:"started"`
	Ended        int64  `json:"ended"`
	Exit         *int   `json:"exit"`
	Truncated    bool   `json:"truncated"`
	Size         int64  `json:"size"`
	Tail         string `json:"tail"`
}

func (i Info) Check() error {
	switch {
	case !ValidID(i.ID), i.Conversation <= 0, !i.Status.Valid(), i.Started <= 0, i.Size < 0, i.Size > OutputCap:
		return fmt.Errorf("%w: a field is out of range", ErrInvalid)
	case i.Status.Over() != (i.Ended > 0), len(i.Tail) > TailMax, !utf8.ValidString(i.Tail):
		return fmt.Errorf("%w: the state does not fit its end", ErrInvalid)
	case i.Exit != nil && !i.Status.Over():
		return fmt.Errorf("%w: a running job has an exit code", ErrInvalid)
	}
	return nil
}

func (i Info) Fit(budget int) Info {
	full := i.Tail
	i.Tail = ""
	base, err := json.Marshal(i)
	if err != nil {
		return i
	}
	room := budget - len(base)
	start := len(full)
	for start > 0 {
		r, n := utf8.DecodeLastRuneInString(full[:start])
		raw, err := json.Marshal(string(r))
		if err != nil || len(raw)-2 > room {
			break
		}
		room -= len(raw) - 2
		start -= n
	}
	i.Tail = strings.TrimLeft(full[start:], "\n")
	return i
}

func CleanTail(raw []byte, limit int) string {
	if limit > TailMax {
		limit = TailMax
	}
	if len(raw) > limit {
		raw = raw[len(raw)-limit:]
	}
	text := strings.ToValidUTF8(string(raw), "")
	var b strings.Builder
	for _, r := range text {
		if r == '\n' || r == '\t' || r >= ' ' && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return strings.TrimLeft(b.String(), "\n")
}
