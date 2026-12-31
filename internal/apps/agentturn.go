package apps

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"taskto.ai/taskto/internal/agentpolicy"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	spendcap "taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/quota"
)

const (
	maxAgentTurnsPerDay   = 50
	maxAgentTurnsInFlight = 3
	agentDay              = 24 * time.Hour
	agentInFlightFor      = 10 * time.Minute
	agentWait             = time.Minute
	agentTurnMax          = 30 * time.Minute
	agentPoll             = 15 * time.Second
	maxAgentTitleName     = 150
)

const (
	turnStarting = "starting"
	turnStarted  = "started"
)

var (
	ErrAgentUnavailable  = errors.New("the agent runtime is not available")
	ErrAgentModelUnknown = errors.New("the model isn't available to the person")
	ErrAgentNotMember    = errors.New("the person is not an active member of the workspace")

	errLeaseLost = errors.New("the entry's lease was taken by another run")
)

type AgentTurn struct {
	Workspace, User, SpaceID, AppID, EffectID int64
	OriginKey, Title, Provider, ModelID       string
	Prompt                                    string
	PromptSpace                               int64
}

type AgentTurnStarted struct {
	Conversation, Submission int64
}

type AgentOutcome struct {
	Settled       bool
	Status, Reply string
}

type AgentTurns interface {
	StartAppTurn(ctx context.Context, t AgentTurn) (AgentTurnStarted, error)
	OutcomeAppTurn(ctx context.Context, t AgentTurn, conversation, submission int64, wait time.Duration) (AgentOutcome, error)
	StopAppTurn(ctx context.Context, t AgentTurn, conversation int64) error
}

func (s *Service) SetPolicy(a agentpolicy.Admitter) { s.agentPolicy = a }

func (s *Service) SetAgentTurns(t AgentTurns) {
	if t == nil {
		s.agentTurns.Store(nil)
		return
	}
	s.agentTurns.Store(&t)
}

func agentOrigin(effectID int64) string { return cardOrigin(effectID) }

type agentAdmission struct {
	workspace, space int64
	name             string
	provider, model  string
	conversation     int64
	submission       int64
	started          bool
	state, createdAt string
	refused          agentpolicy.Reason
}

func (a agentAdmission) result() map[string]any {
	return map[string]any{"workspace_id": a.workspace, "space_id": a.space, "conversation_id": a.conversation}
}

func agentLimitError(wait time.Duration) error {
	return &effectError{code: apierr.CodeAppAgentDailyLimit, wait: wait, params: apierr.Params{"per_day": maxAgentTurnsPerDay, "at_once": maxAgentTurnsInFlight}}
}

func agentUnavailable() error {
	return &effectError{code: apierr.CodeAppAgentUnavailable, wait: agentWait}
}

