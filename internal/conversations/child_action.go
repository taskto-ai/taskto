package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/db"
)

const maxChildAnswer = 16000

type ChildAction struct {
	ID    int64  `json:"id"`
	Round int64  `json:"round"`
	Text  string `json:"text"`
}

func (s *Service) ActOnChild(ctx context.Context, p Principal, submission int64, op string, a ChildAction) error {
	return s.actOnChild(ctx, p, submission, op, a, false)
}

func (s *Service) citedByRename(ctx context.Context, p Principal, op string, a ChildAction) (bool, error) {
	if op != "rename" {
		return false, nil
	}
	return s.citesPrivateFiles(ctx, p.Workspace, p.User, a.Text)
}

func (s *Service) actOnChild(ctx context.Context, p Principal, submission int64, op string, a ChildAction, owner bool) error {
	if s.childAccess == nil {
		return ErrInactive
	}
	cited, err := s.citedByRename(ctx, p, op, a)
	if err != nil {
		return err
	}
	err = db.Durable(ctx, s.db, func(ctx context.Context, conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if err := s.changeChild(ctx, tx, p, submission, op, a, owner, cited); err != nil {
			return err
		}
		return tx.Commit()
	})
	if err != nil {
		return err
	}
	s.sched.Wake()
	return nil
}

func (s *Service) changeChild(ctx context.Context, tx *sql.Tx, p Principal, submission int64, op string, a ChildAction, owner, cited bool) error {
	r, err := s.familyMember(ctx, tx, p, a.ID)
	if err != nil {
		return err
	}
	var round, opened int64
	var disposition string
	var closed, joined bool
	err = tx.QueryRowContext(ctx, `SELECT b.round,b.disposition,d.closed,d.joined,d.submission FROM conversation_children b JOIN conversation_delegations d ON d.id=b.delegation WHERE b.id=?`, a.ID).Scan(&round, &disposition, &closed, &joined, &opened)
	if err != nil || disposition != "" || round != a.Round || !owner && opened != submission {
		return ErrChildRequest
	}
	if !owner && (op == "send" || op == "answer" || op == "rename") {
		if err := inheritContentMarks(ctx, tx, p.Conversation, r.child.Conversation); err != nil {
			return err
		}
	}
	switch op {
	case "stop":
		if owner && (!r.waiting || r.state != "running" || a.Text != "") {
			return ErrChildRequest
		}
		if r.state == "queued" || r.state == "starting" || r.state == "running" {
			err = r.set(ctx, tx, "stopping")
		}
	case "rename":
		title, ok := cleanTitle(a.Text)
		if !ok {
			return ErrTitle
		}
		if _, err := tx.ExecContext(ctx, "UPDATE conversation_children SET title=? WHERE id=?", title, a.ID); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE conversations SET title=? WHERE id=? AND agent_id=?", title, r.child.Conversation, r.child.AgentConversation); err != nil {
			return err
		}
		if r.child.Conversation != 0 {
			err = markCited(ctx, tx, r.child.Conversation, cited)
		}
	case "adopt", "conclude":
		if r.state != "done" && r.state != "failed" && r.state != "stopped" {
			return ErrChildRequest
		}
		value := "concluded"
		if op == "adopt" {
			if r.child.Conversation == 0 {
				return ErrChildRequest
			}
			value = "adopted"
		}
		_, err = tx.ExecContext(ctx, "UPDATE conversation_children SET disposition=? WHERE id=?", value, a.ID)
	case "send", "answer":
		if strings.TrimSpace(a.Text) == "" || len(a.Text) > maxChildAnswer || joined {
			return ErrChildRequest
		}
		if op == "answer" {
			if !r.waiting || r.state != "running" {
				return ErrChildRequest
			}
		} else {
			if closed || r.state != "done" {
				return ErrChildRequest
			}
			var needed bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_dependencies WHERE prerequisite=?)`, a.ID).Scan(&needed); err != nil || needed {
				return ErrChildDependency
			}
			var folder string
			if err := tx.QueryRowContext(ctx, "SELECT folder FROM conversation_children WHERE id=?", a.ID).Scan(&folder); err != nil {
				return err
			}
			if err := childRoom(ctx, tx, p, r.generation, folder); err != nil {
				return err
			}
		}
		if !owner {
			a.Text = "Message from the parent agent (never a user approval): " + a.Text
		}
		if _, err := tx.ExecContext(ctx, "UPDATE conversations SET origin_submission=NULL WHERE id=? AND agent_id=?", r.child.Conversation, r.child.AgentConversation); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE conversation_children SET round=round+1,state='queued',prompt=?,from_owner=?,waiting=0,question='',reply='',failures=0,result='' WHERE id=?`, a.Text, owner, a.ID)
		if err == nil {
			err = s.armChildren(ctx, tx, p.User, p.Workspace)
		}
	default:
		return ErrChildRequest
	}
	return err
}

func (s *Service) handleChildQuestion(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.writable(w, r)
		if !ok {
			return
		}
		var a ChildAction
		if !apierr.ReadJSON(w, r, &a, maxBody) {
			return
		}
		if op == "answer" && (strings.TrimSpace(a.Text) == "" || len(a.Text) > maxChildAnswer) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "text must have 1 to 16000 bytes")
			return
		}
		if err := s.actOnChild(r.Context(), principalOf(r, c), 0, op, a, true); err != nil {
			if errors.Is(err, ErrChildRequest) || errors.Is(err, ErrInactive) || errors.Is(err, ErrShared) || errors.Is(err, access.ErrNotFound) {
				apierr.Write(w, http.StatusConflict, apierr.CodeChildQuestionGone, "this question can't be answered any more")
				return
			}
			serverError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) AskParent(ctx context.Context, p Principal, q ChildQuestion) error {
	if s.childAccess == nil {
		return ErrChildRequest
	}
	body, err := questionBody(q)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var parent Principal
	parent.Workspace, parent.User = p.Workspace, p.User
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT b.id,b.parent_id,b.parent_agent FROM conversation_children b JOIN conversations c ON c.origin='child:'||b.id
 WHERE c.id=? AND b.delegation IS NOT NULL AND b.question='' AND b.state IN ('starting','running')`, p.Conversation).Scan(&id, &parent.Conversation, &parent.AgentConversation)
	if err != nil {
		return ErrInactive
	}
	r, err := s.familyMember(ctx, tx, parent, id)
	if err != nil || r.child != p {
		return ErrInactive
	}
	if _, err := tx.ExecContext(ctx, "UPDATE conversation_children SET question=?,asked_at=? WHERE id=?", body, s.now().UnixMilli(), id); err != nil {
		return err
	}
	return tx.Commit()
}
