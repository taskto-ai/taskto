package conversations

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/providers"
)

type AssistantPrompt struct {
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Effort   string `json:"effort"`
	Account  string `json:"account,omitempty"`

	Attachments []AssistantFile `json:"attachments,omitempty"`
}

func (p AssistantPrompt) ref() agentrt.ModelRef {
	return agentrt.ModelRef{Provider: p.Provider, ModelID: p.Model, Account: p.Account}
}

type AssistantResult struct {
	Request       int64            `json:"request_id,omitempty"`
	Conversation  int64            `json:"conversation_id,omitempty"`
	State         string           `json:"state"`
	Conversations []AssistantChild `json:"conversations,omitempty"`
}

var ErrAssistantRequest = errors.New("invalid assistant request")

func (s *Service) AssistantOpen(ctx context.Context, a auth.AssistantClient, p AssistantPrompt) (AssistantResult, error) {
	g := a.Token.Assistant
	if g == nil || (g.Open != "ask" && g.Open != "automatic") {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	title, ok := cleanTitle(p.Title)
	if !ok || strings.TrimSpace(p.Prompt) == "" || len(p.Prompt) > 16<<10 || (p.Model == "") != (p.Provider == "") || len(p.Model) > maxRefLen || len(p.Provider) > maxRefLen ||
		p.Effort != "" && !validEffort(p.Effort) || p.Account != "" && (len(p.Account) > maxAccountLen || !isCLIProvider(p.Provider) || !g.ProposesAccounts()) {
		return AssistantResult{}, ErrAssistantRequest
	}
	if err := s.assistantModel(ctx, a.User, a.Token.WorkspaceID, p.Provider, p.Model); err != nil {
		return AssistantResult{}, err
	}
	cli := isCLIProvider(p.Provider)
	if cli {
		if len(p.Attachments) > 0 {
			return AssistantResult{}, ErrAssistantCLIFiles
		}
		if err := s.admitAssistantCLI(ctx, a, p); err != nil {
			return AssistantResult{}, err
		}
	}
	p.Title = title
	if p.Effort == "default" {
		p.Effort = ""
	}
	if cli || g.Open == "ask" {
		if _, err := s.assistantFiles(ctx, a, p.Attachments); err != nil {
			return AssistantResult{}, err
		}
		return s.askAssistant(ctx, a, p)
	}
	return s.startAssistant(ctx, a, p, 0, 0)
}

func (s *Service) startAssistant(ctx context.Context, a auth.AssistantClient, p AssistantPrompt, request, item int64) (AssistantResult, error) {
	if err := a.Check(ctx, nil); err != nil {
		return AssistantResult{}, err
	}
	if _, err := s.assistantFiles(ctx, a, p.Attachments); err != nil {
		return AssistantResult{}, err
	}
	model := p.ref()
	if model.Provider == "" {
		var err error
		if model, err = s.assistantDefault(ctx, a.Token.WorkspaceID, a.User); err != nil {
			return AssistantResult{}, err
		}
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return AssistantResult{}, err
	}
	agent, err := rt.CreateConversationOn(ctx, model)
	if err != nil {
		return AssistantResult{}, createError(ctx, err)
	}
	id, err := s.insertAssistant(ctx, a, p, request, item, agent)
	if err != nil {
		return AssistantResult{}, err
	}
	out, err := s.assistantTurn(ctx, a, rt, id, assistantInput{prompt: p.Prompt, files: p.Attachments, first: true})
	if err != nil && item > 0 {
		s.failBatchItem(ctx, item)
	}
	return out, err
}

func (s *Service) insertAssistant(ctx context.Context, a auth.AssistantClient, p AssistantPrompt, request, item, agent int64) (int64, error) {
	cited, err := s.citesPrivateFiles(ctx, a.Token.WorkspaceID, a.User, p.Title)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return 0, err
	}
	t := a.Token
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO conversations(id,workspace_id,owner_id,agent_id,title,usage_mark,tools_held,effort)
 VALUES((SELECT id FROM next_conversation),?,?,?,?,0,1,nullif(?,'')) RETURNING id`, t.WorkspaceID, a.User, agent, p.Title, p.Effort).Scan(&id)
	if err != nil {
		return 0, err
	}
	if err := markCited(ctx, tx, id, cited); err != nil {
		return 0, err
	}
	switch cli := assistantCLI(p.Provider); {
	case isCLIProvider(p.Provider):
		if cli == "" || request == 0 || !asksForCLIs(t.Assistant) {
			return 0, auth.ErrTokenInvalid
		}
		err = bindAssistantRequest(ctx, tx, t, request, id, cli)
	case item > 0:
		err = s.bindBatchItem(ctx, tx, t, item, id)
	case request == 0 && t.Assistant.Open == "automatic":
		_, err = tx.ExecContext(ctx, `INSERT INTO assistant_starts(token_id,revision,conversation_id,state) VALUES(?,?,?,'starting')`, t.ID, t.ScopeRevision, id)
	case request > 0 && t.Assistant.Open == "ask":
		err = bindAssistantRequest(ctx, tx, t, request, id, "")
	default:
		return 0, auth.ErrTokenInvalid
	}
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func bindAssistantRequest(ctx context.Context, tx *sql.Tx, t auth.Token, request, conversation int64, cli string) error {
	return tx.QueryRowContext(ctx, `UPDATE assistant_starts SET conversation_id=?,state='starting',accepted_cli=nullif(?,'') WHERE id=? AND token_id=? AND revision=?
 AND state='pending' AND conversation_id IS NULL AND expires_at>strftime('%Y-%m-%dT%H:%M:%fZ','now') RETURNING id`, conversation, cli, request, t.ID, t.ScopeRevision).Scan(&request)
}

func (s *Service) assistantPrincipal(ctx context.Context, a auth.AssistantClient, id int64, first bool) (Principal, int64, error) {
	return s.assistantScope(ctx, a, id, first, false)
}

func (s *Service) assistantScope(ctx context.Context, a auth.AssistantClient, id int64, first, concludedOK bool) (Principal, int64, error) {
	c, err := s.reach(ctx, a.Token.WorkspaceID, a.User, id)
	if err != nil || c.Owner.ID != a.User || c.ArchivedAt != nil {
		return Principal{}, 0, ErrGone
	}
	var sub int64
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(submission,0) FROM assistant_starts a
 JOIN conversations c ON c.id=a.conversation_id AND c.tools_held=1 AND c.archived_at IS NULL
 WHERE a.conversation_id=? AND a.token_id=? AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=c.id)
 AND (a.concluded=0 OR ?) AND ((state='starting' AND revision=? AND ?) OR (state='started' AND NOT ?))`, id, a.Token.ID, concludedOK, a.Token.ScopeRevision, first, first).Scan(&sub)
	if err != nil {
		return Principal{}, 0, ErrGone
	}
	return Principal{Workspace: c.WorkspaceID, User: a.User, Conversation: c.ID, AgentConversation: c.agentID}, sub, a.Check(ctx, nil)
}