func (s *Service) runAgent(ctx context.Context, e effectRow) (map[string]any, error) {
	if strings.TrimSpace(e.payload.Prompt) == "" {
		return nil, refuse(apierr.CodeAppEffectInvalid)
	}
	turns := s.agentTurns.Load()
	if turns == nil {
		return nil, agentUnavailable()
	}
	adm, err := s.admitAgentTurn(ctx, e)
	if adm.refused != "" {
		agentpolicy.Refused(ctx, s.agentPolicy, adm.workspace, e.userID, adm.refused)
	}
	if err != nil {
		return nil, err
	}
	if adm.started {
		if adm.state == "done" {
			return agentResult(adm, e), nil
		}
		if adm.state == "failed" {
			if e.errCode.String == string(apierr.CodeAppAgentTimedOut) {
				return nil, refuse(apierr.CodeAppAgentTimedOut)
			}
			return nil, refuse(apierr.CodeAppAgentNoReply)
		}
		turn := AgentTurn{Workspace: adm.workspace, User: e.userID, OriginKey: agentOrigin(e.id)}
		at, err := time.Parse(timeFormat, adm.createdAt)
		if err != nil {
			return nil, err
		}
		if e.errCode.String == string(apierr.CodeAppAgentTimedOut) {
			return nil, s.stopTimedOutAgent(ctx, *turns, turn, adm.conversation, e)
		}
		out, err := (*turns).OutcomeAppTurn(ctx, turn, adm.conversation, adm.submission, 0)
		if err != nil {
			return nil, agentStartError(err)
		}
		if !out.Settled {
			if !s.clock().Before(at.Add(agentTurnMax)) {
				return nil, s.stopTimedOutAgent(ctx, *turns, turn, adm.conversation, e)
			}
			return nil, &effectError{waiting: true, wait: agentPoll}
		}
		if out.Status != "done" || strings.TrimSpace(out.Reply) == "" {
			return nil, refuse(apierr.CodeAppAgentNoReply)
		}
		return s.writeAgentReply(ctx, e, adm, out.Reply)
	}
	started, err := (*turns).StartAppTurn(ctx, AgentTurn{
		Workspace: adm.workspace, User: e.userID, SpaceID: adm.space, AppID: e.appID, EffectID: e.id,
		OriginKey: agentOrigin(e.id), Title: agentTitle(adm.name, e.recordID), Provider: adm.provider, ModelID: adm.model,
		Prompt: e.payload.Prompt, PromptSpace: e.payload.PromptSpace,
	})
	if err != nil {
		if errors.Is(err, ErrAgentModelUnknown) || errors.Is(err, ErrAgentNotMember) || isPolicyDenied(err) || isBudgetExceeded(err) || isInstanceFull(err) {
			if rerr := s.releaseAgentTurn(ctx, e.id); rerr != nil {
				return nil, rerr
			}
		}
		return nil, agentStartError(err)
	}
	adm.conversation, adm.submission = started.Conversation, started.Submission
	if err := s.write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE app_agent_turns SET state = ?, conversation_id = ?, submission_id = ?, created_at = ?
			WHERE effect_id = ? AND state = ?`, turnStarted, adm.conversation, adm.submission, s.stamp(s.clock()), e.id, turnStarting)
		return err
	}); err != nil {
		return nil, err
	}
	return nil, &effectError{waiting: true, wait: agentPoll}
}

func (s *Service) stopTimedOutAgent(ctx context.Context, turns AgentTurns, turn AgentTurn, conversation int64, e effectRow) error {
	res, err := s.db.ExecContext(ctx, `UPDATE app_effects SET error_code = ? WHERE id = ? AND state = 'running' AND lease = ?`, string(apierr.CodeAppAgentTimedOut), e.id, e.lease)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errLeaseLost
	}
	if err := turns.StopAppTurn(ctx, turn, conversation); err != nil {
		if errors.Is(err, ErrAgentUnavailable) {
			return &effectError{code: apierr.CodeAppAgentTimedOut, wait: agentWait}
		}
		return &effectError{code: apierr.CodeAppAgentTimedOut, transient: true}
	}
	return refuse(apierr.CodeAppAgentTimedOut)
}

func (s *Service) releaseAgentTurn(ctx context.Context, effectID int64) error {
	return s.write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM app_agent_turns WHERE effect_id = ? AND state = ?`, effectID, turnStarting)
		return err
	})
}

func agentStartError(err error) error {
	switch {
	case errors.Is(err, access.ErrDisabled):
		return err
	case errors.Is(err, ErrAgentUnavailable):
		return agentUnavailable()
	case errors.Is(err, ErrAgentModelUnknown):
		return refuse(apierr.CodeAppAgentNoConsent)
	case isPolicyDenied(err):
		denied, _ := agentpolicy.AsDenied(err)
		return refuse(apierr.CodeAgentPolicyModelDenied, apierr.Params{"reason": string(denied.Reason)})
	case isBudgetExceeded(err):
		exceeded, _ := spendcap.AsExceeded(err)
		return refuse(apierr.CodeBudgetExceeded, apierr.Params{"cap": exceeded.Cap, "currency": exceeded.Currency, "resets": exceeded.Resets})
	case errors.Is(err, ErrAgentNotMember):
		return refuse(apierr.CodeAppEffectAppAccess)
	case isInstanceFull(err):
		full, _ := instancelimits.AsFull(err)
		return &effectError{code: apierr.CodeInstanceTurnsBusy, wait: agentWait, params: apierr.Params{"max": full.Limit}}
	}
	return err
}

func agentTitle(app string, record int64) string {
	name := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, app)
	return fmt.Sprintf("%s · #%d", truncate(strings.Join(strings.Fields(name), " "), maxAgentTitleName), record)
}

