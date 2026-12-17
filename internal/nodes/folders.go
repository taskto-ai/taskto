package nodes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/nodefolders"
)

const (
	FolderShared  = "shared"
	FolderOffered = "offered"
	FolderMissing = "missing"

	folderListWait = 5 * time.Second
)

var (
	errFolderNotFound = apierr.New(http.StatusNotFound, apierr.CodeNodeFolderNotFound, "this computer doesn't offer that folder")
	errFolderOffline  = apierr.New(http.StatusConflict, apierr.CodeNodeOffline, "this computer isn't connected: check that it is on and online")
	errFolderChanged  = apierr.New(http.StatusConflict, apierr.CodeNodeFolderChanged, "this computer offers that folder differently now: look at it again before sharing")
	errFolderMode     = apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "write says whether the folder was shown as read-write")
)

type NodeFolder struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Write bool   `json:"write"`
	State string `json:"state"`
}

type NodeFolders struct {
	Online  bool         `json:"online"`
	Folders []NodeFolder `json:"folders" apitypes:"nonnull"`
}

type sharedFolder struct {
	share    int64
	folder   string
	label    string
	writable bool
}

func sharedFolders(ctx context.Context, q querier, user, node int64) ([]sharedFolder, error) {
	rows, err := q.QueryContext(ctx, `SELECT folder_id,label,writable FROM node_folders WHERE user_id=? AND node_id=? ORDER BY id`, user, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sharedFolder
	for rows.Next() {
		var f sharedFolder
		if err := rows.Scan(&f.folder, &f.label, &f.writable); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) folderClient(user, node int64) (*nodefolders.Client, bool) {
	to := s.reg.Client(user, node)
	if to == nil {
		return nil, false
	}
	return nodefolders.NewClient(&http.Client{Transport: to}, user), true
}

func (s *Service) reported(ctx context.Context, user, node int64) ([]nodefolders.Info, bool) {
	client, ok := s.folderClient(user, node)
	if !ok {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, folderListWait)
	defer cancel()
	infos, err := client.Folders(ctx)
	return infos, err == nil
}

func (s *Service) Folders(ctx context.Context, user, node int64) (NodeFolders, error) {
	if err := chooseCheck(ctx, s.db, user, node); err != nil {
		return NodeFolders{}, err
	}
	rows, err := sharedFolders(ctx, s.db, user, node)
	if err != nil {
		return NodeFolders{}, err
	}
	infos, online := s.reported(ctx, user, node)
	out := NodeFolders{Online: online, Folders: []NodeFolder{}}
	for _, row := range rows {
		f := NodeFolder{ID: row.folder, Label: row.label, Write: row.writable, State: FolderShared}
		if online {
			i := slices.IndexFunc(infos, func(info nodefolders.Info) bool { return info.ID == row.folder })
			if i < 0 {
				f.State = FolderMissing
			} else {
				f.Label, f.Write = infos[i].Label, row.writable && infos[i].Write
			}
		}
		out.Folders = append(out.Folders, f)
	}
	for _, info := range infos {
		if !slices.ContainsFunc(rows, func(r sharedFolder) bool { return r.folder == info.ID }) {
			out.Folders = append(out.Folders, NodeFolder{ID: info.ID, Label: info.Label, Write: info.Write, State: FolderOffered})
		}
	}
	return out, nil
}

func (s *Service) offered(ctx context.Context, user, node int64, folder string) (nodefolders.Info, error) {
	if err := chooseCheck(ctx, s.db, user, node); err != nil {
		return nodefolders.Info{}, err
	}
	infos, online := s.reported(ctx, user, node)
	if !online {
		return nodefolders.Info{}, errFolderOffline
	}
	i := slices.IndexFunc(infos, func(info nodefolders.Info) bool { return info.ID == folder })
	if i < 0 {
		return nodefolders.Info{}, errFolderNotFound
	}
	return infos[i], nil
}

func (s *Service) shareIn(ctx context.Context, tx *sql.Tx, user, node int64, info nodefolders.Info) error {
	if err := chooseCheck(ctx, tx, user, node); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO node_folders(node_id,user_id,folder_id,label,writable,shared_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(node_id,folder_id) DO UPDATE SET label=excluded.label,writable=excluded.writable,shared_at=excluded.shared_at`,
		node, user, info.ID, info.Label, info.Write, s.now().UnixMilli()); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeFolderShared, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"writable": info.Write}})
}

func (s *Service) Unshare(ctx context.Context, user, node int64, folder string) error {
	s.commits.Lock()
	defer s.commits.Unlock()
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := chooseCheck(ctx, tx, user, node); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM node_folders WHERE user_id=? AND node_id=? AND folder_id=?`, user, node, folder)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			if err != nil {
				return err
			}
			return errFolderNotFound
		}
		return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeFolderUnshared, TargetType: audit.TargetNode, Target: node, Details: audit.Details{}})
	})
}

type folderShareBody struct {
	reauthBody
	Folder string `json:"folder"`
	Write  *bool  `json:"write"`
}

