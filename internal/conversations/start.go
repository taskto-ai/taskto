package conversations

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/suspension"
)

type Origin struct {
	Kind                      string
	Key                       string
	SpaceID, AppID, RoutineID int64
}

type Start struct {
	Workspace      int64
	User           int64
	AgentProfileID int64
	Origin         Origin
	Title          string
	Model          agentrt.ModelRef
	Prompt         string
	PromptSpace    int64
	Tools          bool
	Private        bool
	parentID       int64
	effort         string
	round          int64
	fromOwner      bool
	delegated      bool
	Guard          func(ctx context.Context, tx *sql.Tx) error
}

type Started struct {
	Conversation Conversation
	Submission   int64
}

type Ref struct {
	Workspace    int64
	User         int64
	Conversation int64
	OriginKey    string
}

type TurnResult string

const (
	TurnOK              TurnResult = "ok"
	TurnFailed          TurnResult = "failed"
	TurnLoginRequired   TurnResult = "login_required"
	TurnLimit           TurnResult = "limit"
	TurnStopped         TurnResult = "stopped"
	TurnApprovalExpired TurnResult = "approval_expired"
	TurnEffectsUnknown  TurnResult = "effects_unknown"
)

func settledOutcome(status, reason, recorded string) Outcome {
	out := Outcome{Settled: true, Status: status, Result: TurnFailed}
	switch result := TurnResult(recorded); {
	case reason == "aborted":
		out.Result = TurnStopped
	case result == TurnLoginRequired || result == TurnLimit || result == TurnStopped || result == TurnApprovalExpired || result == TurnEffectsUnknown:
		out.Result = result
	case status == "done" && (result == "" || result == TurnOK):
		out.Result = TurnOK
	}
	return out
}

func (out Outcome) Succeeded() bool {
	return out.Settled && out.Status == "done" && (out.Result == TurnOK || out.Result == "")
}

type Outcome struct {
	Result  TurnResult
	Limit   *LimitWait
	Settled bool
	Status  string
	Reply   string
}

var (
	ErrNotMember    = errors.New("the user is not an active member of the workspace")
	ErrModelUnknown = errors.New("the model provider isn't available to the user")
	ErrOrigin       = errors.New("the origin key is invalid or already belongs to another conversation")
	ErrTitle        = errors.New("the title must be up to 200 printable characters")
	ErrArchived     = errors.New("the conversation is archived: unarchive it first")
)

func (s *Service) Start(ctx context.Context, st Start) (Started, error) {
	if st.Origin.Kind == "child" {
		return Started{}, ErrOrigin
	}
	return s.start(ctx, st)
}

