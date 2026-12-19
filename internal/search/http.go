package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/providers"
)

func (x *Index) Routes(mux *http.ServeMux, a *auth.Service, c *access.Checker) {
	mux.Handle("GET /api/workspaces/{workspace}/spaces/{space}/search", auth.AcceptTokens(c.RequireSpace(access.Read, x.handleSpace(c))))
	mux.Handle("GET /api/workspaces/{workspace}/search", auth.AcceptTokens(a.RequireMember(x.handleWorkspace(c))))
	mux.Handle("POST /api/workspaces/{workspace}/spaces/{space}/search", auth.AcceptTokens(c.RequireSpace(access.Read, x.handleSpace(c))))
	mux.Handle("POST /api/workspaces/{workspace}/search", auth.AcceptTokens(a.RequireMember(x.handleWorkspace(c))))
	mux.Handle("GET /api/workspaces/{workspace}/spaces/{space}/search/cards", auth.AcceptTokens(c.RequireSpace(access.Read, x.handleSpaceCards(c))))
	mux.Handle("GET /api/workspaces/{workspace}/search/cards", auth.AcceptTokens(a.RequireMember(x.handleWorkspaceCards(c))))
	mux.Handle("GET /api/workspaces/{workspace}/spaces/{space}/search/records", auth.AcceptTokens(c.RequireSpace(access.Read, x.handleSpaceRecords(c))))
	mux.Handle("GET /api/workspaces/{workspace}/search/records", auth.AcceptTokens(a.RequireMember(x.handleWorkspaceRecords(c))))
	mux.Handle("GET /api/workspaces/{workspace}/search/conversations", a.RequireMember(http.HandlerFunc(x.handleConversations)))
	mux.Handle("GET /api/workspaces/{workspace}/search/palette", a.RequireMember(x.handlePalette(c)))
	mux.Handle("GET /api/workspaces/{workspace}/search/settings", a.RequireMember(http.HandlerFunc(x.handleSettings)))
	mux.Handle("PUT /api/workspaces/{workspace}/search/settings", a.RequireAdmin(http.HandlerFunc(x.handleSetSettings)))
	mux.Handle("GET /api/workspaces/{workspace}/spaces/{space}/search/embedding", c.RequireSpace(access.Read, http.HandlerFunc(x.handleConsent)))
	mux.Handle("PUT /api/workspaces/{workspace}/spaces/{space}/search/embedding", c.RequireSpace(access.Read, x.handleSetConsent(c)))
}

func (x *Index) handleSpace(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		sp, _ := access.SpaceFrom(r.Context())
		x.search(w, r, c, u.ID, sp.WorkspaceID, []access.Space{sp})
	}
}

func (x *Index) handleWorkspace(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		spaces, err := c.Readable(r.Context(), u.ID, m.WorkspaceID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		x.search(w, r, c, u.ID, m.WorkspaceID, spaces)
	}
}

func (x *Index) handleSpaceCards(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		sp, _ := access.SpaceFrom(r.Context())
		x.searchCards(w, r, c, u.ID, sp.WorkspaceID, []access.Space{sp})
	}
}

func (x *Index) handleWorkspaceCards(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		spaces, err := c.Readable(r.Context(), u.ID, m.WorkspaceID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		x.searchCards(w, r, c, u.ID, m.WorkspaceID, spaces)
	}
}

func (x *Index) handleSpaceRecords(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		sp, _ := access.SpaceFrom(r.Context())
		x.searchRecords(w, r, c, u.ID, sp.WorkspaceID, []access.Space{sp})
	}
}

func (x *Index) handleWorkspaceRecords(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		spaces, err := c.Readable(r.Context(), u.ID, m.WorkspaceID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		x.searchRecords(w, r, c, u.ID, m.WorkspaceID, spaces)
	}
}

