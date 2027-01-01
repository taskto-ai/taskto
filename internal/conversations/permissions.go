package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
)

type CLIQuestions interface {
	Questions(ctx context.Context, user, conversation int64) ([]cliworker.PermissionRequest, error)
	RunningChats(ctx context.Context, user int64) ([]int64, error)
	QuestionsRead(ctx context.Context, user, conversation int64) (asked []cliworker.PermissionRequest, whole bool, err error)
	Answer(ctx context.Context, user, conversation int64, id string, allow bool) error
}

type CLIQuestion struct {
	cliworker.PermissionRequest
	Action *PermissionAction `json:"action,omitempty"`
}

type PermissionAction struct {
	Kind      string `json:"kind"`
	Name      string `json:"name,omitempty"`
	To        string `json:"to,omitempty"`
	Space     string `json:"space,omitempty"`
	Personal  bool   `json:"personal,omitempty"`
	Board     string `json:"board,omitempty"`
	Column    string `json:"column,omitempty"`
	Operation string `json:"operation,omitempty"`
}

type permissionArgs struct {
	Space       int64   `json:"space_id"`
	Destination int64   `json:"destination_space_id"`
	Board       int64   `json:"board_id"`
	Card        int64   `json:"card_id"`
	App         int64   `json:"app_id"`
	Title       string  `json:"title"`
	Name        string  `json:"name"`
	Column      string  `json:"column"`
	Archived    *bool   `json:"archived"`
	Reason      *string `json:"reason"`
	BlockedBy   []int64 `json:"blocked_by"`
	Path        string  `json:"path"`
	From        string  `json:"from"`
	To          string  `json:"to"`
	BaseVersion string  `json:"base_version"`
	Action      string  `json:"action"`
	Template    string  `json:"template_id"`
	Gallery     string  `json:"gallery_id"`
	Locale      string  `json:"locale"`
}

type QuestionList struct {
	Requests []CLIQuestion `json:"requests" apitypes:"nonnull"`
}

func (s *Service) SetCLIQuestions(q CLIQuestions) { s.questions = q }

func (s *Service) SetTemplateName(f func(context.Context, *sql.Tx, string, string, bool) string) {
	s.templateName = f
}

func (s *Service) PermissionText(ctx context.Context, workspace, user, conversation int64, id string) (string, string, error) {
	c, err := s.reach(ctx, workspace, user, conversation)
	if err != nil {
		return "", "", err
	}
	if c.Role != RoleOwner || s.questions == nil || id == "" || len(id) > 256 {
		return "", "", cliworker.ErrNoPermission
	}
	callCtx, cancel := context.WithTimeout(ctx, s.exportTimeout)
	defer cancel()
	questions, err := s.questions.Questions(callCtx, user, conversation)
	if callCtx.Err() != nil {
		return "", "", callCtx.Err()
	}
	if err != nil {
		return "", "", err
	}
	if err := s.stillSame(ctx, c); err != nil {
		return "", "", err
	}
	for _, q := range questions {
		if q.ID == id {
			identity, err := json.Marshal(q)
			if err != nil {
				return "", "", err
			}
			return strings.TrimSpace(q.Tool + "\n\n" + q.Input), string(identity), nil
		}
	}
	return "", "", cliworker.ErrNoPermission
}

func (a permissionArgs) action(tool string) *PermissionAction {
	p := &PermissionAction{Kind: tool}
	switch tool {
	case "create_card":
		p.Name, p.Column = a.Title, a.Column
		if p.Column == "" {
			p.Column = "backlog"
		}
	case "move_card", "restore_card":
		p.Column = a.Column
	case "update_card":
		p.To = a.Title
	case "set_blocked":
		if a.Reason == nil && len(a.BlockedBy) == 0 {
			p.Kind = "unblock_card"
		}
	case "archive_card", "comment_card", "publish_app":
	case "create_board", "create_app", "install_app_template", "install_gallery_app":
		p.Name = a.Name
	case "update_board", "update_app":
		p.To = a.Name
		if a.Archived != nil {
			if *a.Archived {
				p.Kind = strings.Replace(tool, "update", "archive", 1)
			} else {
				p.Kind = strings.Replace(tool, "update", "restore", 1)
			}
		}
	case "duplicate_app":
		p.To = a.Name
	case "run_app_action":
		p.Operation = a.Action
	case "write_doc":
		p.Name = a.Path
		if a.BaseVersion == "" {
			p.Kind = "create_doc"
		}
	case "delete_doc", "restore_doc":
		p.Name = a.Path
	case "move_doc":
		p.Name, p.To = a.From, a.To
	default:
		return nil
	}
	return p
}

