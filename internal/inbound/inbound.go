package inbound

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ChannelEmail     = "email"
	ChannelWhatsApp  = "whatsapp"
	ChannelInstagram = "instagram"
)

var Channels = []string{ChannelEmail, ChannelWhatsApp, ChannelInstagram}

const (
	MaxProviderID  = 255
	MaxThreadKey   = 255
	MaxFromAddress = 320
	MaxFromName    = 200
	MaxSubject     = 998
	MaxBody        = 65536
	MaxAttachments = 100
)

var earliest = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

var ErrRefused = errors.New("the app refuses the message")

type Message struct {
	ProviderID  string
	Channel     string
	ThreadKey   string
	FromAddress string
	FromName    string
	Subject     string
	Body        string
	Attachments int
	OccurredAt  time.Time
	ArrivedAt   time.Time

	CoveredApproval int64
	NewestApproval  int64
}

type Result struct {
	RecordID  int64
	Written   bool
	NoHandler bool
}

type Terminal struct{ Code string }

func (e *Terminal) Error() string {
	if e == nil {
		return ""
	}
	return e.Code
}

type Write struct {
	WorkspaceID   int64
	IntegrationID int64
	AppID         int64
	Slot          string
	MessageID     int64
	Message       Message
	ReceivedAt    time.Time
	Done          func(ctx context.Context, tx *sql.Tx, res Result) error
}

type Writer interface {
	WriteMessage(ctx context.Context, w Write) (Result, error)
}

type Target struct {
	AppID         int64
	Slot          string
	ApprovedSince time.Time
	Approval      int64
}

func (t Target) CoveredBy(approval int64) bool { return t.Approval <= approval }

func (t Target) Gets(m Message) bool {
	arrivedSince := !m.ArrivedAt.Before(t.ApprovedSince.Truncate(time.Second))
	if m.NewestApproval == 0 {
		return m.ArrivedAt.IsZero() || arrivedSince
	}
	return t.CoveredBy(m.CoveredApproval) || t.CoveredBy(m.NewestApproval) && arrivedSince
}

type Targets interface {
	MessageTargets(ctx context.Context, workspaceID, integrationID int64) ([]Target, error)
}

func (m Message) Check() error {
	switch {
	case !slices.Contains(Channels, m.Channel):
		return errors.New("the channel isn't one of the closed list")
	case !identifier(m.ProviderID, MaxProviderID):
		return errors.New("the provider's message id isn't a valid identifier")
	case !identifier(m.ThreadKey, MaxThreadKey):
		return errors.New("the thread key isn't a valid identifier")
	case !identifier(m.FromAddress, MaxFromAddress):
		return errors.New("the sender's address isn't valid")
	case !text(m.FromName, MaxFromName, false):
		return errors.New("the sender's name isn't valid")
	case !text(m.Subject, MaxSubject, false):
		return errors.New("the subject isn't valid")
	case !text(m.Body, MaxBody, true):
		return errors.New("the body isn't valid")
	case m.Attachments < 0 || m.Attachments > MaxAttachments:
		return errors.New("the number of attachments is out of range")
	case m.OccurredAt.Before(earliest):
		return errors.New("the time of the message is missing or out of range")
	}
	return nil
}

func identifier(s string, max int) bool {
	return s != "" && text(s, max, false)
}

func text(s string, max int, multiline bool) bool {
	if len(s) > max || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return false
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}
