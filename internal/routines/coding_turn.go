package routines

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/unattended"
)

func (r Routine) accepted() string {
	if r.Model.Account == "" || r.AcceptedAt == nil || !r.acceptedLogin.Valid {
		return ""
	}
	raw, err := json.Marshal([]any{r.ID, r.Title, r.Prompt, r.Precheck, r.Calendar, r.OnceOn, r.EndDate, r.Model, *r.AcceptedAt, r.acceptedLogin.Int64})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (r Routine) stillAccepts(run runRow) bool {
	return r.Model.Account == "" && run.Acceptance == "" || run.Acceptance != "" && run.Acceptance == r.accepted()
}

func refusalCode(err error) (string, bool) {
	var refused *apierr.Error
	if !errors.As(err, &refused) {
		return "", false
	}
	switch refused.Code {
	case apierr.CodeAgentPolicyModelDenied:
		reason, _ := refused.Params["reason"].(string)
		return withReason(string(refused.Code), reason), true
	case apierr.CodeRoutineAcceptance, apierr.CodeRoutineModelCLI, apierr.CodeRoutineModelUnknown:
		return string(refused.Code), true
	}
	return "", false
}

const reasonSeparator = "/"

func withReason(code, reason string) string {
	if reason == "" {
		return code
	}
	return code + reasonSeparator + reason
}

func deniedCode(err error) string {
	code := string(apierr.CodeAgentPolicyModelDenied)
	if denied, ok := agentpolicy.AsDenied(err); ok {
		return withReason(code, string(denied.Reason))
	}
	return code
}

func cutShort(code string) bool {
	switch apierr.Code(code) {
	case apierr.CodeRoutineTimedOut, apierr.CodeRoutineApprovalExpired, apierr.CodeRoutineAcceptanceEnded, apierr.CodeRoutineAdminPaused, apierr.CodeAgentPolicyModelDenied,
		apierr.CodeRoutineModelCLI, apierr.CodeRoutineModelUnknown, apierr.CodeRoutineSpaceLost, apierr.CodeRoutineWorkerOutdated, apierr.CodeRoutineEffectsUnknown:
		return true
	}
	return false
}

func endedCode(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrAcceptance):
		return string(apierr.CodeRoutineAcceptanceEnded), true
	case errors.Is(err, ErrAdminPaused):
		return string(apierr.CodeRoutineAdminPaused), true
	case errors.Is(err, ErrRunTimedOut):
		return string(apierr.CodeRoutineTimedOut), true
	}
	return refusalCode(err)
}

func stopCode(reason string) (string, bool) {
	switch apierr.Code(reason) {
	case apierr.CodeRoutineAcceptance, unattended.ReasonLoginRequired:
		return string(apierr.CodeRoutineAcceptanceEnded), true
	case unattended.ReasonSpaceLost:
		return string(apierr.CodeRoutineSpaceLost), true
	case unattended.ReasonStopped:
		return string(apierr.CodeRoutineStopped), true
	case unattended.ReasonSessionLost:
		return string(apierr.CodeRoutineEffectsUnknown), true
	case unattended.ReasonWaitOff:
		return string(apierr.CodeRoutineLimitWaitEnded), true
	case unattended.ReasonOutdated:
		return string(apierr.CodeRoutineWorkerOutdated), true
	case apierr.CodeRoutineAdminPaused, apierr.CodeRoutineTimedOut, apierr.CodeRoutineModelCLI, apierr.CodeRoutineModelUnknown:
		return reason, true
	}
	if slices.Contains(agentpolicy.Reasons(), agentpolicy.Reason(reason)) {
		return withReason(string(apierr.CodeAgentPolicyModelDenied), reason), true
	}
	return "", false
}

const turnKind = "routine"

func (run runRow) work() unattended.Work {
	return unattended.Work{Kind: turnKind, Item: attemptItem(run.ID, run.Attempt)}
}

func (run runRow) first() unattended.Work {
	return unattended.Work{Kind: turnKind, Item: attemptItem(run.ID, 1)}
}

func (s *Service) Turns() unattended.Kind { return turns{s} }

type turns struct{ s *Service }

func (turns) Name() string { return turnKind }

