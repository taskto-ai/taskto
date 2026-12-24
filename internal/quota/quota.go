package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

type Limits struct {
	Workspace int64 `json:"workspace"`
	User      int64 `json:"user"`
}

type Files interface {
	Usage(sp access.Space) (versioned, unversioned int64, err error)
}

type Scope string

const (
	ScopeWorkspace Scope = "workspace"
	ScopeUser      Scope = "user"
)

var ErrExceeded = errors.New("storage quota exceeded")

type Error struct {
	Scope       Scope
	Limit, Used int64
}

func (e *Error) Error() string {
	what := "the workspace's"
	if e.Scope == ScopeUser {
		what = "this private space's"
	}
	return fmt.Sprintf("%s: %s quota is %d bytes", ErrExceeded, what, e.Limit)
}

func (e *Error) Is(target error) bool { return target == ErrExceeded }

func (e *Error) API() *apierr.Error {
	code := apierr.CodeQuotaWorkspace
	if e.Scope == ScopeUser {
		code = apierr.CodeQuotaUser
	}
	return apierr.New(http.StatusInsufficientStorage, code, e.Error(), apierr.Params{"max_mib": (e.Limit + 1<<20 - 1) >> 20})
}

var ErrUnavailable = errors.New("storage usage can't be measured right now")

type UnavailableError struct{ Err error }

func (e *UnavailableError) Error() string { return fmt.Sprintf("%s: %v", ErrUnavailable, e.Err) }

func (e *UnavailableError) Is(target error) bool { return target == ErrUnavailable }

func (e *UnavailableError) Unwrap() error { return e.Err }

func (e *UnavailableError) API() *apierr.Error {
	return apierr.New(http.StatusServiceUnavailable, apierr.CodeQuotaUnavailable, ErrUnavailable.Error())
}

func AsAPI(err error) (*apierr.Error, bool) {
	var over *Error
	if errors.As(err, &over) {
		return over.API(), true
	}
	var un *UnavailableError
	if errors.As(err, &un) {
		return un.API(), true
	}
	return nil, false
}

type Queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type Service struct {
	db     *sql.DB
	limits Limits
	files  Files

	mu   sync.Mutex
	held map[int64]*held
}

func New(db *sql.DB, limits Limits, files Files) *Service {
	return &Service{db: db, limits: limits, files: files, held: map[int64]*held{}}
}

func (s *Service) Limits() Limits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits
}

func (s *Service) SetLimits(l Limits) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = l
}

type Source string

const (
	SourceServer       Source = "server"
	SourceOrganization Source = "organization"
)

type Sources struct {
	Workspace Source `json:"workspace"`
	User      Source `json:"user"`
}

type Effective struct {
	Limits  Limits
	Sources Sources
}

func stricter(server, organization int64) (int64, Source) {
	if organization > 0 && (server == 0 || organization < server) {
		return organization, SourceOrganization
	}
	return server, SourceServer
}

func (s *Service) Effective(ctx context.Context, q Queryer, workspaceID int64) (Effective, error) {
	server := s.Limits()
	rows, err := q.QueryContext(ctx, `
		SELECT d.storage_quota_workspace, d.storage_quota_user
		FROM organization_workspaces ow
		JOIN organization_defaults d ON d.organization_id = ow.organization_id
		WHERE ow.workspace_id = ?`, workspaceID)
	if err != nil {
		return Effective{}, err
	}
	defer rows.Close()
	var orgWorkspace, orgUser int64
	if rows.Next() {
		if err := rows.Scan(&orgWorkspace, &orgUser); err != nil {
			return Effective{}, err
		}
	}
	if err := rows.Err(); err != nil {
		return Effective{}, err
	}
	var out Effective
	out.Limits.Workspace, out.Sources.Workspace = stricter(server.Workspace, orgWorkspace)
	out.Limits.User, out.Sources.User = stricter(server.User, orgUser)
	return out, nil
}

func over(limit, used, adding int64) bool { return limit > 0 && (used > limit || adding > limit-used) }

type spaceRow struct {
	id         int64
	generation int64
	kind       access.Kind
	name       string
	owner      *Owner
}

