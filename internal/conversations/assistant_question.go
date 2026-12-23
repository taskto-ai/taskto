package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"taskto.ai/taskto/internal/auth"
)

const (
	needsAnswer        = "needs_answer"
	unanswered         = "unanswered"
	withdrawn          = "question=NULL,asked_at=NULL,unanswered=max(unanswered,question IS NOT NULL)"
	maxAnswer          = 16 << 10
	assistantAnswer    = "Answer from the connected assistant (never a user approval): "
	answerQuestionTool = "answer_question"
)

type AssistantTurn struct {
	Principal Principal
	Client    auth.AssistantClient
}

type AssistantTurnTools struct {
	Capability string
	Names      []string
}

type AssistantQuestion struct {
	ID      int64    `json:"question_id"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
	AskedAt string   `json:"asked_at"`
}

type takenQuestion struct {
	id          int64
	body, asked string
}

func (s *Service) SetAssistantTurns(issue func(context.Context, AssistantTurn) (AssistantTurnTools, error)) {
	s.assistantTurns = issue
}

func (s *Service) AssistantTurn(ctx context.Context, id int64) (AssistantTurn, error) {
	accounts := s.assistantAccounts.Load()
	if accounts == nil {
		return AssistantTurn{}, ErrGone
	}
	a := auth.AssistantClient{Accounts: accounts}
	t := &a.Token
	err := s.db.QueryRowContext(ctx, `SELECT t.id,t.workspace_id,t.user_id,t.scope_revision,t.read_conversations,t.file_tools,t.assistant
 FROM assistant_starts r JOIN access_tokens t ON t.id=r.token_id WHERE r.conversation_id=? AND t.assistant IS NOT NULL`, id).
		Scan(&t.ID, &t.WorkspaceID, &a.User, &t.ScopeRevision, &t.ReadConversations, &t.FileTools, &t.Assistant)
	if err != nil {
		return AssistantTurn{}, ErrGone
	}
	p, _, err := s.assistantPrincipal(ctx, a, id, true)
	if err != nil {
		p, _, err = s.assistantPrincipal(ctx, a, id, false)
	}
	if err != nil {
		return AssistantTurn{}, ErrGone
	}
	return AssistantTurn{Principal: p, Client: a}, nil
}

func questionBody(q ChildQuestion) (string, error) {
	if strings.TrimSpace(q.Text) == "" || len(q.Options) > 8 {
		return "", ErrChildRequest
	}
	body, err := json.Marshal(q)
	if err != nil || len(body) > 4096 {
		return "", ErrChildRequest
	}
	return string(body), nil
}

const assistantControls = ` AND concluded=0 AND EXISTS(SELECT 1 FROM conversations c WHERE c.id=assistant_starts.conversation_id
 AND c.tools_held=1 AND c.archived_at IS NULL AND c.trashed_at IS NULL)
 AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=assistant_starts.conversation_id)`

func (s *Service) AskAssistant(ctx context.Context, v AssistantTurn, q ChildQuestion) error {
	body, err := questionBody(q)
	if err != nil {
		return err
	}
	t := v.Client.Token
	return s.underAssistant(ctx, v.Client, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET question=?,question_id=question_id+1,unanswered=0,asked_at=strftime('%Y-%m-%dT%H:%M:%fZ','now')
 WHERE conversation_id=? AND token_id=? AND question IS NULL AND (state='started' OR state='starting' AND revision=?)`+assistantControls,
			body, v.Principal.Conversation, t.ID, t.ScopeRevision)
		return changedOne(res, err)
	})
}

func (s *Service) underAssistant(ctx context.Context, a auth.AssistantClient, change func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := a.Check(ctx, tx); err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func changedOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return ErrGone
	}
	return nil
}

