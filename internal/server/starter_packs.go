package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/starterpacks"
)

const (
	starterPackBodyBytes    = 16 << 10
	starterPackPreviewsEach = 60
	starterPackAppliesEach  = 20
	starterPackWindow       = time.Minute
)

type starterPackRoutes struct {
	svc      *starterpacks.Service
	previews *ratelimit.Limiter
	applies  *ratelimit.Limiter

	mu       sync.Mutex
	applying map[int64]bool
}

type starterPackPreviewRequest struct {
	Locale   string   `json:"locale"`
	Selected []string `json:"selected"`
}

type starterPackApplyRequest struct {
	Locale   string   `json:"locale"`
	Selected []string `json:"selected"`
	Digest   string   `json:"digest"`
}

func mountStarterPacks(mux *http.ServeMux, accounts *auth.Service, svc *starterpacks.Service, now func() time.Time) {
	r := &starterPackRoutes{
		svc:      svc,
		previews: ratelimit.New(starterPackPreviewsEach, starterPackWindow, now),
		applies:  ratelimit.New(starterPackAppliesEach, starterPackWindow, now),
		applying: map[int64]bool{},
	}
	const base = "/api/workspaces/{workspace}/starter-packs"
	mux.Handle("GET "+base, accounts.RequireAdmin(http.HandlerFunc(r.list)))
	mux.Handle("POST "+base+"/{pack}/preview", accounts.RequireAdmin(http.HandlerFunc(r.preview)))
	mux.Handle("POST "+base+"/{pack}/apply", accounts.RequireAdmin(http.HandlerFunc(r.apply)))
}

func (r *starterPackRoutes) caller(req *http.Request) (workspace, user int64, ok bool) {
	u, userOK := auth.UserFrom(req.Context())
	m, memberOK := auth.MembershipFrom(req.Context())
	return m.WorkspaceID, u.ID, userOK && memberOK
}

func starterPackReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func starterPackFail(w http.ResponseWriter, req *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if req.Context().Err() == nil {
		slog.ErrorContext(req.Context(), "starter packs: request failed", "method", req.Method, "path", req.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func starterPackLimited(w http.ResponseWriter, limiter *ratelimit.Limiter, user int64) bool {
	ok, wait := limiter.Take(strconv.FormatInt(user, 10))
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	apierr.Write(w, http.StatusTooManyRequests, apierr.CodeStarterPackRate, "too many requests for starter packs: try again in a little while")
	return true
}

func (r *starterPackRoutes) list(w http.ResponseWriter, req *http.Request) {
	workspace, user, ok := r.caller(req)
	if !ok {
		apierr.Internal(w)
		return
	}
	locale := req.URL.Query().Get("locale")
	if locale == "" {
		locale = starterpacks.LocaleEN
	}
	listing, err := r.svc.List(req.Context(), user, workspace, locale)
	if err != nil {
		starterPackFail(w, req, err)
		return
	}
	starterPackReply(w, listing)
}

func (r *starterPackRoutes) preview(w http.ResponseWriter, req *http.Request) {
	workspace, user, ok := r.caller(req)
	if !ok {
		apierr.Internal(w)
		return
	}
	if starterPackLimited(w, r.previews, user) {
		return
	}
	var body starterPackPreviewRequest
	if !apierr.ReadJSON(w, req, &body, starterPackBodyBytes) {
		return
	}
	plan, err := r.svc.Preview(req.Context(), user, workspace, req.PathValue("pack"), body.Locale, starterPackSelected(body.Selected))
	if err != nil {
		starterPackFail(w, req, err)
		return
	}
	starterPackReply(w, plan)
}

func (r *starterPackRoutes) apply(w http.ResponseWriter, req *http.Request) {
	workspace, user, ok := r.caller(req)
	if !ok {
		apierr.Internal(w)
		return
	}
	if starterPackLimited(w, r.applies, user) {
		return
	}
	var body starterPackApplyRequest
	if !apierr.ReadJSON(w, req, &body, starterPackBodyBytes) {
		return
	}
	if !r.begin(workspace) {
		w.Header().Set("Retry-After", "1")
		apierr.Write(w, http.StatusConflict, apierr.CodeStarterPackBusy, "a starter pack is being applied in this workspace: try again in a moment")
		return
	}
	defer r.end(workspace)
	result, err := r.svc.Apply(req.Context(), user, workspace, req.PathValue("pack"), body.Locale, starterPackSelected(body.Selected), body.Digest)
	if err != nil {
		starterPackFail(w, req, err)
		return
	}
	starterPackReply(w, result)
}

func (r *starterPackRoutes) begin(workspace int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.applying[workspace] {
		return false
	}
	r.applying[workspace] = true
	return true
}

func (r *starterPackRoutes) end(workspace int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.applying, workspace)
}

func starterPackSelected(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
