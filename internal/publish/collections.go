package publish

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/recordaccess"
	"taskto.ai/taskto/internal/recordstore"
)

const (
	CollectionLinkPrefix = "/api/public/c/"
	CollectionPageSize   = 50
)

type CollectionLinkRequest struct {
	AppID      int64                `json:"app_id,omitempty"`
	Collection string               `json:"collection"`
	Title      string               `json:"title"`
	Filters    []recordstore.Filter `json:"filters"`
	Fields     []string             `json:"fields"`
	Desc       bool                 `json:"desc"`
}

type CollectionLink struct {
	ID            int64                `json:"id"`
	SpaceID       int64                `json:"space_id"`
	AppID         int64                `json:"app_id,omitempty"`
	Collection    string               `json:"collection"`
	Title         string               `json:"title"`
	Filters       []recordstore.Filter `json:"filters" apitypes:"nonnull"`
	Fields        []string             `json:"fields" apitypes:"nonnull"`
	Desc          bool                 `json:"desc"`
	TokenHint     string               `json:"token_hint"`
	CreatedBy     *int64               `json:"created_by"`
	CreatedByName string               `json:"created_by_name"`
	CreatedAt     string               `json:"created_at"`
	Views         int64                `json:"views"`
}

type CollectionLinkCreated struct {
	Link CollectionLink `json:"link"`
	URL  string         `json:"url"`
}

type CollectionLinkList struct {
	Enabled   bool             `json:"enabled"`
	Available bool             `json:"available"`
	Links     []CollectionLink `json:"links" apitypes:"nonnull"`
}

type PublicCollection struct {
	Title  string           `json:"title"`
	Fields []string         `json:"fields" apitypes:"nonnull"`
	Rows   []map[string]any `json:"rows" apitypes:"json"`
	Next   string           `json:"next,omitempty"`
}

func (s *Service) WithRecords(records *recordstore.Service) *Service {
	s.records = records
	return s
}

const linkColumns = `l.id, l.space_id, ifnull(c.app_id, 0), c.name, l.title, l.spec, l.token_hint, l.created_by,
	COALESCE((SELECT name FROM users WHERE users.id = l.created_by), ''), l.created_at, l.views`

const linkFrom = ` FROM collection_links l JOIN record_collections c ON c.id = l.collection_id`