func (x *Index) handleConversations(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	q, ok := queryOf(w, r)
	if !ok {
		return
	}
	res, err := x.SearchConversations(r.Context(), u.ID, m.WorkspaceID, q)
	if searchFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type PaletteResults struct {
	Places        PlaceResults         `json:"places"`
	Docs          []Result             `json:"docs"`
	Cards         []CardResult         `json:"cards"`
	Records       []RecordResult       `json:"records"`
	Conversations []ConversationResult `json:"conversations"`
	Incomplete    bool                 `json:"incomplete"`
}

func paletteLimit(r *http.Request) (int, error) {
	for _, pair := range strings.Split(r.URL.RawQuery, "&") {
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		if key, err := url.QueryUnescape(rawKey); err != nil || key != "limit" {
			continue
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			return 0, errPaletteLimit
		}
		n, err := strconv.Atoi(value)
		if err != nil {
			return 0, errPaletteLimit
		}
		return n, nil
	}
	return PaletteDefaultLimit, nil
}

func (x *Index) handlePalette(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		q := Query{Text: r.URL.Query().Get("q")}
		var err error
		if q.Limit, err = paletteLimit(r); searchFailed(w, r, err) {
			return
		}
		spaces, err := c.Readable(r.Context(), u.ID, m.WorkspaceID)
		if err != nil {
			serverError(w, r, err)
			return
		}
		held, err := x.holdPlaces(r.Context(), c, u.ID, m.WorkspaceID, spaces, q.Text, q.Limit)
		if searchFailed(w, r, err) {
			return
		}
		q.FullTextOnly = true
		docs, err := x.Search(r.Context(), c, u.ID, m.WorkspaceID, spaces, q)
		if searchFailed(w, r, err) {
			return
		}
		cards, err := x.SearchCards(r.Context(), c, u.ID, m.WorkspaceID, spaces, q)
		if searchFailed(w, r, err) {
			return
		}
		records, err := x.SearchRecords(r.Context(), c, u.ID, m.WorkspaceID, spaces, q)
		if searchFailed(w, r, err) {
			return
		}
		conversations, err := x.SearchConversations(r.Context(), u.ID, m.WorkspaceID, q)
		if searchFailed(w, r, err) {
			return
		}
		places, err := x.releasePlaces(r.Context(), c, u.ID, m.WorkspaceID, spaces, held)
		if searchFailed(w, r, err) {
			return
		}
		writeJSON(w, http.StatusOK, PaletteResults{
			Places: places, Docs: docs.Results, Cards: cards.Results, Records: records.Results,
			Conversations: conversations.Results,
			Incomplete:    cards.Incomplete || records.Incomplete || conversations.Incomplete,
		})
	}
}

type searchRequest struct {
	Q      string `json:"q"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

func (x *Index) search(w http.ResponseWriter, r *http.Request, c *access.Checker, userID, workspaceID int64, spaces []access.Space) {
	var q Query
	if r.Method == http.MethodPost {
		var req searchRequest
		if !readJSON(w, r, &req) {
			return
		}
		if req.Limit < 0 || req.Offset < 0 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "limit and offset must be numbers, 0 or more")
			return
		}
		q = Query{Text: req.Q, Limit: req.Limit, Offset: req.Offset}
	} else {
		var ok bool
		q = Query{Text: r.URL.Query().Get("q"), FullTextOnly: true}
		if q.Limit, ok = queryInt(w, r, "limit"); !ok {
			return
		}
		if q.Offset, ok = queryInt(w, r, "offset"); !ok {
			return
		}
	}
	res, err := x.Search(r.Context(), c, userID, workspaceID, spaces, q)
	if searchFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (x *Index) searchCards(w http.ResponseWriter, r *http.Request, c *access.Checker, userID, workspaceID int64, spaces []access.Space) {
	q := Query{Text: r.URL.Query().Get("q")}
	var ok bool
	if q.Limit, ok = queryInt(w, r, "limit"); !ok {
		return
	}
	if q.Offset, ok = queryInt(w, r, "offset"); !ok {
		return
	}
	res, err := x.SearchCards(r.Context(), c, userID, workspaceID, spaces, q)
	if searchFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (x *Index) searchRecords(w http.ResponseWriter, r *http.Request, c *access.Checker, userID, workspaceID int64, spaces []access.Space) {
	q, ok := queryOf(w, r)
	if !ok {
		return
	}
	res, err := x.SearchRecords(r.Context(), c, userID, workspaceID, spaces, q)
	if searchFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func queryOf(w http.ResponseWriter, r *http.Request) (Query, bool) {
	q := Query{Text: r.URL.Query().Get("q")}
	var ok bool
	if q.Limit, ok = queryInt(w, r, "limit"); !ok {
		return Query{}, false
	}
	if q.Offset, ok = queryInt(w, r, "offset"); !ok {
		return Query{}, false
	}
	return q, true
}

func searchFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, ErrInvalid):
		code, params := apierr.CodeBadRequest, apierr.Params(nil)
		if e := (*invalidError)(nil); errors.As(err, &e) {
			code, params = e.code, e.params
		}
		apierr.Write(w, http.StatusBadRequest, code, err.Error(), params)
	default:
		serverError(w, r, err)
	}
	return true
}

func queryInt(w http.ResponseWriter, r *http.Request, name string) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, name+" must be a number, 0 or more")
		return 0, false
	}
	return n, true
}

type settingsReply struct {
	Embeddings *Embeddings `json:"embeddings"`
	Documents  int         `json:"documents"`
	Pending    int         `json:"pending"`
}

func (x *Index) settings(ctx context.Context, workspaceID int64) (settingsReply, error) {
	var reply settingsReply
	e, _, err := x.embeddings(ctx, workspaceID)
	switch {
	case err == nil:
		reply.Embeddings = &e
	case !errors.Is(err, errNoEmbeddings):
		return settingsReply{}, err
	}
	err = x.db.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM search_docs d JOIN spaces sp ON sp.id = d.space_id WHERE sp.workspace_id = ?),
			(SELECT count(*) `+pendingSQL+` AND sp.workspace_id = ?)`, workspaceID, workspaceID).
		Scan(&reply.Documents, &reply.Pending)
	return reply, err
}

