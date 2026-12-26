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
	"taskto.ai/taskto/internal/nodes/update"
	"taskto.ai/taskto/internal/ratelimit"
)

func (s *Service) list(ctx context.Context, user int64) (NodeList, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return NodeList{}, err
	}
	defer func() { _ = tx.Rollback() }()
	nodes, err := s.nodesOf(ctx, tx, user)
	if err != nil {
		return NodeList{}, err
	}
	off, err := workspacesOff(ctx, tx, user)
	if err != nil {
		return NodeList{}, err
	}
	doctors, err := s.doctorsOf(ctx, tx, user)
	if err != nil {
		return NodeList{}, err
	}
	for i := range nodes {
		if d, ok := doctors[nodes[i].ID]; ok {
			nodes[i].Doctor = &d
		}
		nodes[i].Online = nodes[i].Confirmed && s.reg.Client(user, nodes[i].ID) != nil
		nodes[i].Behind = update.Older(nodes[i].Version, s.serverVersion())
	}
	return NodeList{Nodes: nodes, WorkspacesOff: off}, nil
}

func workspacesOff(ctx context.Context, q querier, user int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT w.id FROM memberships m JOIN workspaces w ON w.id=m.workspace_id WHERE m.user_id=? AND w.nodes='off' ORDER BY w.id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Service) nodesOf(ctx context.Context, q querier, user int64) ([]Node, error) {
	rows, err := q.QueryContext(ctx, `SELECT n.id,n.name,n.os,n.version,n.address,n.phrase,n.install,n.created_at,n.confirmed_at IS NOT NULL,n.last_seen_at,n.last_address,(SELECT json_group_array(workspace_id) FROM (SELECT workspace_id FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id ORDER BY workspace_id)) FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.user_id=? AND n.identity=u.cli_identity AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id) AND n.removed_at IS NULL AND (n.confirmed_at IS NOT NULL OR n.expires_at>?) ORDER BY n.id`, user, s.now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Node{}
	for rows.Next() {
		var n Node
		var workspaces string
		var seen sql.NullInt64
		var address sql.NullString
		if err := rows.Scan(&n.ID, &n.Name, &n.OS, &n.Version, &n.Address, &n.Phrase, &n.Install, &n.CreatedAt, &n.Confirmed, &seen, &address, &workspaces); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(workspaces), &n.Workspaces); err != nil {
			return nil, err
		}
		if seen.Valid {
			at := time.UnixMilli(seen.Int64).UTC().Format(time.RFC3339)
			n.LastSeenAt = &at
		}
		if address.Valid {
			n.LastAddress = &address.String
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	accounts.OnAccountEnded(s.EndUser)
	accounts.OnMembershipRemoved(s.Recheck)
	accounts.OnNodesEnded(s.EndNodes)
	limit := ratelimit.New(10, 10*time.Minute, time.Now)
	manage := func(f http.HandlerFunc) http.Handler {
		return auth.CSRF(refuseBearer(accounts.RequireUser(f)))
	}
	mux.Handle("POST /api/me/nodes/pairing", manage(func(w http.ResponseWriter, r *http.Request) {
		var req reauthBody
		if !nodeDecode(w, r, &req, 16<<10) {
			return
		}
		var p NodePairing
		ok, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			p, err = s.createIn(ctx, tx, user)
			return err
		})
		if err != nil {
			nodeFail(w, err)
			return
		}
		if ok {
			nodeJSON(w, http.StatusCreated, p)
		}
	}))
	mux.Handle("GET /api/me/nodes", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		list, err := s.list(r.Context(), u.ID)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, list)
	}))
	mux.Handle("POST /api/me/nodes/{node}/confirm", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		var req struct {
			reauthBody
			Workspaces []int64 `json:"workspaces"`
		}
		if !nodeDecode(w, r, &req, 16<<10) {
			return
		}
		ok, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			return s.confirmIn(ctx, tx, user, id, req.Workspaces)
		})
		if err != nil {
			nodeFail(w, err)
			return
		}
		if ok {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.Handle("PATCH /api/me/nodes/{node}", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if !nodeDecode(w, r, &req, 4096) {
			return
		}
		if err := s.Rename(r.Context(), u.ID, id, req.Name); err != nil {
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
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		var req struct {
			reauthBody
			workspaceSet
		}
		if !nodeDecode(w, r, &req, 16<<10) {
			return
		}
		if req.Workspaces == nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
			return
		}
		if duplicated(*req.Workspaces) {
			nodeFail(w, ErrRefused)
			return
		}
		granted, err := s.grantedTo(r.Context(), u.ID, id)
		if err != nil {
			nodeFail(w, err)
			return
		}
		lost := false
		if adds(granted, *req.Workspaces) {
			ok, err := accounts.ReauthenticateWhen(w, r, req.Password, req.Code,
				func(ctx context.Context, tx *sql.Tx, user int64) (bool, error) {
					return s.addsIn(ctx, tx, user, id, *req.Workspaces)
				},
				func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
					lost, err = s.setWorkspacesIn(ctx, tx, user, id, *req.Workspaces, true)
					return err
				})
			if err != nil {
				nodeFail(w, err)
				return
			}
			if ok {
				s.endLostNode(id, lost)
				s.Recheck(u.ID)
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		if err := s.write(r.Context(), func(tx *sql.Tx) (err error) {
			lost, err = s.setWorkspacesIn(r.Context(), tx, u.ID, id, *req.Workspaces, false)
			return err
		}); err != nil {
			nodeFail(w, err)
			return
		}
		s.endLostNode(id, lost)
		s.Recheck(u.ID)
		w.WriteHeader(http.StatusNoContent)
	}))
	s.folderRoutes(mux, accounts, manage)
	s.terminalRoutes(mux, accounts, manage)
	s.activityRoute(mux, manage)
	doctorLimit := ratelimit.New(6, time.Minute, time.Now)
	mux.Handle("POST /api/me/nodes/{node}/doctor", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		if ok, _ := doctorLimit.Take(strconv.FormatInt(id, 10)); !ok {
			apierr.Write(w, http.StatusTooManyRequests, apierr.CodeBadRequest, "too many requests")
			return
		}
		if err := s.RefreshDoctor(r.Context(), u.ID, id); err != nil {
			nodeFail(w, err)
			return
		}
		list, err := s.list(r.Context(), u.ID)
		if err != nil {
			nodeFail(w, err)
			return
		}
		for _, n := range list.Nodes {
			if n.ID == id && n.Doctor != nil {
				nodeJSON(w, http.StatusOK, n.Doctor)
				return
			}
		}
		nodeFail(w, errDoctorUnavailable)
	}))
	mux.Handle("GET /api/me/nodes/waits", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		workspace, conversation := queryID(r, "workspace"), queryID(r, "conversation")
		if workspace < 0 || conversation < 0 || (conversation > 0) != (workspace > 0) {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "workspace and conversation are given together, as numbers")
			return
		}
		list, err := s.Waits(r.Context(), u.ID, workspace, conversation)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, list)
	}))
	mux.Handle("POST /api/me/nodes/{node}/waits", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		var req WaitRequest
		if !nodeDecode(w, r, &req, 2*MaxWaitContent) {
			return
		}
		wait, err := s.CreateWait(r.Context(), u.ID, id, req)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusCreated, wait)
	}))
	mux.Handle("DELETE /api/me/nodes/{node}/waits/{wait}", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		node, _ := strconv.ParseInt(r.PathValue("node"), 10, 64)
		wait, _ := strconv.ParseInt(r.PathValue("wait"), 10, 64)
		if err := s.CancelWait(r.Context(), u.ID, node, wait); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("GET /api/me/jobs", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		conversation := queryID(r, "conversation")
		if conversation < 0 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the conversation is a number")
			return
		}
		list, err := s.Jobs(r.Context(), u.ID, conversation)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, list)
	}))
	mux.Handle("POST /api/me/jobs/{job}/stop", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("job"), 10, 64)
		job, err := s.StopJob(r.Context(), u.ID, 0, id)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, job)
	}))
	mux.Handle("DELETE /api/me/jobs/{job}/wait", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("job"), 10, 64)
		if err := s.CancelJobWait(r.Context(), u.ID, id); err != nil {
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
		addr, key := clientAddr(r)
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
			Install  string `json:"install"`
		}
		if !nodeDecode(w, r, &req, 4096) {
			return
		}
		n, err := s.Redeem(r.Context(), req.Code, Metadata{Name: req.Name, OS: req.OS, Version: req.Version, Address: addr, Install: req.Install})
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusCreated, PairedNode{NodeID: n.ID, UserID: n.User, Identity: n.Identity, Credential: n.Credential, Phrase: n.Phrase})
	})
	s.tunnelRoutes(mux)
	s.toolsRoute(mux)
}