func scanLink(row scanner, extra ...any) (CollectionLink, error) {
	var l CollectionLink
	var spec string
	err := row.Scan(append([]any{&l.ID, &l.SpaceID, &l.AppID, &l.Collection, &l.Title, &spec, &l.TokenHint, &l.CreatedBy, &l.CreatedByName, &l.CreatedAt, &l.Views}, extra...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	var parsed recordstore.LinkSpec
	if err := json.Unmarshal([]byte(spec), &parsed); err != nil {
		return l, err
	}
	l.Filters, l.Fields, l.Desc = parsed.Filters, parsed.Fields, parsed.Desc
	return l, nil
}

func linkRefusal(err error) error {
	var refused *recordstore.Error
	switch {
	case errors.As(err, &refused):
		return apierr.New(http.StatusBadRequest, apierr.CodeRecordInvalid, refused.Error(), apierr.Params{"reason": string(refused.Reason), "field": refused.Field})
	case errors.Is(err, recordstore.ErrNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeRecordCollectionNotFound, err.Error())
	case errors.Is(err, recordaccess.ErrForbidden):
		return apierr.New(http.StatusForbidden, apierr.CodeRecordForbidden, err.Error())
	case errors.Is(err, access.ErrAppNotFound):
		return apierr.New(http.StatusNotFound, apierr.CodeNotFound, err.Error())
	}
	return err
}

func (s *Service) mayLinkApp(ctx context.Context, checker *access.Checker, actor int64, sp access.Space, appID int64) error {
	if appID == 0 {
		return nil
	}
	acc, err := checker.App(ctx, actor, sp.ID, appID)
	switch {
	case err != nil:
		return err
	case !acc.View:
		return access.ErrAppNotFound
	case !acc.Publish:
		return errFormForbidden
	}
	return nil
}

func (s *Service) CreateCollectionLink(ctx context.Context, actor int64, sp access.Space, req CollectionLinkRequest) (CollectionLinkCreated, error) {
	if s.records == nil || req.AppID < 0 {
		return CollectionLinkCreated{}, ErrNotFound
	}
	title, err := cleanTitle(req.Title, req.Collection)
	if err != nil {
		return CollectionLinkCreated{}, err
	}
	if s.publicURL == "" {
		return CollectionLinkCreated{}, errNoPublicURL
	}
	spec := recordstore.LinkSpec{Filters: req.Filters, Fields: req.Fields, Desc: req.Desc}
	raw, err := json.Marshal(spec)
	if err != nil {
		return CollectionLinkCreated{}, err
	}
	token, hash, sealed, err := s.newToken("public")
	if err != nil {
		return CollectionLinkCreated{}, err
	}
	var created CollectionLink
	err = s.writeSpace(ctx, actor, sp, true, func(tx *sql.Tx) error {
		if err := s.mayLinkApp(ctx, s.spaces.On(tx), actor, sp, req.AppID); err != nil {
			return linkRefusal(err)
		}
		col, err := s.records.CheckLinkTx(ctx, tx, actor, recordstore.Place{Space: sp, AppID: req.AppID}, req.Collection, spec)
		if err != nil {
			return linkRefusal(err)
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO collection_links (workspace_id, space_id, space_generation, collection_id, title, spec, token_hash, token_hint, token_sealed, created_by)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			sp.WorkspaceID, sp.ID, sp.Generation, col.ID, title, string(raw), hash, token[len(token)-4:], sealed, actor).Scan(&id); err != nil {
			return err
		}
		if created, err = scanLink(tx.QueryRowContext(ctx, `SELECT `+linkColumns+linkFrom+` WHERE l.id = ?`, id)); err != nil {
			return err
		}
		return s.recordLink(ctx, tx, actor, audit.CollectionLinkCreated, created, sp)
	})
	if err != nil {
		return CollectionLinkCreated{}, err
	}
	return CollectionLinkCreated{Link: created, URL: s.publicURL + CollectionLinkPrefix + token}, nil
}

func (s *Service) recordLink(ctx context.Context, tx *sql.Tx, actor int64, action string, l CollectionLink, sp access.Space) error {
	return audit.Record(ctx, tx, audit.Event{Workspace: sp.WorkspaceID, Actor: actor, Action: action,
		TargetType: audit.TargetCollectionLink, Target: l.ID,
		Details: audit.Details{"space_id": sp.ID, "app": l.AppID != 0}})
}

func liveLink(ctx context.Context, q rower, id int64, sp access.Space, more string, into ...any) (CollectionLink, error) {
	return scanLink(q.QueryRowContext(ctx, `SELECT `+linkColumns+more+linkFrom+`
		WHERE l.id = ? AND l.workspace_id = ? AND l.space_id = ? AND l.space_generation = ? AND l.revoked_at IS NULL`,
		id, sp.WorkspaceID, sp.ID, sp.Generation), into...)
}

func (s *Service) linkManagedBy(ctx context.Context, tx *sql.Tx, checker *access.Checker, actor int64, sp access.Space, l CollectionLink, otherwise error) error {
	if l.AppID != 0 {
		if acc, err := checker.App(ctx, actor, sp.ID, l.AppID); err != nil || !acc.View {
			return ErrNotFound
		}
	}
	if l.CreatedBy != nil && *l.CreatedBy == actor {
		return nil
	}
	return mustAdmin(ctx, tx, sp.WorkspaceID, actor, otherwise)
}

func (s *Service) RevokeCollectionLink(ctx context.Context, actor int64, sp access.Space, id int64) error {
	return s.writeSpace(ctx, actor, sp, false, func(tx *sql.Tx) error {
		l, err := liveLink(ctx, tx, id, sp, "")
		if err != nil {
			return err
		}
		if err := s.linkManagedBy(ctx, tx, s.spaces.On(tx), actor, sp, l, errNotPublisher); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE collection_links SET revoked_at = `+now+`, revoked_by = ?, token_sealed = NULL WHERE id = ?`, actor, id); err != nil {
			return err
		}
		return s.recordLink(ctx, tx, actor, audit.CollectionLinkRevoked, l, sp)
	})
}

func (s *Service) CollectionLinkDetail(ctx context.Context, actor int64, sp access.Space, id int64) (out CollectionLinkCreated, err error) {
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		if err := s.mayWrite(ctx, tx, actor, sp); err != nil {
			return err
		}
		var hash string
		var sealed []byte
		l, err := liveLink(ctx, tx, id, sp, `, l.token_hash, l.token_sealed`, &hash, &sealed)
		if err != nil {
			return err
		}
		if err := s.linkManagedBy(ctx, tx, snap, actor, sp, l, ErrNotFound); err != nil {
			return err
		}
		token, err := s.key.Open(sealed, []byte(hash))
		if err != nil {
			return err
		}
		out = CollectionLinkCreated{Link: l, URL: s.publicURL + CollectionLinkPrefix + string(token)}
		return nil
	})
	return out, err
}

func (s *Service) CollectionLinks(ctx context.Context, actor int64, sp access.Space) (CollectionLinkList, error) {
	out := CollectionLinkList{Available: s.publicURL != "", Links: []CollectionLink{}}
	err := s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		if err := s.mayWrite(ctx, tx, actor, sp); err != nil {
			return err
		}
		on, err := publicLinks(ctx, tx, sp.WorkspaceID)
		if err != nil {
			return err
		}
		out.Enabled = out.Available && on == "on"
		rows, err := tx.QueryContext(ctx, `SELECT `+linkColumns+linkFrom+`
			WHERE l.workspace_id = ? AND l.space_id = ? AND l.space_generation = ? AND l.revoked_at IS NULL ORDER BY l.id`,
			sp.WorkspaceID, sp.ID, sp.Generation)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			l, err := scanLink(rows)
			if err != nil {
				return err
			}
			if l.AppID != 0 {
				if acc, err := snap.App(ctx, actor, sp.ID, l.AppID); err != nil || !acc.View {
					continue
				}
			}
			out.Links = append(out.Links, l)
		}
		return rows.Err()
	})
	return out, err
}

type linkVisit struct {
	id, maker, collection, appID int64
	space                        access.Space
	title                        string
	spec                         recordstore.LinkSpec
}

func (s *Service) findLinkTx(ctx context.Context, tx *sql.Tx, token string) (linkVisit, error) {
	var v linkVisit
	var spec string
	err := tx.QueryRowContext(ctx, `
		SELECT l.id, l.created_by, l.collection_id, ifnull(c.app_id, 0), l.space_id, l.workspace_id, l.space_generation, l.title, l.spec
		FROM collection_links l
		JOIN record_collections c ON c.id = l.collection_id AND c.space_id = l.space_id AND c.space_generation = l.space_generation
		JOIN workspaces w ON w.id = l.workspace_id AND w.public_links = 'on'
		JOIN spaces s ON s.id = l.space_id AND s.generation = l.space_generation AND s.workspace_id = l.workspace_id AND s.archived_at IS NULL
		WHERE l.token_hash = ? AND l.revoked_at IS NULL AND l.created_by IS NOT NULL`, s.hash(token)).
		Scan(&v.id, &v.maker, &v.collection, &v.appID, &v.space.ID, &v.space.WorkspaceID, &v.space.Generation, &v.title, &spec)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal([]byte(spec), &v.spec)
}

func goneIfRefused(err error) error {
	for _, gone := range []error{access.ErrNotFound, access.ErrAppNotFound, errFormForbidden, recordstore.ErrNotFound, recordstore.ErrLinkGone, recordaccess.ErrForbidden} {
		if errors.Is(err, gone) {
			return ErrNotFound
		}
	}
	return linkRefusal(err)
}

func (s *Service) CollectionPage(ctx context.Context, token, cursor string) (page PublicCollection, id int64, err error) {
	if s.records == nil {
		return page, 0, ErrNotFound
	}
	size := min(CollectionPageSize, s.records.Limits().PageSize)
	err = s.spaces.Snapshot(ctx, func(snap *access.Checker, tx *sql.Tx) error {
		v, err := s.findLinkTx(ctx, tx, token)
		if err != nil {
			return err
		}
		if err := s.mayLinkApp(ctx, snap, v.maker, v.space, v.appID); err != nil {
			return goneIfRefused(err)
		}
		got, err := s.records.LinkPageTx(ctx, tx, v.maker, recordstore.Place{Space: v.space, AppID: v.appID}, v.collection, v.spec, cursor, size)
		if err != nil {
			return goneIfRefused(err)
		}
		id, page = v.id, PublicCollection{Title: v.title, Fields: v.spec.Fields, Rows: got.Rows, Next: got.Next}
		return nil
	})
	return page, id, err
}

func (s *Service) handleCollectionPage(w http.ResponseWriter, r *http.Request) {
	harden(w)
	if ok, wait := s.reads.Take("client:" + client(r)); !ok {
		tooManyReads(w, wait)
		return
	}
	token := r.PathValue("token")
	if !validToken(token) {
		apierr.WriteError(w, ErrNotFound)
		return
	}
	if ok, wait := s.reads.Take("token:" + s.hash(token)); !ok {
		tooManyReads(w, wait)
		return
	}
	page, id, err := s.CollectionPage(r.Context(), token, r.URL.Query().Get("cursor"))
	var refusal *apierr.Error
	switch {
	case errors.As(err, &refusal):
		apierr.WriteError(w, refusal)
		return
	case err != nil:
		if r.Context().Err() == nil {
			slog.Error("publish: reading a collection link", "err", err)
			apierr.Internal(w)
		}
		return
	}
	if _, err := s.db.ExecContext(r.Context(), `UPDATE collection_links SET views = views + 1 WHERE id = ?`, id); err != nil {
		slog.Warn("publish: counting a collection link's view", "err", err)
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Service) collectionRoutes(mux *http.ServeMux) {
	const base = "/api/workspaces/{workspace}/spaces/{space}/collection-links"
	write := func(h http.HandlerFunc) http.Handler { return s.spaces.RequireSpace(access.Write, h) }
	mux.Handle("GET "+base, write(func(w http.ResponseWriter, r *http.Request) {
		list, err := s.CollectionLinks(r.Context(), caller(r), spaceOf(r))
		reply(w, r, http.StatusOK, list, err)
	}))
	mux.Handle("POST "+base, write(func(w http.ResponseWriter, r *http.Request) {
		var req CollectionLinkRequest
		if !apierr.ReadJSON(w, r, &req, MaxFormBody) {
			return
		}
		created, err := s.CreateCollectionLink(r.Context(), caller(r), spaceOf(r), req)
		reply(w, r, http.StatusCreated, created, err)
	}))
	mux.Handle("GET "+base+"/{id}", write(func(w http.ResponseWriter, r *http.Request) {
		got, err := s.CollectionLinkDetail(r.Context(), caller(r), spaceOf(r), publicationID(r))
		reply(w, r, http.StatusOK, got, err)
	}))
	mux.Handle("DELETE "+base+"/{id}", write(func(w http.ResponseWriter, r *http.Request) {
		reply(w, r, http.StatusNoContent, nil, s.RevokeCollectionLink(r.Context(), caller(r), spaceOf(r), publicationID(r)))
	}))
	mux.HandleFunc("GET "+CollectionLinkPrefix+"{token}", s.handleCollectionPage)
}