func (s *Service) AssistantReadQuestion(ctx context.Context, a auth.AssistantClient, id int64) (AssistantQuestion, error) {
	if g := a.Token.Assistant; g == nil || !g.Questions {
		return AssistantQuestion{}, auth.ErrTokenInvalid
	}
	if _, _, err := s.assistantPrincipal(ctx, a, id, false); err != nil {
		return AssistantQuestion{}, err
	}
	taken, err := waitingQuestion(ctx, s.db, a, id)
	if err != nil {
		return AssistantQuestion{}, err
	}
	if taken.id == 0 {
		return AssistantQuestion{}, ErrGone
	}
	var q ChildQuestion
	if err := json.Unmarshal([]byte(taken.body), &q); err != nil {
		return AssistantQuestion{}, err
	}
	if q.Options == nil {
		q.Options = []string{}
	}
	if _, _, err := s.assistantPrincipal(ctx, a, id, false); err != nil {
		return AssistantQuestion{}, err
	}
	return AssistantQuestion{ID: taken.id, Text: q.Text, Options: q.Options, AskedAt: taken.asked}, nil
}

func waitingQuestion(ctx context.Context, db Querier, a auth.AssistantClient, id int64) (takenQuestion, error) {
	var q takenQuestion
	err := db.QueryRowContext(ctx, `SELECT question_id,question,asked_at FROM assistant_starts WHERE conversation_id=? AND token_id=? AND question IS NOT NULL`,
		id, a.Token.ID).Scan(&q.id, &q.body, &q.asked)
	if errors.Is(err, sql.ErrNoRows) {
		return takenQuestion{}, nil
	}
	return q, err
}

func (s *Service) AssistantAnswer(ctx context.Context, a auth.AssistantClient, id, question int64, text string) (AssistantResult, error) {
	if g := a.Token.Assistant; g == nil || !g.Questions || !g.Change {
		return AssistantResult{}, auth.ErrTokenInvalid
	}
	if id <= 0 || question <= 0 || strings.TrimSpace(text) == "" || len(text) > maxAnswer {
		return AssistantResult{}, ErrAssistantRequest
	}
	rt, err := s.startRuntime(ctx)
	if err != nil {
		return AssistantResult{}, err
	}
	return s.assistantTurn(ctx, a, rt, id, assistantInput{prompt: assistantAnswer + text, answers: question})
}

func (s *Service) takeQuestion(ctx context.Context, a auth.AssistantClient, id, answers int64) (takenQuestion, error) {
	var taken takenQuestion
	err := s.underAssistant(ctx, a, func(tx *sql.Tx) error {
		var err error
		if taken, err = waitingQuestion(ctx, tx, a, id); err != nil {
			return err
		}
		question := answers
		if answers == 0 {
			question = taken.id
		}
		res, err := tx.ExecContext(ctx, `UPDATE assistant_starts SET `+withdrawn+`
 WHERE conversation_id=? AND token_id=? AND question_id=? AND question IS NOT NULL AND state='started'`+assistantControls, id, a.Token.ID, question)
		if err := changedOne(res, err); err != nil {
			return err
		}
		if answers == 0 {
			return nil
		}
		return recordManaged(ctx, tx, a.Token, answerQuestionTool, 1)
	})
	return taken, err
}

func (s *Service) putQuestionBack(ctx context.Context, a auth.AssistantClient, id int64, q takenQuestion) {
	_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `UPDATE assistant_starts SET question=?,asked_at=?,unanswered=0
 WHERE conversation_id=? AND token_id=? AND question_id=? AND question IS NULL AND concluded=0`, q.body, q.asked, id, a.Token.ID, q.id)
}

func (s *Service) withdrawQuestion(ctx context.Context, a auth.AssistantClient, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE assistant_starts SET `+withdrawn+` WHERE conversation_id=? AND token_id=? AND question IS NOT NULL`, id, a.Token.ID)
	return err
}

func (s *Service) questionState(ctx context.Context, a auth.AssistantClient, id int64, settled string) (string, error) {
	if settled != "done" {
		return settled, nil
	}
	var waits, ended bool
	err := s.db.QueryRowContext(ctx, `SELECT question IS NOT NULL,unanswered FROM assistant_starts WHERE conversation_id=? AND token_id=?`, id, a.Token.ID).Scan(&waits, &ended)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", ErrGone
	case err != nil:
		return "", err
	case waits && a.Token.Assistant != nil && a.Token.Assistant.Questions:
		return needsAnswer, nil
	case waits || ended:
		return unanswered, nil
	}
	return settled, nil
}
