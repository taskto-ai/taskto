package conversations

import (
	"context"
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
	QuestionsRead(ctx context.Context, user, conversation int64) (asked []cliworker.PermissionRequest, whole bool, err error)
	Answer(ctx context.Context, user, conversation int64, id string, allow bool) error
}

type QuestionList struct {
	Requests []CLIQuestion `json:"requests" apitypes:"nonnull"`
}

func (s *Service) SetCLIQuestions(q CLIQuestions) { s.questions = q }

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