func clientAddr(r *http.Request) (string, string) {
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
	return addr, key
}

type reauthBody struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

func refuseBearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.BearerToken(r); ok {
			apierr.Write(w, http.StatusForbidden, apierr.CodeTokenRefused, "session required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Service) ownNode(w http.ResponseWriter, r *http.Request, user int64) int64 {
	id, _ := strconv.ParseInt(r.PathValue("node"), 10, 64)
	var exists int
	err := s.db.QueryRowContext(r.Context(), `SELECT 1 FROM nodes WHERE id=? AND user_id=? AND removed_at IS NULL`, id, user).Scan(&exists)
	if err != nil {
		nodeFail(w, err)
		return 0
	}
	return id
}

func nodeDecode(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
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
	switch {
	case errors.Is(err, ErrPairingLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodePairingLimit, "three pairing codes are already open")
		return
	case errors.Is(err, ErrTunnelBusy):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeTunnelBusy, "this computer already has a live connection")
		return
	case errors.Is(err, errNodeRevoked):
		apierr.Write(w, http.StatusForbidden, apierr.CodeNodeRevoked, "this computer was removed")
		return
	case errors.Is(err, errNodeAccountOff):
		apierr.Write(w, http.StatusForbidden, apierr.CodeNodesDisabled, "this computer's account is disabled")
		return
	case errors.Is(err, errNodeNoWorkspaces):
		apierr.Write(w, http.StatusForbidden, apierr.CodeNodeNoWorkspaces, "this computer serves no workspace")
		return
	case errors.Is(err, ErrWaitLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeWaitLimit, "twenty messages are already waiting for a computer")
		return
	case errors.Is(err, ErrWaitUnavailable):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeWaitUnavailable, "this message can't wait for this computer")
		return
	case errors.Is(err, ErrWaitInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the message, its entry or its hours are not valid")
		return
	case errors.Is(err, ErrWaitNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNodeWaitNotFound, "no such waiting message")
		return
	case errors.Is(err, ErrJobLimit):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeJobLimit, "too many background jobs are unfinished")
		return
	case errors.Is(err, ErrJobUnavailable):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeJobUnavailable, "a background job can't start for this conversation now")
		return
	case errors.Is(err, ErrJobNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNodeJobNotFound, "no such background job")
		return
	case errors.Is(err, ErrJobInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the background job is not valid")
		return
	case errors.Is(err, ErrInvalidName):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeNodeNameInvalid, "invalid computer name")
		return
	case errors.Is(err, ErrNodesOff):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodesOff, "computers are turned off in this workspace")
		return
	case errors.Is(err, ErrReauthRequired):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCurrentPasswordRequired, "enter your current password")
		return
	}
	if errors.Is(err, ErrRefused) || errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "not found")
		return
	}
	var coded *apierr.Error
	if errors.As(err, &coded) {
		apierr.Write(w, coded.Status, coded.Code, coded.Msg)
		return
	}
	apierr.Internal(w)
}

func queryID(r *http.Request, name string) int64 {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return -1
	}
	return id
}