func (turns) Find(ctx context.Context, tx *sql.Tx, conversation int64, inputs []int64) (unattended.Work, bool, error) {
	w := unattended.Work{Tools: true, Files: true}
	var kind, provider string
	var first, latest, run sql.NullInt64
	var attempt int
	var ran bool
	err := tx.QueryRowContext(ctx, `SELECT coalesce(c.origin_kind, ''), substr(coalesce(c.origin, ''), length('routine-run:') + 1), c.workspace_id, c.owner_id,
			c.origin_submission, rr.submission_id, coalesce(r.provider, ''), coalesce(r.model_id, ''), coalesce(r.cli_account, ''), coalesce(r.accepted_login, 0), rr.id, coalesce(rr.attempt, 1), coalesce(rr.cli_ran, 0)
		FROM conversations c
		LEFT JOIN routine_runs rr ON c.origin_kind = 'routine' AND c.origin = 'routine-run:' || rr.id
		LEFT JOIN routines r ON r.id = rr.routine_id
		WHERE c.id = ?`, conversation).
		Scan(&kind, &w.Item, &w.Workspace, &w.User, &first, &latest, &provider, &w.Model, &w.Account, &w.Login, &run, &attempt, &ran)
	if errors.Is(err, sql.ErrNoRows) || err == nil && kind != turnKind {
		return unattended.Work{}, false, nil
	}
	if err != nil {
		return unattended.Work{}, false, err
	}
	w.CLI = strings.TrimPrefix(provider, providers.CLIProviderPrefix)
	sentAgain := latest.Valid && latest != first && (len(inputs) == 0 || slices.Contains(inputs, latest.Int64))
	if attempt > 1 && sentAgain {
		w.Item, w.AfterWait, w.Continues = attemptItem(run.Int64, attempt), unattended.WaitTurn(turnKind, waitItem(run.Int64, attempt-1)), ran
	}
	own := len(inputs) == 0 || !first.Valid || slices.Contains(inputs, first.Int64) || latest.Valid && slices.Contains(inputs, latest.Int64)
	return w, own, nil
}

var errNotReady = errors.New("the routines can't be asked about their coding agent turns yet")

func (t turns) Allowed(ctx context.Context, tx *sql.Tx, w unattended.Work) error {
	if t.s.login == nil || t.s.policy == nil {
		return errNotReady
	}
	run, err := t.s.codingRun(ctx, tx, w)
	if err != nil {
		return err
	}
	return t.s.withinLimit(run)
}

func (turns) Ended(ctx context.Context, tx *sql.Tx, w unattended.Work, end unattended.End) error {
	if !end.MayHaveRun {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET cli_ran = 1 WHERE id = ?`, runOf(w.Item)); err != nil || end.Confirmed {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE routine_runs SET error_code = ?, error_reason = '' WHERE id = ? AND state IN ('starting', 'running')`,
		string(apierr.CodeRoutineEffectsUnknown), runOf(w.Item))
	return err
}

func (s *Service) codingRun(ctx context.Context, tx *sql.Tx, w unattended.Work) (runRow, error) {
	run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr
		JOIN conversations c ON c.origin_kind = 'routine' AND c.origin = 'routine-run:' || rr.id
		WHERE rr.id = ? AND c.id = ? AND c.workspace_id = ? AND c.owner_id = ? AND rr.state IN ('starting', 'running')`,
		runOf(w.Item), w.Conversation, w.Workspace, w.User))
	if errors.Is(err, sql.ErrNoRows) {
		return runRow{}, ErrRunOver
	}
	if err != nil {
		return runRow{}, err
	}
	r, err := s.ownedRoutine(ctx, tx, w.Workspace, w.User, run.Routine)
	switch {
	case err != nil:
		return run, err
	case r.PausedReason == PauseAdmin:
		return run, ErrAdminPaused
	case cutShort(run.Code):
		return run, ErrRunOver
	case r.Model.Account == "" || !r.stillAccepts(run):
		return run, ErrAcceptance
	}
	return run, s.checkAcceptance(ctx, tx, w.User, r)
}

func (s *Service) oweStops(ctx context.Context, tx *sql.Tx, r Routine) error {
	return eachOpenRun(ctx, tx, r.ID, func(run runRow) error {
		var why *apierr.Error
		switch {
		case run.Acceptance == "" || cutShort(run.Code):
			return nil
		case !r.stillAccepts(run):
			why = ErrAcceptance
		case r.PausedReason == PauseAdmin:
			why = ErrAdminPaused
		default:
			return nil
		}
		code, _ := endedCode(why)
		if _, err := tx.ExecContext(ctx, `UPDATE routine_runs SET error_code = ?, error_reason = '' WHERE id = ?`, code, run.ID); err != nil {
			return err
		}
		return unattended.StopItems(ctx, tx, run.first(), string(why.Code))
	})
}

func (s *Service) oweStopsOfDeleted(ctx context.Context, tx *sql.Tx, routine int64) error {
	return eachOpenRun(ctx, tx, routine, func(run runRow) error {
		return unattended.StopItems(ctx, tx, run.first(), string(apierr.CodeRoutineRunOver))
	})
}

func eachOpenRun(ctx context.Context, tx *sql.Tx, routine int64, do func(runRow) error) error {
	open, err := ids(ctx, tx, `SELECT id FROM routine_runs WHERE routine_id = ? AND state IN ('starting', 'running')`, routine)
	if err != nil {
		return err
	}
	for _, id := range open {
		run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM routine_runs rr WHERE rr.id = ?`, id))
		if err != nil {
			return err
		}
		if err := do(run); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) withinLimit(run runRow) error {
	worked := s.clock().Sub(run.StartedAt)
	if run.waits() {
		worked = run.Worked
	}
	if worked >= RunLimit {
		return ErrRunTimedOut
	}
	return nil
}
