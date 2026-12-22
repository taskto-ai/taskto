package starterpacks

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/skills"
	"taskto.ai/taskto/internal/suspension"
)

const GlossaryFile = "glossary.md"

type Docs interface {
	Metadata(ctx context.Context, sp access.Space, name string) (knowledge.Entry, error)
	ReadText(ctx context.Context, sp access.Space, name, at string, maxSize int64) (knowledge.Doc, error)
	Put(ctx context.Context, sp access.Space, name string, content []byte, base string, by knowledge.Author, message string) (knowledge.Result, error)
}

type Quota interface {
	Check(ctx context.Context, q quota.Queryer, sp access.Space, adding int64) error
}

type Apps interface {
	InstallBundled(ctx context.Context, sp access.Space, userID int64, id string, version int, in apps.Install, within apps.CreatedHook) (apps.App, error)
}

type Skills interface {
	CreateAnd(ctx context.Context, o skills.Owner, actor int64, in skills.Input, after func(*sql.Tx, skills.Skill) error) (skills.Skill, error)
}

type Service struct {
	db     *sql.DB
	access *access.Checker
	docs   Docs
	quota  Quota
	boards Boards
	apps   Apps
	skills Skills
	pack   func(id string) (Pack, bool, error)

	templates func() ([]apps.Template, error)
	now       func() time.Time

	mu      sync.Mutex
	running map[int64]bool

	afterObject func(Item) error
	afterCommit func() error
	afterWrite  func(Item) error
	inInstall   func(context.Context, *sql.Tx, Item) error
	afterSkill  func(Item) error
}

func NewService(db *sql.DB, checker *access.Checker, docs Docs, quota Quota, boards Boards) *Service {
	return &Service{db: db, access: checker, docs: docs, quota: quota, boards: boards, pack: Get, templates: apps.Templates, now: time.Now, running: map[int64]bool{}}
}

func (s *Service) WithApps(a Apps) *Service {
	s.apps = a
	return s
}

func (s *Service) WithSkills(store Skills) *Service {
	s.skills = store
	return s
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type ledgerEntry struct {
	kind       Kind
	object     int64
	generation sql.NullInt64
}

type preview struct {
	*Service
	tx        *sql.Tx
	caller    int64
	workspace int64
	ledger    map[string]ledgerEntry
	byKey     map[string]*Item
	writable  map[string]bool
	skillsNow int
	orphans   []orphan
	adopt     bool
	files     glossaryFiles
}

func (s *Service) Preview(ctx context.Context, caller, workspace int64, packID, locale string, selected []string) (Plan, error) {
	var plan Plan
	err := s.withGlossaries(ctx, workspace, func(files glossaryFiles) (err error) {
		plan, err = s.previewWith(ctx, files, caller, workspace, packID, locale, selected)
		return err
	})
	return plan, err
}

func (s *Service) previewWith(ctx context.Context, files glossaryFiles, caller, workspace int64, packID, locale string, selected []string) (Plan, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Plan{}, err
	}
	defer func() { _ = tx.Rollback() }()
	plan, _, err := s.plan(ctx, tx, files, caller, workspace, packID, locale, selected)
	return plan, err
}