func (s *Service) start(ctx context.Context, st Start) (Started, error) {
	if s.agent == nil {
		return Started{}, s.runtimeOffError(ctx, st)
	}
	if err := validOrigin(st.Origin); err != nil {
		return Started{}, err
	}
	if strings.TrimSpace(st.Prompt) == "" || !utf8.ValidString(st.Prompt) {
		return Started{}, errors.New("the prompt must not be empty")
	}
	title, titleOK := cleanTitle(st.Title)
	if !titleOK {
		return Started{}, ErrTitle
	}
	st.Title = title
	if (st.Model.Provider == "") != (st.Model.ModelID == "") {
		return Started{}, errors.New("the model must include both provider and model id")
	}
	if providers.IsComputer(st.Model.Provider) && st.Origin.Kind != "routine" {
		return Started{}, ErrModelUnknown
	}
	if st.Model.Provider != "" {
		if err := s.usableModel(ctx, st.User, st.Workspace, st.Model.Provider, st.Model.ModelID); err != nil {
			return Started{}, err
		}
	}
	if err := s.activeMember(ctx, s.db, st.Workspace, st.User); err != nil {
		return Started{}, err
	}
	if st.Model.Provider == "" {
		model, err := s.defaultModel(ctx, st.Workspace, st.User)
		if err != nil {
			return Started{}, err
		}
		st.Model = model
	}
	claim, err := s.claimOrigin(ctx, st)
	if err != nil {
		return Started{}, err
	}
	conversation, rt, held := claim.conversation, claim.rt, claim.held
	submitting := false
	defer func() {
		if !submitting {
			held.Release(ctx)
		}
	}()
	cited, err := s.citesPrivateFiles(ctx, st.Workspace, st.User, st.Prompt)
	if err != nil {
		return Started{}, err
	}
	release, err := s.holdForStart(ctx, conversation.ID)
	if err != nil {
		return Started{}, err
	}
	defer release()
	if err := s.stillEligible(ctx, s.db, st, conversation); err != nil {
		return Started{}, err
	}
	in := agentrt.Input{Unattended: st.Origin.Kind == "routine" || st.Origin.Kind == "child", Content: st.Prompt, RequestID: originRequestID(st.Origin.Key, st.round)}
	coding := st.Origin.Kind == "child" && isCLIProvider(st.Model.Provider)
	switch {
	case coding:
		in.Capability = s.childCLICapability(conversation.ID, conversation.agentID, st.round)
	case st.delegated && s.childCapability != nil:
		in.Capability = s.childCapability(conversation.ID, conversation.agentID, st.round)
	}
	if in.DeniedClasses, err = s.deniedToolClasses(ctx, conversation.WorkspaceID); err != nil {
		return Started{}, err
	}
	in.HiddenTools = []string{memoryTool}
	if st.round > 1 {
		if st.fromOwner {
			data, err := json.Marshal(inputData{V: 1, Author: st.User})
			if err != nil {
				return Started{}, err
			}
			in.Entry = &agentrt.InputEntry{Kind: "taskto.input", Data: data}
		}
	}
	if st.Private {
		data, err := json.Marshal(inputData{V: 1, Author: st.User, Private: true, ByServer: true})
		if err != nil {
			return Started{}, err
		}
		in.Entry = &agentrt.InputEntry{Kind: "taskto.input", Data: data}
	}
	if s.userLanguage != nil {
		in.Language = s.userLanguage(ctx, st.User)
	}
	if s.userToday != nil {
		in.Today = s.userToday(ctx, st.User)
	}
	if st.Tools && s.capability != nil {
		in.Capability = s.capability(conversation.ID, conversation.agentID)
	}
	model, modelErr := rt.Model(ctx, conversation.agentID)
	if coding && modelErr != nil {
		return Started{}, runtimeError(ctx, modelErr)
	}
	if coding && model.ModelRef != st.Model {
		return Started{}, ErrModelUnknown
	}
	if err := s.admitModel(ctx, st.User, conversation.WorkspaceID, model.ModelRef); err != nil {
		return Started{}, err
	}
	if err := s.startUsageMarkFor(ctx, rt, st, conversation); err != nil {
		if errors.Is(err, errNotFound) {
			return Started{}, err
		}
		return Started{}, runtimeError(ctx, err)
	}
	if err := s.admit(ctx, st, conversation, cited); err != nil {
		return Started{}, err
	}
	principal := Principal{Conversation: conversation.ID, AgentConversation: conversation.agentID, Workspace: conversation.WorkspaceID, User: st.User}
	if err := s.guideInput(forModel(ctx, model.Provider), principal, st.Tools && s.capability != nil, &in); err != nil {
		return Started{}, err
	}
	if in.Effort, err = s.effortNow(ctx, conversation.ID); err != nil {
		return Started{}, err
	}
	if !claim.reserved || claim.model != model.ModelRef {
		held.Release(ctx)
		if held, err = s.reserveTurn(ctx, principal, model.ModelRef); err != nil {
			return Started{}, err
		}
	}
	if err := s.markHasMessages(ctx, conversation.ID, conversation.agentID); err != nil {
		return Started{}, err
	}
	if cited || st.Private {
		marked, err := markPrivate(ctx, s.db, principal, true)
		if err != nil {
			return Started{}, err
		}
		if !marked {
			return Started{}, cmp.Or(s.stillEligible(ctx, s.db, st, conversation), ErrCitesPrivateFile)
		}
	}
	admitBy := time.Now().Add(s.admitLimit)
	submitCtx, cancel := context.WithDeadline(ctx, admitBy)
	defer cancel()
	submitting = true
	sent, err := submitInput(submitCtx, rt, conversation.agentID, in)
	if err != nil {
		if definitelyRefused(err) {
			held.Release(ctx)
		} else {
			held.Unknown(ctx)
		}
		s.settleAdmission(err, admitBy)
		return Started{}, runtimeError(ctx, err)
	}
	submission := sent.SubmissionID
	if err := s.recordSubmission(context.WithoutCancel(ctx), conversation.ID, conversation.agentID, submission, sent.Created); err != nil {
		return Started{}, err
	}
	s.markWhenSettled(rt, principal, model.Provider, submission, held)
	return Started{Conversation: conversation, Submission: submission}, nil
}

