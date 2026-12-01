package nodes

import (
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

type nodeView struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	OS         string  `json:"os"`
	Version    string  `json:"version"`
	Address    string  `json:"address"`
	Phrase     string  `json:"phrase"`
	CreatedAt  string  `json:"created_at"`
	Confirmed  bool    `json:"confirmed"`
	Workspaces []int64 `json:"workspaces"`
}

func (s *Service) list(ctx context.Context, user int64) ([]nodeView, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.id,n.name,n.os,n.version,n.address,n.phrase,n.created_at,n.confirmed_at IS NOT NULL FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.user_id=? AND n.identity=u.cli_identity AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id) AND n.removed_at IS NULL AND (n.confirmed_at IS NOT NULL OR n.expires_at>?) ORDER BY n.id`, user, s.now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []nodeView{}
	for rows.Next() {
		var n nodeView
		if err := rows.Scan(&n.ID, &n.Name, &n.OS, &n.Version, &n.Address, &n.Phrase, &n.CreatedAt, &n.Confirmed); err != nil {
			return nil, err
		}
		n.Workspaces = []int64{}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		ws, err := s.db.QueryContext(ctx, `SELECT workspace_id FROM node_workspaces WHERE node_id=? AND user_id=? ORDER BY workspace_id`, out[i].ID, user)
		if err != nil {
			return nil, err
		}
		for ws.Next() {
			var id int64
			if err := ws.Scan(&id); err != nil {
				ws.Close()
				return nil, err
			}
			out[i].Workspaces = append(out[i].Workspaces, id)
		}
		err = ws.Err()
		ws.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	limit := ratelimit.New(10, 10*time.Minute, time.Now)
	manage := func(f http.HandlerFunc) http.Handler {
		return auth.CSRF(accounts.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := auth.TokenFrom(r.Context()); ok {
				apierr.Write(w, http.StatusUnauthorized, apierr.CodeTokenRefused, "session required")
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
		nodeJSON(w, http.StatusCreated, map[string]any{"code": p.Code, "expires_at": p.ExpiresAt})
	}))
	mux.Handle("GET /api/me/nodes", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		nodes, err := s.list(r.Context(), u.ID)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, map[string]any{"nodes": nodes})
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
	mux.HandleFunc("POST /node/pair", func(w http.ResponseWriter, r *http.Request) {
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
		nodeJSON(w, http.StatusCreated, map[string]any{"node_id": n.ID, "credential": n.Credential, "phrase": n.Phrase})
	})
}

func nodeDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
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
