package gallery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
	Votes            int                 `json:"votes"`
	Voted            bool                `json:"voted"`
	VoteRevision     string              `json:"vote_revision,omitempty"`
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
	catalog, signer string
	Apps            []ListedApp `json:"apps" apitypes:"nonnull"`
	Status          string      `json:"status"`
	Sequence        int64       `json:"sequence"`
	FetchedAt       *time.Time  `json:"fetched_at"`
	ExpiresAt       *time.Time  `json:"expires_at"`
	LastError       string      `json:"last_error,omitempty"`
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
	mux.Handle("PUT /api/workspaces/{workspace}/app-gallery/{app}/vote", accounts.RequireMember(http.HandlerFunc(rt.vote)))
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
	if err == nil && len(out.Apps) > 0 {
		m, _ := auth.MembershipFrom(r.Context())
		u, _ := auth.UserFrom(r.Context())
		err = rt.svc.popularity(r.Context(), m.WorkspaceID, u.ID, &out)
	}
	if errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
		return
	}
	if CodeOf(err) == CodeListingChanging {
		w.Header().Set("Retry-After", "1")
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeGalleryListingChanging, "the gallery was being replaced, try again")
		return
	}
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

const snapshotTries = 4

func (s *Service) Listing(ctx context.Context, operator bool) (Listing, error) {
	var st State
	var stored, attempted bool
	var attempt Attempt
	var rows []App
	for try := 0; ; try++ {
		var err error
		if st, stored, err = s.State(ctx); err != nil {
			return Listing{}, err
		}
		if s.betweenReads != nil {
			s.betweenReads()
		}
		if attempt, attempted, err = s.LastAttempt(ctx); err != nil {
			return Listing{}, err
		}
		if rows, err = s.Apps(ctx); err != nil {
			return Listing{}, err
		}
		again, _, err := s.State(ctx)
		if err != nil {
			return Listing{}, err
		}
		if again.Sequence == st.Sequence && again.CatalogSHA256 == st.CatalogSHA256 && again.FetchedAt.Equal(st.FetchedAt) {
			break
		}
		if try == snapshotTries-1 {
			return Listing{}, fail(CodeListingChanging, nil, "the catalog was replaced during each of %d reads", snapshotTries)
		}
	}
	out := Listing{Apps: []ListedApp{}, Status: StatusStale}
	failed := attempted && attempt.ErrorCode != ""
	switch {
	case stored:
		out.Sequence, out.FetchedAt, out.ExpiresAt = st.Sequence, &st.FetchedAt, &st.ExpiresAt
		if !failed && s.now().Before(st.ExpiresAt) {
			out.Status = StatusOK
		}
		out.catalog, out.signer = st.CatalogSHA256, st.KeyID
		out.Apps = s.listed(rows)
	case failed:
		out.Status = StatusError
	}
	if operator && failed {
		out.LastError = attempt.ErrorCode
	}
	return out, nil
}

func (s *Service) listed(stored []App) []ListedApp {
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
				RecommendedSpace: info.RecommendedSpace, NeedsBoard: info.NeedsBoard,
				Captures: info.Captures, Roles: info.Roles, Widgets: info.Widgets, Integrations: kinds}
		}
		kept[key] = summary
		summary.Categories = a.Categories
		out = append(out, summary)
	}
	s.summaries = kept
	return out
}
