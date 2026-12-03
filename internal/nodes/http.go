package nodes

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/ratelimit"
)

func (s *Service) list(ctx context.Context, user int64) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.id,n.name,n.os,n.version,n.address,n.phrase,n.created_at,n.confirmed_at IS NOT NULL,(SELECT json_group_array(workspace_id) FROM (SELECT workspace_id FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id ORDER BY workspace_id)) FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.user_id=? AND n.identity=u.cli_identity AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id) AND n.removed_at IS NULL AND (n.confirmed_at IS NOT NULL OR n.expires_at>?) ORDER BY n.id`, user, s.now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		var n Node
		var workspaces string
		if err := rows.Scan(&n.ID, &n.Name, &n.OS, &n.Version, &n.Address, &n.Phrase, &n.CreatedAt, &n.Confirmed, &workspaces); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(workspaces), &n.Workspaces); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	limit := ratelimit.New(10, 10*time.Minute, time.Now)
	manage := func(f http.HandlerFunc) http.Handler {
		return auth.CSRF(accounts.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := auth.BearerToken(r); ok {
				apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
				return
			}
			f(w, r)
		})))
	}
	mux.Handle("POST /api/me/nodes/pairing", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		p, err := s.Create(r.Context(), u.ID)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusCreated, p)
	}))
	mux.Handle("GET /api/me/nodes", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		nodes, err := s.list(r.Context(), u.ID)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, NodeList{Nodes: nodes})
	}))
	mux.Handle("POST /api/me/nodes/{node}/confirm", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("node"), 10, 64)
		var exists int
		err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM nodes WHERE id=? AND user_id=? AND removed_at IS NULL`, id, u.ID).Scan(&exists)
		if err != nil {
			nodeFail(w, err)
			return
		}
		var req struct {
			Workspaces []int64 `json:"workspaces"`
		}
		if !nodeDecode(w, r, &req) {
			return
		}
		if err := s.Confirm(r.Context(), u.ID, id, req.Workspaces); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("DELETE /api/me/nodes/{node}", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("node"), 10, 64)
		if err := s.Revoke(r.Context(), u.ID, id); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("PUT /api/me/nodes/{node}/workspaces", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("node"), 10, 64)
		var req workspaceSet
		if !nodeDecode(w, r, &req) {
			return
		}
		if req.Workspaces == nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
			return
		}
		if err := s.SetWorkspaces(r.Context(), u.ID, id, *req.Workspaces); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /node/pair", func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Origin")) > 0 {
			nodeFail(w, ErrRefused)
			return
		}
		addr := audit.ClientFrom(r.Context())
		if addr == "" {
			addr, _, _ = net.SplitHostPort(r.RemoteAddr)
			if addr == "" {
				addr = r.RemoteAddr
			}
		}
		key := addr
		if ip, err := netip.ParseAddr(addr); err == nil {
			ip = ip.Unmap()
			if ip.Is6() {
				prefix, _ := ip.Prefix(64)
				key = prefix.String()
			} else {
				key = ip.String()
			}
		}
		if ok, _ := limit.Take(key); !ok {
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "pairing refused")
			return
		}
		var req struct {
			Code     string `json:"code"`
			Name     string `json:"name"`
			OS       string `json:"os"`
			Version  string `json:"version"`
			Protocol int    `json:"protocol"`
			Arch     string `json:"arch"`
		}
		if !nodeDecode(w, r, &req) {
			return
		}
		n, err := s.Redeem(r.Context(), req.Code, Metadata{Name: req.Name, OS: req.OS, Version: req.Version, Address: addr})
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusCreated, PairedNode{NodeID: n.ID, Credential: n.Credential, Phrase: n.Phrase})
	})
}

func nodeDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if trimmed := bytes.TrimSpace(body); err != nil || len(trimmed) == 0 || trimmed[0] != '{' {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	return true
}
func nodeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func nodeFail(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrRefused) || errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
		return
	}
	apierr.Internal(w)
}