func (s *Service) releaseUnsent(ctx context.Context, a auth.AssistantClient, id int64) {
	save := context.WithoutCancel(ctx)
	tx, err := s.db.BeginTx(save, nil)
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(save, `UPDATE assistant_starts SET state='pending',conversation_id=NULL,question=NULL,asked_at=NULL,accepted_cli=NULL,cli_turn=NULL,concluded=0 WHERE conversation_id=? AND token_id=?
 AND state='starting' AND request IS NOT NULL AND submission IS NULL`, id, a.Token.ID)
	if err != nil {
		return
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return
	}
	if _, err = tx.ExecContext(save, `DELETE FROM conversations WHERE id=? AND owner_id=?`, id, a.User); err != nil {
		return
	}
	_ = tx.Commit()
}

func (s *Service) markStarted(ctx context.Context, a auth.AssistantClient, id, sub int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var request int64
	var ask bool
	var files int
	var cli, account string
	err = tx.QueryRowContext(ctx, `SELECT id,request IS NOT NULL,`+requestFiles+`,coalesce(accepted_cli,''),coalesce(json_extract(request,'$.account'),'') FROM assistant_starts WHERE conversation_id=? AND token_id=?`, id, a.Token.ID).Scan(&request, &ask, &files, &cli, &account)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_starts SET state='started',submission=nullif(?,0),request=NULL,unanswered=0 WHERE conversation_id=? AND token_id=?`, sub, id, a.Token.ID); err != nil {
		return err
	}
	if ask {
		err = recordDecision(ctx, tx, a.Token, decisionDetails(true, request, files, cli, account, ""))
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

type assistantInput struct {
	prompt  string
	files   []AssistantFile
	first   bool
	answers int64
}

func (s *Service) assistantTurn(ctx context.Context, a auth.AssistantClient, rt Runtime, id int64, turn assistantInput) (out AssistantResult, err error) {
	release, err := s.gate.Use(ctx, id)
	if err != nil {
		return AssistantResult{}, err
	}
	defer release()
	unlock, err := s.lockOrigin(ctx, conversationLock(id))
	if err != nil {
		return AssistantResult{}, err
	}
	defer unlock()
	sent := false
	defer func() {
		if err != nil && turn.first && !sent {
			s.releaseUnsent(ctx, a, id)
			if errors.Is(err, ErrAssistantFiles) {
				s.dropUnsent(ctx, a, id)
			}
		}
	}()
	p, _, err := s.assistantPrincipal(ctx, a, id, turn.first)
	if err != nil {
		return AssistantResult{}, err
	}
	model, err := rt.Model(ctx, p.AgentConversation)
	if err != nil {
		return AssistantResult{}, ErrModelUnknown
	}
	if providers.IsComputer(model.Provider) {
		return AssistantResult{}, ErrModelUnknown
	}
	if err := s.usableModel(ctx, p.User, p.Workspace, model.Provider, model.ModelID); err != nil {
		return AssistantResult{}, err
	}
	in := agentrt.Input{Content: turn.prompt, ExpectRevision: &model.Revision, OfferedTools: []string{}}
	if s.userLanguage != nil {
		in.Language = s.userLanguage(ctx, a.User)
	}
	if s.userToday != nil {
		in.Today = s.userToday(ctx, a.User)
	}
	if in.Effort, err = s.effortNow(ctx, id); err != nil {
		return AssistantResult{}, err
	}
	cli := isCLIProvider(model.Provider)
	if cli {
		if len(turn.files) > 0 {
			return AssistantResult{}, ErrAssistantCLIFiles
		}
		free, err := s.lockAssistantCLIs(ctx, a.Token.ID)
		if err != nil {
			return AssistantResult{}, err
		}
		defer free()
		if err := s.assistantCLIsIdle(ctx, rt, a.Token.ID, id); err != nil {
			return AssistantResult{}, err
		}
		if err := s.assistantCLIInput(ctx, a, id, model.ModelRef, &in); err != nil {
			return AssistantResult{}, err
		}
	} else if s.assistantTurns != nil {
		tools, err := s.assistantTurns(ctx, AssistantTurn{Principal: p, Client: a})
		if err != nil {
			return AssistantResult{}, err
		}
		if len(tools.Names) > 0 {
			in.Capability, in.OfferedTools = tools.Capability, tools.Names
		}
		if s.skillIndex != nil && slices.Contains(tools.Names, "read_skill") {
			in.Skills = s.skillIndex(ctx, p.Workspace, p.User, 0)
		}
	}
	if err := s.attachToAssistant(ctx, AssistantTurn{Principal: p, Client: a}, model.ModelRef, turn.files, &in); err != nil {
		return AssistantResult{}, err
	}
	if _, _, err = s.assistantPrincipal(ctx, a, id, turn.first); err != nil {
		return AssistantResult{}, err
	}
	waiting, err := waitingQuestion(ctx, s.db, a, id)
	if err != nil {
		return AssistantResult{}, err
	}
	cited, err := s.citesPrivateFiles(ctx, p.Workspace, p.User, turn.prompt)
	if err != nil {
		return AssistantResult{}, err
	}
	held, err := s.reserveTurn(ctx, p, model.ModelRef)
	if err != nil {
		return AssistantResult{}, err
	}
	if turn.answers != 0 || waiting.id != 0 {
		if waiting, err = s.takeQuestion(ctx, a, id, turn.answers); err != nil {
			held.Release(ctx)
			return AssistantResult{}, err
		}
	}
	if cited || len(turn.files) > 0 {
		marked, err := markPrivate(ctx, s.db, p, true)
		if err != nil || !marked {
			held.Release(ctx)
			if waiting.id != 0 {
				s.putQuestionBack(ctx, a, id, waiting)
			}
			return AssistantResult{}, cmp.Or(err, ErrGone)
		}
	}
	sub, err := rt.Submit(ctx, p.AgentConversation, in)
	if err != nil {
		if definitelyRefused(err) {
			held.Release(ctx)
			if waiting.id != 0 {
				s.putQuestionBack(ctx, a, id, waiting)
			}
		} else {
			held.Unknown(ctx)
			if cli && turn.first {
				sent = true
				err = errors.Join(err, s.markStarted(context.WithoutCancel(ctx), a, id, 0))
			}
		}
		return AssistantResult{}, runtimeError(ctx, err)
	}
	sent = true
	s.markWhenSettled(rt, p, model.Provider, sub, held)
	save := context.WithoutCancel(ctx)
	if err = s.markStarted(save, a, id, sub); err != nil {
		return AssistantResult{}, err
	}
	return AssistantResult{State: "started", Conversation: id}, s.touch(save, id, p.AgentConversation, true)
}

func (s *Service) AssistantAction(ctx context.Context, a auth.AssistantClient, name string, id int64, prompt string, files []AssistantFile, seconds int) (AssistantResult, error) {
	g := a.Token.Assistant
	if g == nil || !g.Change && (name != "wait_conversation" || !a.Token.ReadConversations) {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	if id <= 0 || seconds < 0 || seconds > 20 || name == "send_message" && (strings.TrimSpace(prompt) == "" || len(prompt) > 16<<10) ||
		name != "send_message" && len(files) > 0 {
		return AssistantResult{}, ErrAssistantRequest
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return AssistantResult{}, err
	}
	if name == "send_message" {
		return s.assistantTurn(ctx, a, rt, id, assistantInput{prompt: prompt, files: files})
	}
	if name == "stop_conversation" {
		release, err := s.gate.Use(ctx, id)
		if err != nil {
			return AssistantResult{}, err
		}
		defer release()
		unlock, err := s.lockOrigin(ctx, conversationLock(id))
		if err != nil {
			return AssistantResult{}, err
		}
		defer unlock()
	}
	p, sub, err := s.assistantPrincipal(ctx, a, id, false)
	if err != nil {
		return AssistantResult{}, err
	}
	out := AssistantResult{Conversation: id}
	switch name {
	case "stop_conversation":
		out.State = "stopped"
		if err = rt.Abort(ctx, p.AgentConversation); err == nil {
			err = s.withdrawQuestion(ctx, a, id)
		}
	case "wait_conversation":
		if seconds == 0 {
			seconds = 10
		}
		out.State, err = submissionState(ctx, rt, p.AgentConversation, sub, time.Duration(seconds)*time.Second)
		if err == nil {
			out.State, err = s.questionState(ctx, a, id, out.State)
		}
		if err == nil && out.State == unanswered {
			out.State, err = s.stateBetweenTurns(ctx, a, rt, id)
		}
		if err == nil {
			_, _, err = s.assistantPrincipal(ctx, a, id, false)
		}
	default:
		return AssistantResult{}, ErrAssistantRequest
	}
	return out, err
}

func submissionState(ctx context.Context, rt Runtime, agent, submission int64, wait time.Duration) (string, error) {
	if submission == 0 {
		busy, err := rt.Busy(ctx, agent)
		if busy {
			return "running", err
		}
		return "unknown", err
	}
	limited, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	settled, err := rt.Wait(limited, submission)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return "running", nil
	}
	return settled.Status, err
}