func originRequestID(key string, round int64) string {
	if round > 1 {
		return fmt.Sprintf("origin:%s:%d", key, round)
	}
	return "origin:" + key
}

func (s *Service) holdForStart(ctx context.Context, conversation int64) (func(), error) {
	held, cancel := context.WithTimeout(ctx, s.admitLimit)
	defer cancel()
	release, err := s.gate.Use(held, conversation)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrRuntimeDown
	}
	return release, nil
}

func (s *Service) RuntimeOff() bool { return s.agent == nil }

func (s *Service) runtimeOffError(ctx context.Context, st Start) error {
	var claimed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE origin = ?)`, st.Origin.Key).Scan(&claimed)
	if err != nil {
		return errors.Join(ErrRuntimeDown, err)
	}
	if claimed {
		return ErrRuntimeDown
	}
	return ErrRuntimeOff
}

func (st Start) runtimeCreationKey() string {
	if st.AgentProfileID == 0 {
		return "origin:" + st.Origin.Key
	}
	choice := fmt.Sprintf("%d:%d:%d:%q:%q:%q", st.Workspace, st.User, st.AgentProfileID,
		st.Model.Provider, st.Model.ModelID, st.Model.Account)
	return fmt.Sprintf("profile:%s:%x", st.Origin.Key, sha256.Sum256([]byte(choice)))
}

type startClaim struct {
	conversation Conversation
	rt           Runtime
	reserved     bool
	model        agentrt.ModelRef
	held         *budgets.Reservation
}

func (s *Service) claimOrigin(ctx context.Context, st Start) (startClaim, error) {
	unlock, err := s.lockOrigin(ctx, st.Origin.Key)
	if err != nil {
		return startClaim{}, err
	}
	defer unlock()
	conversation, err := s.findOrigin(ctx, st)
	missing := errors.Is(err, sql.ErrNoRows)
	if err != nil && !missing {
		return startClaim{}, err
	}
	if missing && st.AgentProfileID != 0 {
		if err := agentprofiles.CheckSelection(ctx, s.db, st.Workspace, st.User, st.AgentProfileID); err != nil {
			return startClaim{}, err
		}
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return startClaim{}, err
	}
	if !missing {
		return startClaim{conversation: conversation, rt: rt}, nil
	}
	return s.createClaimed(ctx, st, rt)
}

func (s *Service) createClaimed(ctx context.Context, st Start, rt Runtime) (startClaim, error) {
	agentID, err := rt.CreateConversationKeyed(ctx, st.Model, st.runtimeCreationKey())
	if err != nil {
		return startClaim{}, createError(ctx, err)
	}
	model, _ := rt.Model(ctx, agentID)
	held, err := s.reserveNew(ctx, st, model.ModelRef)
	if err != nil {
		s.purgeUnowned(context.WithoutCancel(ctx), rt, agentID)
		return startClaim{}, err
	}
	conversation, err := s.insertWithOrigin(ctx, st, agentID)
	if err != nil {
		held.Release(ctx)
		if st.AgentProfileID != 0 && errors.Is(err, agentprofiles.ErrNotFound) {
			s.purgeUnowned(context.WithoutCancel(ctx), rt, agentID)
		}
		return startClaim{}, err
	}
	return startClaim{conversation: conversation, rt: rt, reserved: true, model: model.ModelRef, held: held}, nil
}

func (s *Service) reserveNew(ctx context.Context, st Start, model agentrt.ModelRef) (*budgets.Reservation, error) {
	if err := s.admitModel(ctx, st.User, st.Workspace, model); err != nil {
		return nil, err
	}
	return s.reserveTurn(ctx, Principal{Workspace: st.Workspace, User: st.User}, model)
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) activeMember(ctx context.Context, q rowQuerier, workspace, user int64) error {
	var disabled bool
	err := q.QueryRowContext(ctx, `SELECT u.disabled_at IS NOT NULL OR `+suspension.PendingSQL(`m.workspace_id`)+` FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = ? AND m.user_id = ?`, workspace, user).Scan(&disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotMember
	}
	if err != nil {
		return err
	}
	if disabled {
		return access.ErrDisabled
	}
	return nil
}

const claimedRow = `c.trashed_at IS NULL AND c.id = ? AND c.workspace_id = ? AND c.owner_id = ? AND c.agent_id = ? AND c.origin = ? AND c.origin_kind = ?
	AND c.origin_space_id IS ? AND c.origin_app_id IS ? AND c.origin_routine_id IS ?`

func claimedArgs(st Start, c Conversation) []any {
	return []any{c.ID, st.Workspace, st.User, c.agentID, st.Origin.Key, st.Origin.Kind,
		nullableID(st.Origin.SpaceID), nullableID(st.Origin.AppID), nullableID(st.Origin.RoutineID)}
}

func (s *Service) claimedUsageMark(ctx context.Context, st Start, c Conversation) (sql.NullInt64, error) {
	var mark sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT c.usage_mark FROM conversations c WHERE `+claimedRow, claimedArgs(st, c)...).Scan(&mark)
	if errors.Is(err, sql.ErrNoRows) {
		return mark, errNotFound
	}
	return mark, err
}