func (s *Service) plan(ctx context.Context, tx *sql.Tx, files glossaryFiles, caller, workspace int64, packID, locale string, selected []string) (Plan, *preview, error) {
	role, member, err := auth.MemberRole(ctx, tx, workspace, caller)
	if err != nil {
		return Plan{}, nil, err
	}
	if !member || role != auth.RoleAdmin {
		return Plan{}, nil, apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	pack, found, err := s.pack(packID)
	if err != nil {
		return Plan{}, nil, err
	}
	if !found {
		return Plan{}, nil, apierr.New(http.StatusNotFound, apierr.CodeStarterPackNotFound, "there is no such starter pack")
	}
	if !slices.Contains(Locales, locale) {
		return Plan{}, nil, apierr.New(http.StatusBadRequest, apierr.CodeStarterPackLocale, "a pack is previewed in one of its languages")
	}
	templates, err := s.templates()
	if err != nil {
		return Plan{}, nil, err
	}
	items := pack.items(locale, templates)
	known := map[string]bool{}
	for _, it := range items {
		known[it.Key] = true
	}
	for _, k := range selected {
		if !known[k] {
			return Plan{}, nil, apierr.New(http.StatusBadRequest, apierr.CodeStarterPackItem, "this item is not in the pack")
		}
	}
	name, _ := pack.Name.In(locale)
	description, _ := pack.Description.In(locale)
	plan := Plan{PackID: pack.ID, PackVersion: pack.Version, Locale: locale, Name: name, Description: description, Items: items}
	closing, err := suspension.Is(ctx, tx, workspace)
	if err != nil {
		return Plan{}, nil, err
	}
	p := &preview{Service: s, tx: tx, files: files, caller: caller, workspace: workspace, byKey: map[string]*Item{}, writable: map[string]bool{}}
	for i := range plan.Items {
		p.byKey[plan.Items[i].Key] = &plan.Items[i]
	}
	if closing {
		for i := range plan.Items {
			plan.Items[i].State, plan.Items[i].Reason = StateRefused, ReasonWorkspaceClosing
		}
		plan.Digest = plan.digest()
		return plan, p, nil
	}
	if p.ledger, err = loadLedger(ctx, tx, workspace, pack.ID); err != nil {
		return Plan{}, nil, err
	}
	if p.orphans, err = s.orphans(ctx, tx, workspace); err != nil {
		return Plan{}, nil, err
	}
	p.adopt = adoptable(p.orphans, pack.ID, locale)
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM skills WHERE workspace_id = ? AND scope = 'workspace'`, workspace).Scan(&p.skillsNow); err != nil {
		return Plan{}, nil, err
	}
	chosen := map[string]bool{}
	for _, k := range selected {
		chosen[k] = true
	}
	for i := range plan.Items {
		if err := p.decide(ctx, &plan.Items[i], chosen[plan.Items[i].Key]); err != nil {
			return Plan{}, nil, err
		}
	}
	plan.Digest = plan.digest()
	return plan, p, nil
}

func (p *preview) decide(ctx context.Context, it *Item, chosen bool) error {
	if it.State == StateRefused {
		it.Selected = chosen
		return nil
	}
	if e, ok := p.ledger[it.Key]; ok && e.kind == it.Kind {
		live, err := p.live(ctx, e)
		if err != nil {
			return err
		}
		it.State = StateRemoved
		if live {
			it.State = StateApplied
		}
		return nil
	}
	conflict, err := p.conflict(ctx, it)
	if err != nil {
		return err
	}
	if conflict {
		return nil
	}
	if !chosen {
		it.State = StateNotSelected
		return nil
	}
	it.Selected = true
	return p.admit(ctx, it)
}

func (p *preview) conflict(ctx context.Context, it *Item) (bool, error) {
	taken, state, err := p.taken(ctx, it)
	if err != nil || !taken {
		return false, err
	}
	it.State = state
	return true, nil
}

func (p *preview) taken(ctx context.Context, it *Item) (bool, State, error) {
	switch it.Kind {
	case KindSpace:
		return p.exists(ctx, StateNameInUse, `SELECT EXISTS (SELECT 1 FROM spaces WHERE workspace_id = ? AND kind = 'shared' AND name = ? COLLATE NOCASE)`, p.workspace, it.Name)
	case KindSkill:
		return p.exists(ctx, StateSkippedExists, `SELECT EXISTS (SELECT 1 FROM skills WHERE workspace_id = ? AND scope = 'workspace' AND name = ?)`, p.workspace, it.Name)
	case KindBoard, KindGlossary, KindApp:
		space, live, err := p.parent(ctx, it)
		if err != nil || !live {
			return false, "", err
		}
		if it.Kind == KindApp {
			return p.exists(ctx, StateNameInUse, `SELECT EXISTS (SELECT 1 FROM apps WHERE space_id = ? AND archived_at IS NULL AND name = ? COLLATE NOCASE)`, space.object, it.Name)
		}
		if it.Kind == KindBoard {
			return p.exists(ctx, StateNameInUse, `SELECT EXISTS (SELECT 1 FROM boards WHERE space_id = ? AND kind = 'team' AND name = ? COLLATE NOCASE)`, space.object, it.Name)
		}
		file, err := p.files.of(space, p.adopt)
		own := p.adopt && file.readable && file.text == it.Body
		return file.exists && !own, StateSkippedExists, err
	}
	return false, "", nil
}

func (p *preview) exists(ctx context.Context, state State, query string, args ...any) (bool, State, error) {
	var taken bool
	err := p.tx.QueryRowContext(ctx, query, args...).Scan(&taken)
	return taken, state, err
}

func (p *preview) admit(ctx context.Context, it *Item) error {
	it.State = StateCreate
	if it.Kind == KindSkill {
		if p.skillsNow >= skills.MaxPerOwner {
			it.State, it.Reason = StateRefused, ReasonLimit
			return nil
		}
		p.skillsNow++
		return nil
	}
	if it.Kind == KindSpace {
		return nil
	}
	for _, need := range it.Needs {
		if dep := p.byKey[need]; dep.State != StateApplied && dep.State != StateCreate {
			it.Missing = append(it.Missing, need)
		}
	}
	if len(it.Missing) > 0 {
		it.State, it.Reason = StateRefused, ReasonNeedsItem
		return nil
	}
	space := p.byKey[it.Parent]
	sp := access.Space{WorkspaceID: p.workspace, Kind: access.Shared}
	if space.State == StateApplied {
		entry := p.ledger[space.Key]
		ok, err := p.mayWrite(ctx, entry.object)
		if err != nil {
			return err
		}
		if !ok {
			it.State, it.Reason = StateRefused, ReasonNotWritable
			return nil
		}
		sp.ID = entry.object
	}
	if it.Kind == KindGlossary && p.quota != nil {
		err := p.quota.Check(ctx, p.tx, sp, int64(len(it.Body)))
		if errors.Is(err, quota.ErrExceeded) {
			it.State, it.Reason = StateRefused, ReasonQuota
			return nil
		}
		return err
	}
	return nil
}

func (p *preview) parent(ctx context.Context, it *Item) (ledgerEntry, bool, error) {
	e, ok := p.ledger[it.Parent]
	if !ok || e.kind != KindSpace {
		return ledgerEntry{}, false, nil
	}
	live, err := p.live(ctx, e)
	return e, live, err
}

func (p *preview) mayWrite(ctx context.Context, space int64) (bool, error) {
	sp, err := p.access.CheckTx(ctx, p.tx, p.caller, space)
	if errors.Is(err, access.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return sp.Access.Allows(access.Write), nil
}

func (p *preview) live(ctx context.Context, e ledgerEntry) (bool, error) {
	var live bool
	var err error
	switch e.kind {
	case KindSpace:
		err = p.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND generation = ? AND kind = 'shared' AND archived_at IS NULL)`,
			e.object, p.workspace, e.generation.Int64).Scan(&live)
	case KindBoard:
		err = p.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM boards b JOIN spaces s ON s.id = b.space_id
			WHERE b.id = ? AND b.kind = 'team' AND b.archived_at IS NULL AND s.workspace_id = ? AND s.generation = ? AND s.archived_at IS NULL)`,
			e.object, p.workspace, e.generation.Int64).Scan(&live)
	case KindApp:
		err = p.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM apps a JOIN spaces s ON s.id = a.space_id
			WHERE a.id = ? AND a.archived_at IS NULL AND s.workspace_id = ? AND s.generation = ? AND s.archived_at IS NULL)`,
			e.object, p.workspace, e.generation.Int64).Scan(&live)
	case KindSkill:
		err = p.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM skills WHERE id = ? AND workspace_id = ? AND scope = 'workspace')`,
			e.object, p.workspace).Scan(&live)
	case KindGlossary:
		space := ledgerEntry{kind: KindSpace, object: e.object, generation: e.generation}
		if live, err = p.live(ctx, space); err != nil || !live {
			return false, err
		}
		file, err := p.files.of(space, false)
		return file.exists, err
	}
	return live, err
}

func loadLedger(ctx context.Context, tx *sql.Tx, workspace int64, pack string) (map[string]ledgerEntry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT item_key, kind, object_id, object_generation FROM starter_pack_items WHERE workspace_id = ? AND pack_id = ?`, workspace, pack)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]ledgerEntry{}
	for rows.Next() {
		var key string
		var e ledgerEntry
		if err := rows.Scan(&key, &e.kind, &e.object, &e.generation); err != nil {
			return nil, err
		}
		out[key] = e
	}
	return out, rows.Err()
}