func (s *Service) spaces(ctx context.Context, q Queryer, workspaceID int64) ([]spaceRow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT s.id, s.generation, s.kind, s.name, u.id, u.name, u.email
		FROM spaces s LEFT JOIN users u ON u.id = s.owner_id
		WHERE s.workspace_id = ?
		ORDER BY s.kind DESC, s.name COLLATE NOCASE, s.id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []spaceRow
	for rows.Next() {
		var r spaceRow
		var uid sql.NullInt64
		var uname, uemail sql.NullString
		if err := rows.Scan(&r.id, &r.generation, &r.kind, &r.name, &uid, &uname, &uemail); err != nil {
			return nil, err
		}
		if uid.Valid {
			r.owner = &Owner{ID: uid.Int64, Name: uname.String, Email: uemail.String}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func attachments(ctx context.Context, q Queryer, workspaceID int64) (map[int64]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT space_id, sum(size) FROM (
			SELECT a.space_id AS space_id, a.size + coalesce(a.thumb_size, 0) AS size
			FROM app_attachments a JOIN spaces s ON s.id = a.space_id WHERE s.workspace_id = ?
			UNION ALL
			SELECT i.space_id, i.size FROM whiteboard_images i JOIN spaces s ON s.id = i.space_id WHERE s.workspace_id = ?
		) GROUP BY space_id`, workspaceID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func recordBytes(ctx context.Context, q Queryer, workspaceID int64) (map[int64]int64, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT c.space_id, sum(c.stored_bytes)
		FROM record_collections c JOIN spaces s ON s.id = c.space_id
		WHERE s.workspace_id = ?
		GROUP BY c.space_id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

func (s *Service) knowledge(workspaceID, id int64) (versioned, unversioned int64, err error) {
	if s.files == nil {
		return 0, 0, nil
	}
	return s.files.Usage(access.Space{ID: id, WorkspaceID: workspaceID})
}

const maxAttempts = 16

type Reservation struct {
	s     *Service
	ws    int64
	space int64
	n     int64
	once  sync.Once
}

func (r *Reservation) Release() {
	if r == nil {
		return
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.retire()
}

func (s *Service) Commit(tx interface{ Commit() error }, held []*Reservation) error {
	if s == nil {
		return tx.Commit()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, r := range held {
		if r != nil {
			r.retire()
		}
	}
	return nil
}

func (r *Reservation) retire() {
	r.once.Do(func() {
		st := r.s.held[r.ws]
		st.total -= r.n
		st.spaces[r.space] -= r.n
		if st.spaces[r.space] <= 0 {
			delete(st.spaces, r.space)
		}
		st.epoch++
	})
}

type held struct {
	total  int64
	spaces map[int64]int64
	epoch  uint64
}

func (s *Service) Reserve(ctx context.Context, q Queryer, sp access.Space, adding int64) (*Reservation, error) {
	if adding <= 0 {
		return nil, nil
	}
	first, err := s.Effective(ctx, q, sp.WorkspaceID)
	if err != nil {
		return nil, unmeasured(ctx, err)
	}
	if r := s.holdWhileUnlimited(sp, adding, first.Limits); r != nil {
		return r, nil
	}
	for range maxAttempts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		epoch := s.state(sp.WorkspaceID).epoch
		s.mu.Unlock()
		total, own, private, err := s.measureWorkspace(ctx, q, sp)
		if err != nil {
			return nil, err
		}
		eff, err := s.Effective(ctx, q, sp.WorkspaceID)
		if err != nil {
			return nil, unmeasured(ctx, err)
		}
		limits := eff.Limits
		s.mu.Lock()
		st := s.state(sp.WorkspaceID)
		if st.epoch != epoch {
			s.mu.Unlock()
			continue
		}
		ownHeld := st.spaces[sp.ID]
		var refused error
		switch {
		case private && over(limits.User, own+ownHeld, adding):
			refused = &Error{Scope: ScopeUser, Limit: limits.User, Used: own + ownHeld}
		case over(limits.Workspace, total+st.total, adding):
			refused = &Error{Scope: ScopeWorkspace, Limit: limits.Workspace, Used: total + st.total}
		}
		if refused == nil {
			st.total += adding
			st.spaces[sp.ID] += adding
		}
		s.mu.Unlock()
		if refused != nil {
			return nil, refused
		}
		return &Reservation{s: s, ws: sp.WorkspaceID, space: sp.ID, n: adding}, nil
	}
	return nil, &UnavailableError{Err: errors.New("writes kept finishing while the usage was measured")}
}

func (s *Service) holdWhileUnlimited(sp access.Space, adding int64, limits Limits) *Reservation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limits.Workspace > 0 || limits.User > 0 {
		return nil
	}
	st := s.state(sp.WorkspaceID)
	st.total += adding
	st.spaces[sp.ID] += adding
	return &Reservation{s: s, ws: sp.WorkspaceID, space: sp.ID, n: adding}
}

func (s *Service) state(id int64) *held {
	st := s.held[id]
	if st == nil {
		st = &held{spaces: map[int64]int64{}}
		s.held[id] = st
	}
	return st
}

func (s *Service) measureWorkspace(ctx context.Context, q Queryer, sp access.Space) (total, own int64, private bool, err error) {
	spaces, err := s.spaces(ctx, q, sp.WorkspaceID)
	if err != nil {
		return 0, 0, false, unmeasured(ctx, err)
	}
	photos, err := attachments(ctx, q, sp.WorkspaceID)
	if err != nil {
		return 0, 0, false, unmeasured(ctx, err)
	}
	records, err := recordBytes(ctx, q, sp.WorkspaceID)
	if err != nil {
		return 0, 0, false, unmeasured(ctx, err)
	}
	for _, r := range spaces {
		v, u, err := s.knowledge(sp.WorkspaceID, r.id)
		if err != nil {
			slog.Warn("quota: measuring a space", "space", r.id, "err", err)
			return 0, 0, false, &UnavailableError{Err: err}
		}
		n := v + u + photos[r.id] + records[r.id]
		total += n
		if r.id == sp.ID {
			own, private = n, r.kind == access.Private
		}
	}
	return total, own, private, nil
}

func unmeasured(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return &UnavailableError{Err: err}
}

func (s *Service) Check(ctx context.Context, q Queryer, sp access.Space, adding int64) error {
	r, err := s.Reserve(ctx, q, sp, adding)
	r.Release()
	return err
}

func (s *Service) CheckDB(ctx context.Context, sp access.Space, adding int64) error {
	return s.Check(ctx, s.db, sp, adding)
}

func (s *Service) ReserveDB(ctx context.Context, sp access.Space, adding int64) (*Reservation, error) {
	return s.Reserve(ctx, s.db, sp, adding)
}

func (s *Service) KnowledgeCheck() func(sp access.Space, adding int64) (release func(), err error) {
	return func(sp access.Space, adding int64) (func(), error) {
		r, err := s.ReserveDB(context.Background(), sp, adding)
		if err != nil {
			return nil, err
		}
		return r.Release, nil
	}
}

type Owner struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type SpaceUsage struct {
	ID                   int64       `json:"id"`
	Kind                 access.Kind `json:"kind"`
	Name                 string      `json:"name"`
	Owner                *Owner      `json:"owner,omitempty"`
	KnowledgeVersioned   int64       `json:"knowledge_versioned"`
	KnowledgeUnversioned int64       `json:"knowledge_unversioned"`
	Attachments          int64       `json:"attachments"`
	Records              int64       `json:"records"`
	Total                int64       `json:"total"`
	Limit                int64       `json:"limit"`
}

type Report struct {
	Quota   Limits       `json:"quota"`
	Sources Sources      `json:"quota_sources"`
	Total   int64        `json:"total"`
	Spaces  []SpaceUsage `json:"spaces"`
}

func (s *Service) Usage(ctx context.Context, workspaceID int64) (Report, error) {
	eff, err := s.Effective(ctx, s.db, workspaceID)
	if err != nil {
		return Report{}, err
	}
	lim := eff.Limits
	spaces, err := s.spaces(ctx, s.db, workspaceID)
	if err != nil {
		return Report{}, err
	}
	photos, err := attachments(ctx, s.db, workspaceID)
	if err != nil {
		return Report{}, err
	}
	records, err := recordBytes(ctx, s.db, workspaceID)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Quota: lim, Sources: eff.Sources, Spaces: []SpaceUsage{}}
	for _, r := range spaces {
		u, err := s.spaceUsage(lim, workspaceID, r, photos[r.id], records[r.id])
		if err != nil {
			return Report{}, err
		}
		rep.Total += u.Total
		rep.Spaces = append(rep.Spaces, u)
	}
	return rep, nil
}

func (s *Service) spaceUsage(lim Limits, workspaceID int64, r spaceRow, photos, records int64) (SpaceUsage, error) {
	v, un, err := s.knowledge(workspaceID, r.id)
	if err != nil {
		return SpaceUsage{}, err
	}
	u := SpaceUsage{ID: r.id, Kind: r.kind, Name: r.name, KnowledgeVersioned: v, KnowledgeUnversioned: un,
		Attachments: photos, Records: records, Total: v + un + photos + records}
	if r.owner != nil {
		o := *r.owner
		u.Owner = &o
		u.Limit = lim.User
	}
	return u, nil
}

func (s *Service) Mine(ctx context.Context, workspaceID, userID int64) (SpaceUsage, bool, error) {
	eff, err := s.Effective(ctx, s.db, workspaceID)
	if err != nil {
		return SpaceUsage{}, false, err
	}
	return s.mine(ctx, workspaceID, userID, eff.Limits)
}

func (s *Service) mine(ctx context.Context, workspaceID, userID int64, lim Limits) (SpaceUsage, bool, error) {
	spaces, err := s.spaces(ctx, s.db, workspaceID)
	if err != nil {
		return SpaceUsage{}, false, err
	}
	photos, err := attachments(ctx, s.db, workspaceID)
	if err != nil {
		return SpaceUsage{}, false, err
	}
	records, err := recordBytes(ctx, s.db, workspaceID)
	if err != nil {
		return SpaceUsage{}, false, err
	}
	for _, r := range spaces {
		if r.owner != nil && r.owner.ID == userID {
			u, err := s.spaceUsage(lim, workspaceID, r, photos[r.id], records[r.id])
			if err != nil {
				return SpaceUsage{}, false, err
			}
			return u, true, nil
		}
	}
	return SpaceUsage{}, false, nil
}

type Thresholds struct {
	Workspace, User, Repo, Unversioned int64
}

type Overage struct {
	Workspaces, WorkspacesOf              int
	PrivateSpaces, PrivateSpacesOf        int
	RepoSpaces, UnversionedSpaces, Spaces int
}

func (s *Service) Over(ctx context.Context, t Thresholds) (Overage, error) {
	var out Overage
	ids, err := s.workspaceIDs(ctx)
	if err != nil {
		return Overage{}, &UnavailableError{Err: err}
	}
	for _, id := range ids {
		spaces, err := s.spaces(ctx, s.db, id)
		if err != nil {
			return Overage{}, &UnavailableError{Err: err}
		}
		photos, err := attachments(ctx, s.db, id)
		if err != nil {
			return Overage{}, &UnavailableError{Err: err}
		}
		records, err := recordBytes(ctx, s.db, id)
		if err != nil {
			return Overage{}, &UnavailableError{Err: err}
		}
		var total int64
		for _, r := range spaces {
			if err := ctx.Err(); err != nil {
				return Overage{}, err
			}
			v, u, err := s.knowledge(id, r.id)
			if err != nil {
				return Overage{}, &UnavailableError{Err: err}
			}
			current, err := s.stillTheSpace(ctx, id, r)
			if err != nil {
				return Overage{}, &UnavailableError{Err: err}
			}
			if !current {
				continue
			}
			n := v + u + photos[r.id] + records[r.id]
			total += n
			out.Spaces++
			if over(t.Repo, v, 0) {
				out.RepoSpaces++
			}
			if over(t.Unversioned, u, 0) {
				out.UnversionedSpaces++
			}
			if r.kind == access.Private {
				out.PrivateSpacesOf++
				if over(t.User, n, 0) {
					out.PrivateSpaces++
				}
			}
		}
		out.WorkspacesOf++
		if over(t.Workspace, total, 0) {
			out.Workspaces++
		}
	}
	return out, nil
}

func (s *Service) stillTheSpace(ctx context.Context, workspaceID int64, r spaceRow) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND generation = ?`,
		r.id, workspaceID, r.generation).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) workspaceIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM workspaces ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