func (s *Service) startUsageMarkFor(ctx context.Context, rt Runtime, st Start, c Conversation) error {
	mark, err := s.claimedUsageMark(ctx, st, c)
	if err != nil || mark.Valid {
		return err
	}
	cursor, err := s.entryCursor(ctx, rt, c.agentID)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE conversations AS c SET usage_mark = ? WHERE `+claimedRow+` AND c.usage_mark IS NULL`,
		append([]any{cursor}, claimedArgs(st, c)...)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	_, err = s.claimedUsageMark(ctx, st, c)
	return err
}

func (s *Service) admit(ctx context.Context, st Start, c Conversation, cited bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.stillEligible(ctx, tx, st, c); err != nil {
		return err
	}
	if cited {
		var others bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_members WHERE conversation_id = ?)`, c.ID).Scan(&others); err != nil {
			return err
		}
		if others {
			return ErrCitesPrivateFile
		}
	}
	if st.Guard != nil {
		if err := st.Guard(ctx, tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) stillEligible(ctx context.Context, q rowQuerier, st Start, c Conversation) error {
	var archived, member, disabled bool
	err := q.QueryRowContext(ctx, `SELECT c.archived_at IS NOT NULL, m.user_id IS NOT NULL, COALESCE(u.disabled_at IS NOT NULL, 0) OR `+suspension.PendingSQL(`c.workspace_id`)+`
		FROM conversations c
		LEFT JOIN memberships m ON m.workspace_id = c.workspace_id AND m.user_id = c.owner_id
		LEFT JOIN users u ON u.id = c.owner_id
		WHERE `+claimedRow, claimedArgs(st, c)...).
		Scan(&archived, &member, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	switch {
	case !member:
		return ErrNotMember
	case disabled:
		return access.ErrDisabled
	case archived:
		return ErrArchived
	}
	return nil
}

func validOrigin(origin Origin) error {
	if origin.Kind != "app" && origin.Kind != "routine" && origin.Kind != "child" || len(origin.Key) == 0 || len(origin.Key) > 100 {
		return ErrOrigin
	}
	for _, c := range []byte(origin.Key) {
		if c < 0x20 || c > 0x7e {
			return ErrOrigin
		}
	}
	return nil
}

func (s *Service) findOrigin(ctx context.Context, st Start) (Conversation, error) {
	var owner int64
	row := s.db.QueryRowContext(ctx, `SELECT owner_id, `+columns+` FROM conversations WHERE origin = ?`, st.Origin.Key)
	c, err := scan(ownerFirst{row: row, owner: &owner})
	if err != nil {
		return Conversation{}, err
	}
	c.Role, c.Owner.ID = RoleOwner, owner
	if owner != st.User || c.WorkspaceID != st.Workspace || c.Origin == nil || c.Origin.Kind != st.Origin.Kind ||
		c.Origin.SpaceID != st.Origin.SpaceID || c.Origin.AppID != st.Origin.AppID || c.Origin.RoutineID != st.Origin.RoutineID {
		return Conversation{}, ErrOrigin
	}
	return c, nil
}

type ownerFirst struct {
	row   interface{ Scan(...any) error }
	owner *int64
}

func (o ownerFirst) Scan(dest ...any) error {
	return o.row.Scan(append([]any{o.owner}, dest...)...)
}

func (s *Service) insertClaimed(ctx context.Context, st Start, agentID int64) (Conversation, error) {
	cited, err := s.citesPrivateFiles(ctx, st.Workspace, st.User, st.Title)
	if err != nil {
		return Conversation{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Conversation{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.activeMember(ctx, tx, st.Workspace, st.User); err != nil {
		return Conversation{}, err
	}
	if st.Guard != nil {
		if err := st.Guard(ctx, tx); err != nil {
			return Conversation{}, err
		}
	}
	c, err := scan(tx.QueryRowContext(ctx, `INSERT INTO conversations
		(id, workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_space_id, origin_app_id, origin_routine_id, effort)
		VALUES ((SELECT id FROM next_conversation), ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, '')) ON CONFLICT (origin) DO NOTHING RETURNING `+columns,
		st.Workspace, st.User, agentID, st.Title, st.Origin.Key, st.Origin.Kind, nullableID(st.Origin.SpaceID),
		nullableID(st.Origin.AppID), nullableID(st.Origin.RoutineID), st.effort))
	if err != nil {
		return Conversation{}, err
	}
	switch {
	case st.AgentProfileID != 0:
		err = agentprofiles.Capture(ctx, tx, st.Workspace, st.User, c.ID, st.AgentProfileID)
	case st.parentID != 0:
		err = inheritAgent(ctx, tx, st.parentID, c.ID)
	}
	if err == nil && st.parentID != 0 {
		err = inheritContentMarks(ctx, tx, st.parentID, c.ID)
	}
	if err == nil {
		err = notePrivateApp(ctx, tx, c.ID, st)
	}
	if err == nil {
		err = markCited(ctx, tx, c.ID, cited)
	}
	if err != nil {
		return Conversation{}, err
	}
	c.Role, c.Owner.ID = RoleOwner, st.User
	return c, tx.Commit()
}

func (s *Service) insertWithOrigin(ctx context.Context, st Start, agentID int64) (Conversation, error) {
	c, err := s.insertClaimed(ctx, st, agentID)
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, err
	}
	c, err = s.findOrigin(ctx, st)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Conversation{}, ErrOrigin
		}
		return Conversation{}, err
	}
	return c, nil
}

func nullableID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (s *Service) startRuntime(ctx context.Context) (Runtime, error) {
	if s.agent == nil {
		return nil, ErrRuntimeDown
	}
	callCtx, cancel := context.WithTimeout(ctx, s.readyWait)
	defer cancel()
	rt, err := s.agent(callCtx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRuntimeDown, err)
	}
	return rt, nil
}

func createError(ctx context.Context, err error) error {
	var status *agentrt.StatusError
	if errors.As(err, &status) && status.Code == http.StatusBadRequest && status.Reason == "unknown_model" {
		return ErrModelUnknown
	}
	return runtimeError(ctx, err)
}

func runtimeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var status *agentrt.StatusError
	if errors.As(err, &status) && status.Code == http.StatusNotFound {
		return ErrGone
	}
	return fmt.Errorf("%w: %w", ErrRuntimeDown, err)
}

