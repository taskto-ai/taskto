package unattended

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/apierr"
)

type Work struct {
	Kind         string
	Item         string
	Workspace    int64
	User         int64
	Conversation int64
	CLI          string
	Model        string
	Account      string
	Login        int64
	Tools        bool
	Files        bool
	Waits        bool
	AfterWait    string
	Continues    bool
}

type Kind interface {
	Name() string
	Find(ctx context.Context, tx *sql.Tx, conversation int64, inputs []int64) (Work, bool, error)
	Allowed(ctx context.Context, tx *sql.Tx, w Work) error
	Ended(ctx context.Context, tx *sql.Tx, w Work, end End) error
}

type End struct {
	Turn       string
	MayHaveRun bool
	Confirmed  bool
	Reason     string
	Status     string
}

type Outcome struct {
	Known    bool
	Launched bool
	Status   string
}

const (
	ReasonNotAllowed    = "not_allowed"
	ReasonLoginRequired = "login_required"
	ReasonLimited       = "limit"
	ReasonBudget        = "budget"
	ReasonUnavailable   = "unavailable"
	ReasonUnknown       = "effects_unknown"
	ReasonStopped       = "stopped"
	ReasonSpaceLost     = "space_lost"
	ReasonOutdated      = "worker_outdated"
	ReasonSessionLost   = "session_lost"
	ReasonWaitOff       = "wait_off"
)

type Refusal struct {
	Reason string
	Text   string
}

func (r *Refusal) Error() string { return r.Text }

func Refuse(reason, text string) error { return &Refusal{Reason: reason, Text: text} }

func AsRefusal(err error) (*Refusal, bool) {
	var refused *Refusal
	if errors.As(err, &refused) {
		return refused, true
	}
	var api *apierr.Error
	if errors.As(err, &api) {
		return &Refusal{Reason: string(api.Code), Text: api.Error()}, true
	}
	return nil, false
}
