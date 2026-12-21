package skills

import (
	"context"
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

var ErrGalleryChanged = apierr.New(http.StatusConflict, apierr.CodeGalleryListingChanging, "review the current listing")

type Release struct {
	Input
	Version int
	Source  string
	Check   func(*sql.Tx) error
}

func (r Release) origin() string { return fmt.Sprintf("gallery:%s@%d#%s", r.Name, r.Version, r.Source) }

type Copy struct {
	ID     int64
	origin string
}

func (c Copy) UpdatableTo(r Release) bool {
	label, source, _ := strings.Cut(c.origin, "#")
	name, v, _ := strings.Cut(label, "@")
	version, err := strconv.Atoi(v)
	return err == nil && name == "gallery:"+r.Name && source != "" && source == r.Source && version < r.Version
}

func (s *Store) Copies(ctx context.Context, o Owner, actor int64) (list []Copy, err error) {
	err = s.spaces.Snapshot(ctx, func(_ *access.Checker, tx *sql.Tx) error {
		manages, err := s.authorize(ctx, tx, o, actor)
		if err != nil || !manages {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, origin FROM skills WHERE `+ownerWhere+` AND origin LIKE 'gallery:%#%' ORDER BY id`, o.args()...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c Copy
			if err := rows.Scan(&c.ID, &c.origin); err != nil {
				return err
			}
			list = append(list, c)
		}
		return rows.Err()
	})
	return list, err
}

func (s *Store) Install(ctx context.Context, o Owner, user, replace int64, r Release) (Skill, error) {
	if err := ValidateInput(r.Input); err != nil {
		return Skill{}, err
	}
	if replace == 0 {
		in := r.Input
		in.Origin = r.origin()
		for n := 1; n <= MaxPerOwner+1; n++ {
			if n > 1 {
				suffix := "-" + strconv.Itoa(n)
				in.Name = strings.TrimRight(r.Name[:min(len(r.Name), 40-len(suffix))], "-") + suffix
			}
			sk, err := s.create(ctx, o, user, in, r.Check, nil)
			var ae *apierr.Error
			if !errors.As(err, &ae) || ae.Code != apierr.CodeSkillNameTaken {
				return sk, err
			}
		}
		return Skill{}, nameTaken()
	}
	var sk Skill
	err := s.write(ctx, o, user, func(tx *sql.Tx) error {
		if err := r.Check(tx); err != nil {
			return err
		}
		var origin string
		err := tx.QueryRowContext(ctx, `SELECT origin FROM skills WHERE id=? AND `+ownerWhere, append([]any{replace}, o.args()...)...).Scan(&origin)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !(Copy{ID: replace, origin: origin}).UpdatableTo(r) {
			return ErrGalleryChanged
		}
		sk, err = scan(tx.QueryRowContext(ctx, `UPDATE skills SET title=?,description=?,body=?,origin=?,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE id=? RETURNING `+columns, r.Title, r.Description, r.Body, r.origin(), replace))
		if err != nil || !o.audited() {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: o.WorkspaceID, Actor: user, Action: audit.SkillUpdated, TargetType: audit.TargetSkill, Target: replace, Details: o.details(sk.Name, []string{"title", "description", "body"})})
	})
	return sk, err
}

func (s *Store) InstallFolder(ctx context.Context, sp access.Space, user auth.User, folder string, r Release) (Skill, error) {
	path := ".agents/skills/" + r.Name + "/SKILL.md"
	if folder != "" {
		path = folder + "/" + path
	}
	if _, _, ok := folderPath(path); s.kb == nil || !ok || knowledge.IsPersonalFile(sp, path) {
		return Skill{}, ErrNotFound
	}
	guard := func() error {
		return s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
			current, err := snap.Check(ctx, user.ID, sp.ID)
			if err != nil {
				return err
			}
			if current.WorkspaceID != sp.WorkspaceID || current.Generation != sp.Generation || !current.Access.Allows(access.Write) {
				return access.ErrNotFound
			}
			hidden, err := agentprivate.Hidden(ctx, tx, sp, path)
			if err != nil {
				return err
			}
			if hidden {
				return ErrNotFound
			}
			return r.Check(tx)
		})
	}
	_, err := s.kb.PutIf(ctx, sp, path, []byte(r.Body), "", knowledge.Author{Name: user.Name, Email: user.Email}, "Install "+r.Name, guard)
	if errors.Is(err, knowledge.ErrConflict) {
		return Skill{}, nameTaken()
	}
	if errors.Is(err, knowledge.ErrInvalid) {
		return Skill{}, ErrNotFound
	}
	if err != nil {
		return Skill{}, err
	}
	return Skill{Scope: ScopeFolder, Name: r.Name, Title: r.Title, Description: r.Description, Origin: path, SpaceID: &sp.ID, Body: r.Body}, nil
}