func (s *Service) permissionAction(ctx context.Context, workspace, user int64, q cliworker.PermissionRequest) *PermissionAction {
	tool, input := q.TasktoInput()
	var a permissionArgs
	if tool == "" || json.Unmarshal(input, &a) != nil || a.Space <= 0 {
		return nil
	}
	p := a.action(tool)
	if p == nil {
		return nil
	}
	err := s.access.Snapshot(ctx, func(check *access.Checker, tx *sql.Tx) error {
		sp, err := check.Check(ctx, user, a.Space)
		if err != nil || sp.WorkspaceID != workspace {
			return access.ErrNotFound
		}
		switch tool {
		case "create_card":
			return tx.QueryRowContext(ctx, "SELECT name FROM boards WHERE space_id = ? AND id = ?", sp.ID, a.Board).Scan(&p.Board)
		case "update_card", "move_card", "comment_card", "archive_card", "restore_card", "set_blocked":
			var previous string
			err = tx.QueryRowContext(ctx, `SELECT b.name, c.title, coalesce(c.archived_from, '')
				FROM boards b JOIN cards c ON c.board_id = b.id
				WHERE b.space_id = ? AND b.id = ? AND c.id = ?`, sp.ID, a.Board, a.Card).Scan(&p.Board, &p.Name, &previous)
			if tool == "restore_card" && p.Column == "" {
				p.Column = previous
			}
			return err
		case "install_app_template", "install_gallery_app":
			if strings.TrimSpace(p.Name) == "" && s.templateName != nil {
				if tool == "install_gallery_app" {
					p.Name = s.templateName(ctx, tx, a.Gallery, a.Locale, true)
				} else {
					p.Name = s.templateName(ctx, tx, a.Template, a.Locale, false)
				}
			}
		case "update_board":
			err = tx.QueryRowContext(ctx, "SELECT name FROM boards WHERE space_id = ? AND id = ?", sp.ID, a.Board).Scan(&p.Name)
		case "update_app", "publish_app", "duplicate_app", "run_app_action":
			_, rights, name, lookup := check.AppNamed(ctx, user, sp.ID, a.App)
			if lookup != nil || !rights.View {
				return access.ErrNotFound
			}
			p.Name = name
			if tool == "duplicate_app" && a.Destination != 0 {
				sp, err = check.Check(ctx, user, a.Destination)
				if err != nil || sp.WorkspaceID != workspace {
					return access.ErrNotFound
				}
			}
		}
		p.Space, p.Personal = sp.Name, sp.Kind == access.Private
		return err
	})
	if err != nil {
		return a.action(tool)
	}
	return p
}

func (s *Service) handleQuestions(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	requests := []CLIQuestion{}
	if s.questions != nil {
		user, _ := caller(r)
		qs, err := s.questions.Questions(r.Context(), user, c.ID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, q := range qs {
			requests = append(requests, CLIQuestion{PermissionRequest: q, Action: s.permissionAction(r.Context(), c.WorkspaceID, user, q)})
		}
	}
	if s.stillReadable(w, r, c) {
		writeJSON(w, http.StatusOK, QuestionList{Requests: requests})
	}
}

func (s *Service) handleAnswer(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Allow *bool `json:"allow"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if req.Allow == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "allow (true or false) is required")
		return
	}
	id := r.PathValue("id")
	if s.questions == nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLIPermissionNotFound, cliworker.ErrNoPermission.Error())
		return
	}
	user, _ := caller(r)
	release, ok := s.useSharing(w, r, c.ID)
	if !ok {
		return
	}
	defer release()
	if !s.stillReadable(w, r, c) {
		return
	}
	err := s.questions.Answer(r.Context(), user, c.ID, id, *req.Allow)
	switch {
	case errors.Is(err, cliworker.ErrNoPermission):
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLIPermissionNotFound, err.Error())
	case err != nil:
		serverError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) SetForeground(f func(int64, int64, string, int64, bool)) { s.foreground = f }

func (s *Service) handleForeground(w http.ResponseWriter, r *http.Request) {
	c, ok := s.ownedInPath(w, r)
	if !ok {
		return
	}
	if _, token := auth.TokenFrom(r.Context()); token {
		apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "only a browser can report presence")
		return
	}
	var body struct {
		Tab     string `json:"tab"`
		Seq     int64  `json:"seq"`
		Visible *bool  `json:"visible"`
	}
	if !apierr.ReadJSON(w, r, &body, maxBody) {
		return
	}
	if body.Seq < 1 || body.Visible == nil || body.Tab == "" || len(body.Tab) > 64 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "tab, a positive seq and visible are required")
		return
	}
	if s.foreground != nil {
		user, _ := caller(r)
		s.foreground(user, c.ID, body.Tab, body.Seq, *body.Visible)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) PermissionOwner(ctx context.Context, q access.Querier, user, id int64) (int64, int64, error) {
	var workspace, agent int64
	err := q.QueryRowContext(ctx, `SELECT c.workspace_id, c.agent_id `+activeOwnerFrom+` AND c.owner_id = ?`, id, user).Scan(&workspace, &agent)
	return workspace, agent, err
}

func (s *Service) QuestionsRead(ctx context.Context, user, id int64) ([]cliworker.PermissionRequest, bool, error) {
	if s.questions == nil {
		return nil, false, nil
	}
	return s.questions.QuestionsRead(ctx, user, id)
}
