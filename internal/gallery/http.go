package gallery

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const (
	StatusOff   = "off"
	StatusOK    = "ok"
	StatusStale = "stale"
	StatusError = "error"
)

type ListedApp struct {
	ID               string              `json:"id"`
	Version          int                 `json:"version"`
	Name             string              `json:"name"`
	Description      string              `json:"description"`
	RecommendedSpace string              `json:"recommended_space"`
	Categories       []string            `json:"categories" apitypes:"nonnull"`
	NeedsBoard       bool                `json:"needs_board"`
	Captures         []string            `json:"captures" apitypes:"nonnull"`
	Roles            *apps.TemplateRoles `json:"roles,omitempty"`
	Widgets          []string            `json:"widgets" apitypes:"nonnull"`
	Integrations     []string            `json:"integrations" apitypes:"nonnull"`
}

type Listing struct {
	Apps      []ListedApp `json:"apps" apitypes:"nonnull"`
	Status    string      `json:"status"`
	Sequence  int64       `json:"sequence"`
	FetchedAt *time.Time  `json:"fetched_at"`
	ExpiresAt *time.Time  `json:"expires_at"`
	LastError string      `json:"last_error,omitempty"`
}

var statusOf = map[string]int{
	CodeUnreachable:      http.StatusBadGateway,
	CodeSignatureInvalid: http.StatusUnprocessableEntity,
	CodeCatalogInvalid:   http.StatusUnprocessableEntity,
	CodeRollback:         http.StatusUnprocessableEntity,
	CodeExpired:          http.StatusUnprocessableEntity,
	CodeAppInvalid:       http.StatusUnprocessableEntity,
	CodeRefreshRunning:   http.StatusConflict,
}

type routes struct {
	svc      *Service
	accounts *auth.Service
}

func Routes(mux *http.ServeMux, accounts *auth.Service, svc *Service) {
	rt := routes{svc: svc, accounts: accounts}
	mux.Handle("GET /api/workspaces/{workspace}/app-gallery", accounts.RequireMember(http.HandlerFunc(rt.list)))
	mux.Handle("POST /api/workspaces/{workspace}/app-gallery/refresh", accounts.RequireOperator(http.HandlerFunc(rt.refresh)))
}

func (rt routes) list(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	operator, err := rt.accounts.IsOperator(r.Context(), u.ID)
	if err != nil {
		slog.Error("app gallery: operator check", "err", err)
		apierr.Internal(w)
		return
	}
	rt.reply(w, r, operator)
}

func (rt routes) refresh(w http.ResponseWriter, r *http.Request) {
	if rt.svc == nil {
		apierr.Write(w, http.StatusConflict, apierr.CodeGalleryOff, "this server has no app gallery")
		return
	}
	u, _ := auth.UserFrom(r.Context())
	ws, err := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
	if err != nil {
		apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
		return
	}
	_, err = rt.svc.RefreshWith(r.Context(), func(tx *sql.Tx, st State) error {
		return audit.Record(r.Context(), tx, audit.Event{Workspace: ws, Actor: u.ID, Action: audit.AppGalleryRefreshed,
			TargetType: audit.TargetWorkspace, Target: ws, Details: audit.Details{"sequence": st.Sequence}})
	})
	if r.Context().Err() != nil {
		return
	}
	if code := CodeOf(err); err != nil {
		status, known := statusOf[code]
		if !known {
			slog.Error("app gallery: refresh", "err", err)
			apierr.Internal(w)
			return
		}
		apierr.Write(w, status, apierr.Code(code), "the gallery was not refreshed")
		return
	}
	rt.reply(w, r, true)
}

func (rt routes) reply(w http.ResponseWriter, r *http.Request, operator bool) {
	out, err := rt.listing(r.Context(), operator)
	if err != nil {
		slog.Error("app gallery: listing", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(out)
}

func (rt routes) listing(ctx context.Context, operator bool) (Listing, error) {
	if rt.svc == nil {
		return Listing{Apps: []ListedApp{}, Status: StatusOff}, nil
	}
	return rt.svc.Listing(ctx, operator)
}

func (s *Service) Listing(ctx context.Context, operator bool) (Listing, error) {
	out := Listing{Apps: []ListedApp{}, Status: StatusStale}
	st, stored, err := s.State(ctx)
	if err != nil {
		return Listing{}, err
	}
	attempt, attempted, err := s.LastAttempt(ctx)
	if err != nil {
		return Listing{}, err
	}
	failed := attempted && attempt.ErrorCode != ""
	switch {
	case stored:
		out.Sequence, out.FetchedAt, out.ExpiresAt = st.Sequence, &st.FetchedAt, &st.ExpiresAt
		if !failed && s.now().Before(st.ExpiresAt) {
			out.Status = StatusOK
		}
		if out.Apps, err = s.listed(ctx); err != nil {
			return Listing{}, err
		}
	case failed:
		out.Status = StatusError
	}
	if operator && failed {
		out.LastError = attempt.ErrorCode
	}
	return out, nil
}

func (s *Service) listed(ctx context.Context) ([]ListedApp, error) {
	stored, err := s.Apps(ctx)
	if err != nil {
		return nil, err
	}
	s.summaryMu.Lock()
	defer s.summaryMu.Unlock()
	kept := make(map[string]ListedApp, len(stored))
	out := make([]ListedApp, 0, len(stored))
	for _, a := range stored {
		key := a.ID + "@" + a.SHA256
		summary, ok := s.summaries[key]
		if !ok {
			info, kinds, err := apps.SummarizeTemplate(a.Template)
			if err != nil {
				slog.Warn("app gallery: a stored app is left out of the list", "app", a.ID, "error", err)
				continue
			}
			summary = ListedApp{ID: info.ID, Version: info.Version, Name: info.Name, Description: info.Description,
				RecommendedSpace: info.RecommendedSpace, Categories: a.Categories, NeedsBoard: info.NeedsBoard,
				Captures: info.Captures, Roles: info.Roles, Widgets: info.Widgets, Integrations: kinds}
		}
		kept[key] = summary
		out = append(out, summary)
	}
	s.summaries = kept
	return out, nil
}
