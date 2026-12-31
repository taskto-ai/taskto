package skills

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
)

const ScopeFolder Scope = "folder"

func (s *Store) WithKnowledge(kb *knowledge.Store) *Store {
	s.kb = kb
	return s
}

type FolderSkill struct {
	Skill
	Folder string `json:"folder"`
	Digest string `json:"digest"`
}

func folderPath(path string) (folder, name string, ok bool) {
	if access.CheckName(path) != nil || strings.Contains(path, ":") {
		return "", "", false
	}
	parts := strings.Split(path, "/")
	n := len(parts)
	if n < 4 || parts[n-1] != "SKILL.md" || parts[n-3] != "skills" || (parts[n-4] != ".claude" && parts[n-4] != ".agents") || validName(parts[n-2]) != nil {
		return "", "", false
	}
	return strings.Join(parts[:n-4], "/"), parts[n-2], true
}

func (s *Store) source(ctx context.Context, sp access.Space, path string) (FolderSkill, error) {
	folder, name, ok := folderPath(path)
	if !ok || knowledge.IsPersonalFile(sp, path) {
		return FolderSkill{}, ErrNotFound
	}
	data, err := s.kb.SkillText(ctx, sp, path, MaxBody)
	if err != nil || validBody(string(data)) != nil {
		return FolderSkill{}, ErrNotFound
	}
	body := strings.ReplaceAll(string(data), "\r\n", "\n")
	desc := name
	if front, ok := strings.CutPrefix(body, "---\n"); ok {
		if header, _, found := strings.Cut(front, "\n---\n"); found {
			for line := range strings.SplitSeq(header, "\n") {
				if value, found := strings.CutPrefix(line, "description:"); found {
					value = strings.Trim(strings.TrimSpace(value), "\"'")
					if textLength(value, MaxDescription, apierr.CodeSkillDescriptionLength, "description") == nil {
						desc = value
					}
				}
			}
		}
	}
	return FolderSkill{Skill: Skill{Scope: ScopeFolder, SpaceID: &sp.ID, Name: name, Title: name, Description: desc, Body: string(data), Origin: path}, Folder: folder, Digest: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

func (s *Store) folderAccess(ctx context.Context, tx *sql.Tx, sp access.Space, user int64) (agentprivate.Marks, error) {
	current, err := s.spaces.CheckTx(ctx, tx, user, sp.ID)
	if err != nil {
		return agentprivate.Marks{}, err
	}
	if current.Generation != sp.Generation || current.WorkspaceID != sp.WorkspaceID {
		return agentprivate.Marks{}, access.ErrNotFound
	}
	return agentprivate.Load(ctx, tx, current)
}

func (s *Store) scanFolder(ctx context.Context, sp access.Space, user int64, prefix string) ([]FolderSkill, error) {
	if prefix != "" && access.CheckName(prefix) != nil {
		return nil, ErrNotFound
	}
	marks, err := agentprivate.Load(ctx, s.db, sp)
	if err != nil {
		return nil, err
	}
	scan := knowledge.WikiContext(marks.Context(ctx), sp)
	found := []FolderSkill{}
	after := ""
	for {
		page, err := s.kb.List(scan, sp, prefix, after, knowledge.MaxListLimit)
		if err != nil {
			return nil, ErrNotFound
		}
		for _, entry := range page.Docs {
			if _, _, ok := folderPath(entry.Path); !ok || entry.Size > MaxBody {
				continue
			}
			if skill, err := s.source(scan, sp, entry.Path); err == nil {
				found = append(found, skill)
				if len(found) > MaxPerOwner {
					return nil, tooMany()
				}
			}
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	err = s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		now, err := s.folderAccess(ctx, tx, sp, user)
		if err != nil {
			return err
		}
		for i, sk := range found {
			if now.Hidden(sk.Origin) {
				return ErrNotFound
			}
			err := tx.QueryRowContext(ctx, `SELECT -id FROM folder_skills WHERE user_id=? AND space_id=? AND generation=? AND path=? AND digest=?`, user, sp.ID, sp.Generation, sk.Origin, sk.Digest).Scan(&found[i].ID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			found[i].Enabled = err == nil
		}
		return nil
	})
	return found, err
}

type folderChoice struct {
	Path         string `json:"path"`
	Digest       string `json:"digest"`
	Enabled      *bool  `json:"enabled"`
	Conversation int64  `json:"conversation"`
}

func tooMany() error {
	return apierr.New(http.StatusConflict, apierr.CodeTooManySkills, "too many skills", apierr.Params{"max": MaxPerOwner})
}

func exactlyOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) choose(ctx context.Context, sp access.Space, user int64, in folderChoice) error {
	if (in.Enabled == nil) == (in.Conversation == 0) {
		return ErrNotFound
	}
	folder, name, ok := folderPath(in.Path)
	if !ok {
		return ErrNotFound
	}
	owner := Owner{Scope: ScopeUser, WorkspaceID: sp.WorkspaceID, UserID: user}
	if in.Enabled != nil && !*in.Enabled {
		return s.write(ctx, owner, user, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `DELETE FROM folder_skills WHERE workspace_id=? AND user_id=? AND space_id=? AND path=?`, sp.WorkspaceID, user, sp.ID, in.Path)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return err
			}
			return noteFolderSkill(ctx, tx, audit.FolderSkillWithdrawn, sp.WorkspaceID, user)
		})
	}
	sk, err := s.source(ctx, sp, in.Path)
	if err != nil || sk.Digest != in.Digest {
		return ErrNotFound
	}
	return s.write(ctx, owner, user, func(tx *sql.Tx) error {
		marks, err := s.folderAccess(ctx, tx, sp, user)
		if err != nil {
			return err
		}
		if marks.Hidden(in.Path) {
			return ErrNotFound
		}
		if in.Conversation != 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO skill_folders SELECT c.id,f.space_id,f.generation,f.folder FROM conversations c JOIN folder_skills f
   ON f.workspace_id=c.workspace_id AND f.user_id=c.owner_id WHERE c.id=? AND c.workspace_id=? AND c.owner_id=? AND c.archived_at IS NULL
   AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=c.id)
   AND f.space_id=? AND f.generation=? AND f.path=? AND f.digest=?`, in.Conversation, sp.WorkspaceID, user, sp.ID, sp.Generation, in.Path, in.Digest)
			if isUniqueViolation(err) {
				return ErrNotFound
			}
			if err := exactlyOne(res, err); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE conversations SET owner_only_content = 1 WHERE id = ?`, in.Conversation)
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM folder_skills WHERE user_id=? AND space_id=? AND generation=? AND (path=? OR (folder=? AND name=?))`, user, sp.ID, sp.Generation, in.Path, folder, name); err != nil {
			return err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM folder_skills WHERE user_id=? AND workspace_id=?`, user, sp.WorkspaceID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxPerOwner {
			return tooMany()
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO folder_skills(workspace_id,user_id,space_id,generation,folder,path,digest,name) VALUES(?,?,?,?,?,?,?,?)`, sp.WorkspaceID, user, sp.ID, sp.Generation, folder, in.Path, in.Digest, name)
		if err != nil {
			return err
		}
		return noteFolderSkill(ctx, tx, audit.FolderSkillAllowed, sp.WorkspaceID, user)
	})
}

func noteFolderSkill(ctx context.Context, tx *sql.Tx, action string, workspace, user int64) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: action, TargetType: audit.TargetUser, Target: user})
}

type FolderApproval struct {
	ID      int64  `json:"id"`
	SpaceID int64  `json:"space_id"`
	Folder  string `json:"folder"`
	Path    string `json:"path"`
	Name    string `json:"name"`
}

type FolderApprovalList struct {
	Approvals []FolderApproval `json:"approvals" apitypes:"nonnull"`
}

func (s *Store) Approvals(ctx context.Context, workspace, user int64) ([]FolderApproval, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,space_id,folder,path,name FROM folder_skills WHERE workspace_id=? AND user_id=? ORDER BY space_id,path`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FolderApproval{}
	for rows.Next() {
		var a FolderApproval
		if err := rows.Scan(&a.ID, &a.SpaceID, &a.Folder, &a.Path, &a.Name); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Revoke(ctx context.Context, workspace, user, id int64) error {
	owner := Owner{Scope: ScopeUser, WorkspaceID: workspace, UserID: user}
	return s.write(ctx, owner, user, func(tx *sql.Tx) error {
		if err := exactlyOne(tx.ExecContext(ctx, `DELETE FROM folder_skills WHERE id=? AND workspace_id=? AND user_id=?`, id, workspace, user)); err != nil {
			return err
		}
		return noteFolderSkill(ctx, tx, audit.FolderSkillWithdrawn, workspace, user)
	})
}

func (s *Store) folderRoutes(mux *http.ServeMux, accounts *auth.Service, spaces *access.Checker) {
	const mine = "/api/me/workspaces/{workspace}/folder-skills"
	mux.Handle("GET "+mine, accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		member, _ := auth.MembershipFrom(r.Context())
		list, err := s.Approvals(r.Context(), member.WorkspaceID, caller(r))
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, FolderApprovalList{Approvals: list})
	})))
	mux.Handle("DELETE "+mine+"/{approval}", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		member, _ := auth.MembershipFrom(r.Context())
		id, _ := strconv.ParseInt(r.PathValue("approval"), 10, 64)
		if err := s.Revoke(r.Context(), member.WorkspaceID, caller(r), id); err != nil {
			fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	const route = "/api/workspaces/{workspace}/spaces/{space}/folder-skills"
	mux.Handle("GET "+route, spaces.RequireSpace(access.Read, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sp, _ := access.SpaceFrom(r.Context())
		list, err := s.scanFolder(r.Context(), sp, caller(r), r.URL.Query().Get("prefix"))
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, 200, list)
	})))
	mux.Handle("POST "+route, spaces.RequireSpace(access.Read, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sp, _ := access.SpaceFrom(r.Context())
		var in folderChoice
		if !readJSON(w, r, &in) {
			return
		}
		if err := s.choose(r.Context(), sp, caller(r), in); err != nil {
			fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
}

type pin struct {
	id           int64
	path, digest string
}

func (s *Store) pins(ctx context.Context, workspace, user, conversation int64) (sp access.Space, pins []pin, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		if _, ok, err := auth.MemberRole(ctx, tx, workspace, user); err != nil || !ok {
			return err
		}
		var folder string
		var id, generation int64
		err := tx.QueryRowContext(ctx, `SELECT f.space_id,f.generation,f.folder FROM skill_folders f JOIN conversations c ON c.id=f.conversation_id
   WHERE c.id=? AND c.workspace_id=? AND c.owner_id=? AND c.archived_at IS NULL AND NOT EXISTS(SELECT 1 FROM conversation_members m WHERE m.conversation_id=c.id)`, conversation, workspace, user).Scan(&id, &generation, &folder)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		sp, err = snap.Check(ctx, user, id)
		if errors.Is(err, access.ErrNotFound) || errors.Is(err, access.ErrKeptOffComputers) {
			return nil
		}
		if err != nil || sp.WorkspaceID != workspace || sp.Generation != generation {
			return err
		}
		marks, err := agentprivate.Load(ctx, tx, sp)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT -id,path,digest FROM folder_skills WHERE workspace_id=? AND user_id=? AND space_id=? AND generation=? AND folder=? ORDER BY path`, workspace, user, id, generation, folder)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p pin
			if err := rows.Scan(&p.id, &p.path, &p.digest); err != nil {
				return err
			}
			if !marks.Hidden(p.path) {
				pins = append(pins, p)
			}
		}
		return rows.Err()
	})
	return sp, pins, err
}

func (s *Store) withFolderSkills(ctx context.Context, workspace, user, conversation int64) ([]Skill, error) {
	if s.kb == nil || conversation == 0 {
		return s.ForUser(ctx, workspace, user)
	}
	sp, pins, err := s.pins(ctx, workspace, user, conversation)
	if err != nil {
		return nil, err
	}
	loaded := map[pin]Skill{}
	for _, p := range pins {
		if sk, err := s.source(ctx, sp, p.path); err == nil && sk.Digest == p.digest {
			sk.Enabled, sk.ID = true, p.id
			loaded[p] = sk.Skill
		}
	}
	all, err := s.ForUser(ctx, workspace, user)
	if err != nil || len(loaded) == 0 {
		return all, err
	}
	_, pins, err = s.pins(ctx, workspace, user, conversation)
	if err != nil {
		return nil, err
	}
	for _, p := range pins {
		if skill, ok := loaded[p]; ok {
			all = append(all, skill)
		}
	}
	return all, nil
}
