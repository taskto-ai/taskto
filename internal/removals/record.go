package removals

import (
	"errors"
	"fmt"
	"regexp"
	"time"
)

type Kind string

const (
	MemberRemoved            Kind = "member_removed"
	AccountDisabled          Kind = "account_disabled"
	AccountDeletionRequested Kind = "account_deletion_requested"
	AccountPurged            Kind = "account_purged"
	SpaceMemberRemoved       Kind = "space_member_removed"
	AccountEnabled           Kind = "account_enabled"
	AccountDeletionCancelled Kind = "account_deletion_cancelled"
)

var Kinds = []Kind{MemberRemoved, AccountDisabled, AccountDeletionRequested, AccountPurged, SpaceMemberRemoved, AccountEnabled, AccountDeletionCancelled}

var reversalOf = map[Kind]Kind{AccountDisabled: AccountEnabled, AccountDeletionRequested: AccountDeletionCancelled}

func (k Kind) reversal() bool { return k == AccountEnabled || k == AccountDeletionCancelled }

const stampFormat = "2006-01-02T15:04:05.000Z"

type Record struct {
	Seq        int64  `json:"seq"`
	Kind       Kind   `json:"kind"`
	Workspace  int64  `json:"workspace"`
	User       int64  `json:"user"`
	Target     int64  `json:"target"`
	Generation int64  `json:"generation"`
	At         string `json:"at"`
}

func (r Record) Time() time.Time {
	t, _ := time.Parse(stampFormat, r.At)
	return t
}

var errShape = errors.New("a record's fields don't match its kind")

func (r Record) check() error {
	if r.Seq <= 0 || r.User <= 0 {
		return errShape
	}
	if _, err := time.Parse(stampFormat, r.At); err != nil || len(r.At) != len(stampFormat) {
		return fmt.Errorf("a record's time: %w", errShape)
	}
	scoped := r.Workspace > 0 && r.Generation > 0
	switch r.Kind {
	case MemberRemoved:
		if !scoped || r.Target != 0 {
			return errShape
		}
	case SpaceMemberRemoved:
		if !scoped || r.Target <= 0 {
			return errShape
		}
	case AccountDisabled, AccountDeletionRequested, AccountPurged, AccountEnabled, AccountDeletionCancelled:
		if r.Workspace != 0 || r.Target != 0 || r.Generation != 0 {
			return errShape
		}
	default:
		return fmt.Errorf("an unknown kind: %w", errShape)
	}
	return nil
}

var installationPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type header struct {
	Format       int    `json:"format"`
	Installation string `json:"installation"`
	Since        int64  `json:"since"`
}

const logFormat = 1

func (h header) check() error {
	if h.Format != logFormat || h.Since < 0 || !installationPattern.MatchString(h.Installation) {
		return errors.New("the log's header isn't one this version reads")
	}
	return nil
}

type Contents struct {
	Installation string
	Since        int64
	Records      []Record
}

func (c Contents) Last() int64 {
	last := c.Since
	for _, r := range c.Records {
		last = max(last, r.Seq)
	}
	return last
}

func (c Contents) After(seq int64) []Record {
	var out []Record
	for _, r := range c.Records {
		if r.Seq > seq {
			out = append(out, r)
		}
	}
	return out
}
