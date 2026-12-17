package cliworker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"time"
)

func (w *Worker) antigravityAccount(t *Turn, spec TurnSpec) (AntigravityAccount, error) {
	return NewAntigravityAccount(spec.Account(), spec.Slot, w.cfg.Layout.Home(t.acct.home))
}

func (w *Worker) antigravityOutput(ctx context.Context, t *Turn, bin string, spec TurnSpec, args ...string) ([]byte, error) {
	out, _, err := w.runQuick(ctx, t.acct, helperRequest{Op: "exec", CLI: Antigravity, Slot: spec.Slot, Bin: bin, Args: args})
	return out, err
}

func (w *Worker) planAntigravity(ctx context.Context, t *Turn, bin string, spec TurnSpec) (AntigravityTurn, Event, bool) {
	failed := func(text string) (AntigravityTurn, Event, bool) {
		return AntigravityTurn{}, Event{Type: EventDone, Status: StatusFailed, Text: text}, false
	}
	account, err := w.antigravityAccount(t, spec)
	if err != nil || spec.Permissions != AllowAll {
		return failed("Antigravity can't ask before it acts: allow everything for this conversation, then send the message again")
	}
	listing, err := w.antigravityOutput(ctx, t, bin, spec, "models")
	if err != nil {
		if st, serr := w.status(ctx, t.acct, Antigravity, spec.Slot); serr == nil && !st.LoggedIn {
			return AntigravityTurn{}, Event{Type: EventDone, Status: StatusLoginRequired, Text: Antigravity.Name() + " needs you to sign in again"}, false
		}
		slog.Warn("cliworker: a turn could not start", "cli", Antigravity, "code", agyCodeCatalogBad)
		return failed("Antigravity's model list could not be read")
	}
	catalog, err := account.Catalog(bytes.NewReader(listing))
	if err != nil {
		slog.Warn("cliworker: a turn could not start", "cli", Antigravity, "code", agyCodeCatalogBad)
		return failed("Antigravity's model list could not be read")
	}
	spec.Model = catalog.defaultModel(spec.Model)
	usage, usageErr := w.antigravityOutput(ctx, t, bin, spec, "usage", "--json")
	now := time.Now()
	probeEnded := usageErr != nil && (ctx.Err() != nil || errors.Is(usageErr, context.Canceled) || errors.Is(usageErr, context.DeadlineExceeded))
	var report AntigravityReport
	if usageErr == nil {
		report, usageErr = account.StatusQuota(bytes.NewReader(usage), now)
	}
	if usageErr != nil {
		slog.Warn("cliworker: Antigravity's usage could not be read: its limits are unknown", "code", agyCodeUsageUnknown)
		if !probeEnded {
			t.emit(Event{Type: EventUsage, Limits: []Limit{{Window: agyWeeklyWindow}}})
		}
		turn, err := account.planTurnModels(spec, catalog.models, true)
		if err != nil {
			return failed("Antigravity can't run this turn: the model isn't one this account offers")
		}
		return turn, Event{}, true
	}
	if limits := agyLimits(report.Summary(account, now)); len(limits) > 0 {
		t.emit(Event{Type: EventUsage, Limits: limits})
	}
	if quota := report.ForModel(account, spec.Model, now); !quota.LimitedUntil.IsZero() {
		return AntigravityTurn{}, Event{Type: EventDone, Status: StatusFailed, Limited: true, Text: "the account has reached its usage limit"}, false
	}
	turn, err := account.Turn(spec, catalog, report, now)
	if err != nil {
		return failed("Antigravity can't run this turn: its usage for this model isn't known or the model isn't one this account offers")
	}
	return turn, Event{}, true
}

func agyLimits(q AntigravityQuota) []Limit {
	out := make([]Limit, 0, len(q.Meters))
	for _, m := range q.Meters {
		out = append(out, m.Limit)
	}
	return out
}

func collectAntigravity(stdout io.Reader, into *bytes.Buffer) {
	_, _ = io.Copy(into, io.LimitReader(stdout, NodeMaxTurnText+1))
	_, _ = io.Copy(io.Discard, stdout)
}

func (w *Worker) antigravityDone(ctx context.Context, turn AntigravityTurn, spec TurnSpec, out []byte, code *int, stderr string, stopped stopReason, emit func(Event)) Event {
	switch {
	case stopped == stopByTimeout:
		return Event{Type: EventDone, Status: StatusFailed, Text: "the CLI ran longer than " + w.cfg.TurnTimeout.String() + " and was stopped"}
	case stopped == stopByUser || ctx.Err() != nil:
		return Event{Type: EventDone, Status: StatusStopped, Text: "stopped"}
	}
	exit := 1
	if code != nil {
		exit = *code
	}
	events, err := turn.Read(bytes.NewReader(out), exit)
	if err != nil {
		if authFailure.MatchString(stderr) {
			emit(Event{Type: EventLoginRequired, Text: cut(stderr, maxToolText)})
			return Event{Type: EventDone, Exit: code, Status: StatusLoginRequired, Text: spec.CLI.Name() + " needs you to sign in again"}
		}
		slog.Warn("cliworker: Antigravity's stream was not recognized", "code", "antigravity_stream_unrecognized")
		return Event{Type: EventDone, Exit: code, Status: StatusFailed, Text: "Antigravity's reply could not be read"}
	}
	done := events[len(events)-1]
	for _, e := range events[:len(events)-1] {
		emit(e)
	}
	done.Exit = code
	return done
}