func (s *Service) Outcome(ctx context.Context, ref Ref, submission int64, wait time.Duration) (Outcome, error) {
	if s.agent == nil {
		return Outcome{}, ErrRuntimeDown
	}
	agentConversation, err := s.agentConversation(ctx, ref, sql.NullInt64{Int64: submission, Valid: true})
	if err != nil {
		return Outcome{}, err
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return Outcome{}, err
	}
	if wait == 0 {
		return s.pollOutcome(ctx, rt, agentConversation, submission)
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	settled, err := rt.Wait(waitCtx, submission)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return Outcome{Settled: false}, nil
		}
		return Outcome{}, runtimeError(ctx, err)
	}
	if settled.ConversationID != 0 && settled.ConversationID != agentConversation {
		return Outcome{}, ErrGone
	}
	messagesCtx, messagesCancel := context.WithTimeout(ctx, s.exportTimeout)
	defer messagesCancel()
	out := settledOutcome(settled.Status, settled.Reason, settled.Outcome)
	if settled.Outcome == "" && settled.Status == "unanswered" && settled.Reason == "model_error" && strings.HasPrefix(ref.OriginKey, "routine-run:") {
		out.Limit = s.routineLimit(messagesCtx, rt, ref, agentConversation, submission, settled.Detail)
	}
	msgs, err := rt.Messages(messagesCtx, agentConversation)
	if err != nil {
		return out, nil
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" {
			out.Reply = msgs[i].Text
			break
		}
	}
	return out, nil
}