func (s *Service) admitAgentTurn(ctx context.Context, e effectRow) (agentAdmission, error) {
	var adm agentAdmission
	err := s.write(ctx, func(tx *sql.Tx) error {
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_effects WHERE id = ? AND state = 'running' AND lease = ?)`,
			e.id, e.lease).Scan(&held); err != nil {
			return err
		}
		if !held {
			return errLeaseLost
		}
		if err := tx.QueryRowContext(ctx, `
			SELECT sp.workspace_id, a.space_id, a.name FROM apps a JOIN spaces sp ON sp.id = a.space_id WHERE a.id = ?`, e.appID).
			Scan(&adm.workspace, &adm.space, &adm.name); errors.Is(err, sql.ErrNoRows) {
			return refuse(apierr.CodeAppEffectAppAccess)
		} else if err != nil {
			return err
		}
		prior, found, err := readAgentTurn(ctx, tx, e.id)
		if err != nil {
			return err
		}
		if found && prior.state != turnStarting {
			adm.started, adm.conversation, adm.submission = true, prior.conversation, prior.submission
			adm.state, adm.createdAt = prior.state, prior.createdAt
			return nil
		}
		if err := s.authorizeAppOn(ctx, tx, s.access.On(tx), e, 0); err != nil {
			return err
		}
		if reason, err := s.admitAgentSpace(ctx, tx, adm.workspace, adm.space); err != nil {
			adm.refused = reason
			return err
		}
		consent, err := readAgentConsent(ctx, tx, e.appID, e.userID)
		if err != nil {
			return err
		}
		if !consent.Granted || strings.HasPrefix(consent.Provider, providers.CLIProviderPrefix) || providers.IsComputer(consent.Provider) ||
			found && (prior.provider != consent.Provider || prior.model != consent.ModelID) {
			return refuse(apierr.CodeAppAgentNoConsent)
		}
		switch err := agentpolicy.ProbeUsableModel(ctx, agentpolicy.On(s.agentPolicy, tx), e.userID, adm.workspace, consent.Provider, consent.ModelID); {
		case errors.Is(err, agentpolicy.ErrModelUnusable):
			return refuse(apierr.CodeAppAgentNoConsent)
		case err != nil:
			if denied, ok := agentpolicy.AsDenied(err); ok {
				adm.refused = denied.Reason
			}
			return agentStartError(err)
		}
		adm.provider, adm.model = consent.Provider, consent.ModelID
		if err := s.checkAgentLimits(ctx, tx, e); err != nil {
			return err
		}
		if found {
			return nil
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO app_agent_turns (effect_id, app_id, record_id, user_id, provider, model_id, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			e.id, e.appID, e.recordID, e.userID, adm.provider, adm.model, turnStarting, s.stamp(s.clock()))
		return err
	})
	return adm, err
}

type agentTurnRow struct {
	state, provider, model, createdAt string
	conversation                      int64
	submission                        int64
}

func readAgentTurn(ctx context.Context, q queryer, effectID int64) (agentTurnRow, bool, error) {
	var t agentTurnRow
	var conversation, submission sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT state, provider, model_id, conversation_id, submission_id, created_at FROM app_agent_turns WHERE effect_id = ?`,
		effectID).Scan(&t.state, &t.provider, &t.model, &conversation, &submission, &t.createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return agentTurnRow{}, false, nil
	}
	t.conversation, t.submission = conversation.Int64, submission.Int64
	return t, err == nil, err
}

func (s *Service) checkAgentLimits(ctx context.Context, tx *sql.Tx, e effectRow) error {
	t := s.clock()
	var today int
	var oldest sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT count(*), min(created_at) FROM app_agent_turns WHERE user_id = ? AND effect_id <> ? AND created_at > ?`,
		e.userID, e.id, s.stamp(t.Add(-agentDay))).Scan(&today, &oldest); err != nil {
		return err
	}
	if today >= maxAgentTurnsPerDay {
		wait := agentWait
		if at, err := time.Parse(timeFormat, oldest.String); err == nil {
			wait = max(at.Add(agentDay).Sub(t), time.Second)
		}
		return agentLimitError(wait)
	}
	var running int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM app_agent_turns WHERE user_id = ? AND effect_id <> ? AND state IN (?, ?) AND created_at > ?`,
		e.userID, e.id, turnStarting, turnStarted, s.stamp(t.Add(-agentInFlightFor))).Scan(&running); err != nil {
		return err
	}
	if running >= maxAgentTurnsInFlight {
		return agentLimitError(agentWait)
	}
	return nil
}