func (x *Index) handleSettings(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	reply, err := x.settings(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

const probeTimeout = 30 * time.Second

func (x *Index) handleSetSettings(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	var req struct {
		Embeddings *struct {
			Account int64  `json:"account"`
			Model   string `json:"model"`
		} `json:"embeddings"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	var e *Embeddings
	if req.Embeddings != nil {
		model := strings.TrimSpace(req.Embeddings.Model)
		if model == "" || len(model) > maxModelLen || strings.ContainsFunc(model, unicode.IsControl) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeEmbeddingsModelInvalid,
				fmt.Sprintf("embeddings.model must be 1 to %d printable characters", maxModelLen), apierr.Params{"max": maxModelLen})
			return
		}
		ep, err := x.providers.WorkspaceEndpoint(r.Context(), m.WorkspaceID, req.Embeddings.Account)
		if errors.Is(err, providers.ErrAccountNotFound) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeEmbeddingsAccountInvalid, "embeddings.account must be one of this workspace's provider accounts")
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
		_, used, err := x.embed(ctx, ep, model, []string{"taskto.ai"})
		cancel()
		if err == nil {
			x.recordEmbedUsage(r.Context(), u.ID, m.WorkspaceID, ep, model, used)
		}
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			slog.Warn("search: an embeddings model was refused", "provider", ep, "err", err)
			if refused := egress.Refusal(err); refused != nil {
				apierr.WriteError(w, refused.APIError(""))
				return
			}
			apierr.Write(w, http.StatusBadRequest, apierr.CodeEmbeddingsFailed, "the account's endpoint didn't return embeddings for this model")
			return
		}
		e = &Embeddings{Account: req.Embeddings.Account, Provider: ep.Provider, Model: model}
	}
	if err := x.setEmbeddings(r.Context(), m.WorkspaceID, u.ID, e); err != nil {
		serverError(w, r, err)
		return
	}
	reply, err := x.settings(r.Context(), m.WorkspaceID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

func (x *Index) handleConsent(w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	c, err := x.consent(r.Context(), sp)
	if errors.Is(err, access.ErrNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "no such space")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (x *Index) handleSetConsent(c *access.Checker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		x.setConsentRoute(c, w, r)
	}
}

func (x *Index) setConsentRoute(c *access.Checker, w http.ResponseWriter, r *http.Request) {
	sp, _ := access.SpaceFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	if sp.Role != access.RoleOwner && sp.Role != access.RoleEditor {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConsentForbidden, "only the space's owner or one of its editors can change this")
		return
	}
	var req struct {
		Enabled  *bool            `json:"enabled"`
		Endpoint *ConsentEndpoint `json:"endpoint"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Enabled == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "enabled is required")
		return
	}
	if x.afterConsentBody != nil {
		x.afterConsentBody()
	}
	authorize := func(ctx context.Context, tx *sql.Tx) error {
		cur, err := c.CheckTx(ctx, tx, u.ID, sp.ID)
		if err != nil {
			return err
		}
		if cur.Role != access.RoleOwner && cur.Role != access.RoleEditor {
			return errConsentForbidden
		}
		return nil
	}
	err := x.setConsent(r.Context(), sp, u.ID, *req.Enabled, req.Endpoint, authorize)
	if errors.Is(err, errConsentForbidden) {
		apierr.Write(w, http.StatusForbidden, apierr.CodeConsentForbidden, "only the space's owner or one of its editors can change this")
		return
	}
	if errors.Is(err, access.ErrNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "no such space")
		return
	}
	if errors.Is(err, errNoConsentEndpoint) {
		apierr.Write(w, http.StatusConflict, apierr.CodeConsentNoModel, "this workspace has no embeddings model to consent to")
		return
	}
	if errors.Is(err, errConsentEndpointChanged) {
		apierr.Write(w, http.StatusConflict, apierr.CodeConsentEndpointChanged, "the workspace's embeddings endpoint has changed: review it, then consent again")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	reply, err := x.consent(r.Context(), sp)
	if errors.Is(err, access.ErrNotFound) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "no such space")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

const maxRequest = 64 << 10

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequest))
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			return true
		}
		err = errors.New("one object expected")
	}
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeRequestTooLarge,
			fmt.Sprintf("the request body is over %d bytes", maxRequest), apierr.Params{"max": maxRequest})
		return false
	}
	apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
	return false
}

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.Error("search: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("search: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