func (s *Service) folderRoutes(mux *http.ServeMux, accounts *auth.Service, manage func(http.HandlerFunc) http.Handler) {
	mux.Handle("GET /api/me/nodes/{node}/folders", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		list, err := s.Folders(r.Context(), u.ID, id)
		if err != nil {
			nodeFail(w, err)
			return
		}
		nodeJSON(w, http.StatusOK, list)
	}))
	mux.Handle("POST /api/me/nodes/{node}/folders", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		var req folderShareBody
		if !nodeDecode(w, r, &req, 16<<10) {
			return
		}
		if !nodefolders.ValidID(req.Folder) {
			nodeFail(w, errFolderNotFound)
			return
		}
		if req.Write == nil {
			nodeFail(w, errFolderMode)
			return
		}
		info, err := s.offered(r.Context(), u.ID, id, req.Folder)
		if err != nil {
			nodeFail(w, err)
			return
		}
		if info.Write != *req.Write {
			nodeFail(w, errFolderChanged)
			return
		}
		ok, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) error {
			return s.shareIn(ctx, tx, user, id, info)
		})
		if err != nil {
			nodeFail(w, err)
			return
		}
		if ok {
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	mux.Handle("DELETE /api/me/nodes/{node}/folders/{folder}", manage(func(w http.ResponseWriter, r *http.Request) {
		u, _ := auth.UserFrom(r.Context())
		id := s.ownNode(w, r, u.ID)
		if id == 0 {
			return
		}
		if !nodefolders.ValidID(r.PathValue("folder")) {
			nodeFail(w, errFolderNotFound)
			return
		}
		if err := s.Unshare(r.Context(), u.ID, id, r.PathValue("folder")); err != nil {
			nodeFail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

type ComputerFolder struct {
	Computer     int64
	ComputerName string
	Folder       string
	Label        string
	Write        bool
	Online       bool
}

const usableFolderSQL = `SELECT f.id,f.label,f.writable FROM node_folders f JOIN nodes n ON n.id=f.node_id AND n.user_id=f.user_id JOIN users u ON u.id=f.user_id
	WHERE f.user_id=? AND f.node_id=? AND f.folder_id=? AND ` + computerPredicateSQL + ` AND u.disabled_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)
	AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id AND w.workspace_id=?)`

func (s *Service) usableFolder(ctx context.Context, q rowQuerier, user, workspace, node int64, folder string) (sharedFolder, error) {
	f := sharedFolder{folder: folder}
	err := q.QueryRowContext(ctx, usableFolderSQL, user, node, folder, workspace).Scan(&f.share, &f.label, &f.writable)
	if errors.Is(err, sql.ErrNoRows) {
		return sharedFolder{}, nodefolders.ErrWithdrawn
	}
	return f, err
}

func (s *Service) ComputerFolders(ctx context.Context, user, workspace int64) ([]ComputerFolder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.id,n.name,f.folder_id,f.label,f.writable FROM node_folders f JOIN nodes n ON n.id=f.node_id AND n.user_id=f.user_id JOIN users u ON u.id=f.user_id
		WHERE f.user_id=? AND `+computerPredicateSQL+` AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)
		AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id AND w.workspace_id=?) ORDER BY n.id,f.id`, user, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ComputerFolder
	for rows.Next() {
		var c ComputerFolder
		if err := rows.Scan(&c.Computer, &c.ComputerName, &c.Folder, &c.Label, &c.Write); err != nil {
			return nil, err
		}
		c.Online = s.reg.Client(user, c.Computer) != nil
		out = append(out, c)
	}
	return out, rows.Err()
}

type withdrawable struct {
	check func(context.Context) error
	to    http.RoundTripper
}

func (t withdrawable) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/abort") {
		if err := t.check(req.Context()); err != nil {
			return nil, err
		}
	}
	return t.to.RoundTrip(req)
}

func (s *Service) FolderAccess(ctx context.Context, user, workspace, node int64, folder string, write bool) (*nodefolders.Client, error) {
	row, err := s.usableFolder(ctx, s.db, user, workspace, node, folder)
	if err != nil {
		return nil, err
	}
	if write && !row.writable {
		return nil, nodefolders.ErrReadOnly
	}
	to := s.reg.Client(user, node)
	if to == nil {
		return nil, nodefolders.ErrOffline
	}
	check := func(ctx context.Context) error {
		now, err := s.usableFolder(ctx, s.db, user, workspace, node, folder)
		if err != nil {
			return err
		}
		if now.share != row.share || (write && !now.writable) {
			return nodefolders.ErrWithdrawn
		}
		return nil
	}
	gate := func(ctx context.Context, send func() error) error {
		s.commits.RLock()
		defer s.commits.RUnlock()
		if err := check(ctx); err != nil {
			return err
		}
		return send()
	}
	return nodefolders.NewClient(&http.Client{Transport: withdrawable{check: check, to: to}}, user).WithCommitGate(gate), nil
}