func agentResult(a agentAdmission, e effectRow) map[string]any {
	r := a.result()
	r["field"] = e.payload.ResultField
	return r
}

func (s *Service) admitAgentSpace(ctx context.Context, tx *sql.Tx, workspace, space int64) (agentpolicy.Reason, error) {
	if s.agentPolicy == nil {
		return "", fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	d, err := agentpolicy.On(s.agentPolicy, tx).Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindSpaceAccess, Space: space})
	if err != nil {
		return "", fmt.Errorf("reading the agent policy: %w", err)
	}
	if !d.Allowed {
		return d.Reason, refuse(apierr.CodeAgentSpaceDenied)
	}
	return "", nil
}

func (s *Service) writeAgentReply(ctx context.Context, e effectRow, a agentAdmission, reply string) (map[string]any, error) {
	result := agentResult(a, e)
	var refused agentpolicy.Reason
	err := s.write(ctx, func(tx *sql.Tx) error {
		var held bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_effects WHERE id = ? AND state = 'running' AND lease = ?)`, e.id, e.lease).Scan(&held); err != nil {
			return err
		}
		if !held {
			return errLeaseLost
		}
		prior, found, err := readAgentTurn(ctx, tx, e.id)
		if err != nil {
			return err
		}
		if !found {
			return errLeaseLost
		}
		if prior.state == "done" {
			return nil
		}
		if prior.state != "started" {
			return errLeaseLost
		}
		if err := s.authorizeAppOn(ctx, tx, s.access.On(tx), e, a.space); err != nil {
			return err
		}
		reason, err := s.admitAgentSpace(ctx, tx, a.workspace, a.space)
		if err != nil {
			refused = reason
			return err
		}
		var newer bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM app_agent_turns t JOIN app_effects x ON x.id = t.effect_id WHERE t.app_id = ? AND t.record_id = ? AND t.effect_id > ? AND t.state = 'done' AND json_extract(x.payload, '$.result_field') = ?)`, e.appID, e.recordID, e.id, e.payload.ResultField).Scan(&newer); err != nil {
			return err
		}
		if newer {
			result["superseded"] = true
		} else {
			_, err := s.systemWriteTx(ctx, tx, SystemWrite{Actor: SystemActor{Kind: SystemKindAgent, ID: e.id}, SpaceID: a.space, AppID: e.appID, RecordID: e.recordID, Action: "agent.replied"}, func(def Definition, _ map[string]any) (systemDecision, error) {
				f, ok := def.Collection.field(e.payload.ResultField)
				if !ok || f.Type != TypeString {
					return systemDecision{}, ErrSystemField
				}
				return systemDecision{set: map[string]any{e.payload.ResultField: cutRunes(reply, f.MaxLength)}, declared: []string{e.payload.ResultField}}, nil
			})
			if err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE app_agent_turns SET state = 'done', finished_at = ? WHERE effect_id = ? AND state = 'started'`, s.stamp(s.clock()), e.id)
		return err
	})
	if refused != "" {
		agentpolicy.Refused(ctx, s.agentPolicy, a.workspace, e.userID, refused)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, refuse(apierr.CodeAppEffectRecordGone)
	case errors.Is(err, ErrOffline), errors.Is(err, ErrReadOnly):
		return nil, refuse(apierr.CodeAppEffectAppOffline)
	case errors.Is(err, ErrNotPublished), errors.Is(err, ErrSystemField), errors.Is(err, ErrInvalid), errors.Is(err, ErrFull):
		return nil, refuse(apierr.CodeAppEffectInvalid)
	case errors.Is(err, quota.ErrExceeded):
		return nil, refuse(apierr.CodeAppEffectQuota)
	case err != nil:
		return nil, err
	}
	return result, nil
}

func isBudgetExceeded(err error) bool {
	_, exceeded := spendcap.AsExceeded(err)
	return exceeded
}

func isInstanceFull(err error) bool {
	_, full := instancelimits.AsFull(err)
	return full
}

func isPolicyDenied(err error) bool {
	_, denied := agentpolicy.AsDenied(err)
	return denied
}