func (s *Service) pollOutcome(ctx context.Context, rt Runtime, conversation, submission int64) (Outcome, error) {
	callCtx, cancel := context.WithTimeout(ctx, min(s.exportTimeout, 2*time.Second))
	defer cancel()
	state, err := rt.SubmissionStatus(callCtx, submission)
	if err != nil {
		return Outcome{}, runtimeError(ctx, err)
	}
	if state.ConversationID != conversation {
		return Outcome{}, errNotFound
	}
	switch state.Status {
	case "queued", "placed":
		return Outcome{}, nil
	case "unanswered":
		return settledOutcome(state.Status, state.Reason, state.Outcome), nil
	case "done":
	default:
		return Outcome{}, fmt.Errorf("%w: %w: invalid submission status", ErrRuntimeDown, errSubmissionState)
	}
	if state.Answer <= 0 {
		return Outcome{}, fmt.Errorf("%w: %w: settled submission has no answer entry", ErrRuntimeDown, errSubmissionState)
	}
	raw, err := rt.Entries(callCtx, conversation, state.Answer+1, 1)
	if err != nil {
		return Outcome{}, runtimeError(ctx, err)
	}
	var page replyPage
	if err := json.Unmarshal(raw, &page); err != nil {
		return Outcome{}, runtimeError(ctx, err)
	}
	if len(page.Entries) != 1 || page.Entries[0].ID != state.Answer {
		return Outcome{}, fmt.Errorf("%w: %w: answer entry is missing", ErrRuntimeDown, errSubmissionState)
	}
	out := settledOutcome(state.Status, state.Reason, state.Outcome)
	for _, m := range page.Entries[0].Model {
		if m.Role == "assistant" {
			out.Reply = textOf(m.Content)
		}
	}
	return out, nil
}

func (s *Service) Stop(ctx context.Context, ref Ref) error {
	if s.agent == nil {
		return ErrRuntimeDown
	}
	agentConversation, err := s.agentConversation(ctx, ref, sql.NullInt64{})
	if err != nil {
		return err
	}
	if err := s.stopChildren(ctx, Principal{User: ref.User, Workspace: ref.Workspace, Conversation: ref.Conversation, AgentConversation: agentConversation}); err != nil {
		return err
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return err
	}
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
	defer cancel()
	if err := rt.Abort(stopCtx, agentConversation); err != nil {
		return runtimeError(ctx, err)
	}
	return nil
}

func (s *Service) recordSubmission(ctx context.Context, id, agentID, submission int64, created bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE conversations SET origin_submission = ?1, has_messages = 1,
		completed = CASE WHEN ?2 AND origin_submission IS NOT ?1 THEN 0 ELSE completed END,
		updated_at = CASE WHEN ?2 OR completed = 0 THEN strftime('%Y-%m-%dT%H:%M:%fZ', 'now') ELSE updated_at END
		WHERE id = ?3 AND agent_id = ?4`, submission, created, id, agentID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, errNotFound)
	}
	return nil
}

func (s *Service) agentConversation(ctx context.Context, ref Ref, submission sql.NullInt64) (int64, error) {
	var agentConversation int64
	err := s.db.QueryRowContext(ctx, `SELECT agent_id FROM conversations
		WHERE trashed_at IS NULL AND id = ? AND workspace_id = ? AND owner_id = ? AND origin = ? AND (? IS NULL OR origin_submission = ? OR EXISTS (
 SELECT 1 FROM routine_runs rr WHERE rr.conversation_id=conversations.id AND conversations.origin='routine-run:'||rr.id
 AND rr.state='running' AND (rr.wait_count>0 OR rr.attempt>1) AND rr.submission_id=?))`,
		ref.Conversation, ref.Workspace, ref.User, ref.OriginKey, submission, submission, submission).Scan(&agentConversation)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotFound
	}
	return agentConversation, err
}
