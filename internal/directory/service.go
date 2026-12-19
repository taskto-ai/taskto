package directory

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/serverkey"
)

var (
	ErrNotAdmin     = errors.New("only a workspace admin may change the directory connection")
	ErrInvalid      = errors.New("the connection's credentials are not valid")
	ErrChanged      = errors.New("the directory connection is not the one the change was made against")
	ErrNotConnected = errors.New("the workspace has no directory connection")
)

const (
	Kind           schedule.Kind = "directory.sync"
	ProviderName                 = "google"
	Interval                     = time.Hour
	ReconcileEvery               = 10 * time.Minute

	StateSet    = "set"
	StateNotSet = "not set"

	outcomeOK     = "ok"
	outcomeFailed = "failed"

	codeConsentRevoked  = "consent_revoked"
	codeRefused         = "directory_refused"
	codeUnreachable     = "unreachable"
	codeEmptyDirectory  = "empty_directory"
	codeRemovalsHeld    = "removals_held"
	codeIncomplete      = "incomplete"
	codeTimedOut        = "timed_out"
	codeUnexpected      = "unexpected"
	connectionIDBytes   = 8
	revokeTimeout       = 10 * time.Second
	connectionDedupeFmt = "google-"
)

type Status struct {
	Connection  string  `json:"connection"`
	ID          string  `json:"id"`
	Provider    string  `json:"provider"`
	ClientID    string  `json:"client_id"`
	RedirectURI string  `json:"redirect_uri"`
	LastRunAt   *string `json:"last_run_at"`
	LastOutcome *string `json:"last_outcome"`
	LastError   *string `json:"last_error"`
	Created     int     `json:"created"`
	Updated     int     `json:"updated"`
	Deactivated int     `json:"deactivated"`
	Removed     int     `json:"removed"`
	Skipped     int     `json:"skipped"`
}

type Service struct {
	db     *sql.DB
	key    *serverkey.Key
	google *Google
	sched  *schedule.Service
	now    func() time.Time

	publicURL string
	consents  pendings
	starts    *ratelimit.Limiter
	limits    limits

	ready sync.Once
	wait  chan struct{}
	prov  Provisioner
}

func New(sqlDB *sql.DB, key *serverkey.Key, google *Google) *Service {
	s := &Service{db: sqlDB, key: key, google: google, now: time.Now, wait: make(chan struct{}), limits: defaultLimits}
	s.starts = ratelimit.New(startsPerUser, startWindow, func() time.Time { return s.now() })
	return s
}

func (s *Service) Attach(sch *schedule.Service) error {
	s.sched = sch
	return sch.RegisterServer(Kind, s.run)
}

func (s *Service) SetProvisioner(p Provisioner) {
	s.ready.Do(func() {
		s.prov = p
		close(s.wait)
	})
}

func dedupeKey(workspace int64) string {
	return connectionDedupeFmt + strconv.FormatInt(workspace, 10)
}

func sealAD(workspace int64, connection, field string) []byte {
	return []byte("taskto directory:" + ProviderName + ":" + strconv.FormatInt(workspace, 10) + ":" + connection + ":" + field)
}

func newConnectionID() (string, error) {
	raw := make([]byte, connectionIDBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func (s *Service) Status(ctx context.Context, workspace int64) (Status, error) {
	redirect, _ := s.redirectURI()
	st := Status{Connection: StateSet, Provider: ProviderName, RedirectURI: redirect}
	err := s.db.QueryRowContext(ctx, `SELECT connection_id, client_id, last_run_at, last_outcome, last_error,
		users_created, users_updated, users_deactivated, users_removed, users_skipped
		FROM directory_connections WHERE workspace_id = ?`, workspace).Scan(&st.ID, &st.ClientID, &st.LastRunAt, &st.LastOutcome, &st.LastError,
		&st.Created, &st.Updated, &st.Deactivated, &st.Removed, &st.Skipped)
	if errors.Is(err, sql.ErrNoRows) {
		return Status{Connection: StateNotSet, Provider: ProviderName, RedirectURI: redirect}, nil
	}
	return st, err
}

func heldID(ctx context.Context, tx *sql.Tx, workspace int64) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT connection_id FROM directory_connections WHERE workspace_id = ?`, workspace).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func (s *Service) change(ctx context.Context, workspace, actor int64, write func(*sql.Tx) (string, audit.Details, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	role, member, err := auth.MemberRole(ctx, tx, workspace, actor)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	action, details, err := write(tx)
	if err != nil {
		return err
	}
	if action != "" {
		event := audit.Event{Workspace: workspace, Actor: actor, Action: action, TargetType: audit.TargetWorkspace, Target: workspace, Details: details}
		if err := audit.Record(ctx, tx, event); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if action == audit.DirectoryConnected && s.sched != nil {
		s.sched.Wake()
	}
	return nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) storedOf(ctx context.Context, q queryer, workspace int64) (clientID string, refresh Secret) {
	var id string
	var sealed []byte
	if err := q.QueryRowContext(ctx, `SELECT connection_id, client_id, sealed_refresh_token FROM directory_connections WHERE workspace_id = ?`, workspace).Scan(&id, &clientID, &sealed); err != nil {
		return "", ""
	}
	plain, err := s.key.Open(sealed, sealAD(workspace, id, "refresh_token"))
	if err != nil {
		return clientID, ""
	}
	return clientID, Secret(plain)
}

func (s *Service) revoke(ctx context.Context, token, keep Secret) {
	if token == "" || token == keep {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), revokeTimeout)
	defer cancel()
	if err := s.google.Revoke(ctx, token); err != nil {
		slog.Warn("directory: a refresh token was not revoked at the provider", "code", failureCode(err))
	}
}

func (s *Service) Connect(ctx context.Context, workspace, actor int64, c Credentials, current string) (string, error) {
	if !c.valid() {
		return "", ErrInvalid
	}
	id, err := newConnectionID()
	if err != nil {
		return "", err
	}
	secret, err := s.key.Seal([]byte(c.ClientSecret.Reveal()), sealAD(workspace, id, "client_secret"))
	if err != nil {
		return "", err
	}
	refresh, err := s.key.Seal([]byte(c.RefreshToken.Reveal()), sealAD(workspace, id, "refresh_token"))
	if err != nil {
		return "", err
	}
	var replaced Secret
	var replacedClient string
	err = s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, audit.Details, error) {
		held, err := heldID(ctx, tx, workspace)
		if err != nil {
			return "", nil, err
		}
		if held != current {
			return "", nil, ErrChanged
		}
		replacedClient, replaced = s.storedOf(ctx, tx, workspace)
		stamp := s.now().UTC().Format(time.RFC3339Nano)
		if _, err := tx.ExecContext(ctx, `INSERT INTO directory_connections
			(workspace_id, provider, connection_id, client_id, sealed_client_secret, sealed_refresh_token, connected_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (workspace_id) DO UPDATE SET connection_id = excluded.connection_id, client_id = excluded.client_id,
				sealed_client_secret = excluded.sealed_client_secret, sealed_refresh_token = excluded.sealed_refresh_token,
				connected_by = excluded.connected_by, updated_at = excluded.updated_at, last_occurrence = '', last_run_at = NULL,
				last_outcome = NULL, last_error = NULL, users_created = 0, users_updated = 0, users_deactivated = 0,
				users_removed = 0, users_skipped = 0`,
			workspace, ProviderName, id, c.ClientID, secret, refresh, actor, stamp, stamp); err != nil {
			return "", nil, err
		}
		if err := s.arm(ctx, tx, workspace, actor); err != nil {
			return "", nil, err
		}
		return audit.DirectoryConnected, audit.Details{"provider": ProviderName, "replaced": held != ""}, nil
	})
	if err != nil {
		return "", err
	}
	if replacedClient != c.ClientID {
		s.revoke(ctx, replaced, c.RefreshToken)
	}
	return id, nil
}

func (s *Service) Disconnect(ctx context.Context, workspace, actor int64, current string) error {
	var gone Secret
	err := s.change(ctx, workspace, actor, func(tx *sql.Tx) (string, audit.Details, error) {
		held, err := heldID(ctx, tx, workspace)
		if err != nil {
			return "", nil, err
		}
		if held == "" {
			return "", nil, nil
		}
		if held != current {
			return "", nil, ErrChanged
		}
		_, gone = s.storedOf(ctx, tx, workspace)
		if _, err := tx.ExecContext(ctx, `DELETE FROM directory_connections WHERE workspace_id = ? AND connection_id = ?`, workspace, held); err != nil {
			return "", nil, err
		}
		if s.sched != nil {
			if err := s.sched.CancelMatching(ctx, tx, 0, Kind, dedupeKey(workspace)); err != nil {
				return "", nil, err
			}
		}
		return audit.DirectoryDisconnected, audit.Details{"provider": ProviderName}, nil
	})
	if err != nil {
		return err
	}
	s.revoke(ctx, gone, "")
	return nil
}

func (s *Service) arm(ctx context.Context, tx *sql.Tx, workspace, owner int64) error {
	if s.sched == nil {
		return nil
	}
	if err := s.sched.CancelMatching(ctx, tx, 0, Kind, dedupeKey(workspace)); err != nil {
		return err
	}
	_, err := s.sched.Schedule(ctx, tx, schedule.Job{
		Kind: Kind, UserID: owner, WorkspaceID: workspace, DedupeKey: dedupeKey(workspace), RunAt: s.now(), Every: Interval,
	})
	return err
}

func (s *Service) Reconcile(ctx context.Context) error {
	if s.sched == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT c.workspace_id,
			coalesce((SELECT m.user_id FROM memberships m JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL
				WHERE m.workspace_id = c.workspace_id AND m.role = 'admin'
				ORDER BY m.user_id = c.connected_by DESC, m.user_id LIMIT 1), 0)
		FROM directory_connections c
		WHERE coalesce(c.last_error, '') <> ?
			AND NOT EXISTS (SELECT 1 FROM scheduled_jobs j
				WHERE j.kind = ? AND j.dedupe_key = ? || c.workspace_id AND j.state IN ('pending', 'running'))`,
		codeConsentRevoked, string(Kind), connectionDedupeFmt)
	if err != nil {
		return err
	}
	type orphan struct{ workspace, owner int64 }
	var orphans []orphan
	for rows.Next() {
		var o orphan
		if err := rows.Scan(&o.workspace, &o.owner); err != nil {
			_ = rows.Close()
			return err
		}
		orphans = append(orphans, o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, o := range orphans {
		if o.owner == 0 {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := s.arm(ctx, tx, o.workspace, o.owner); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	s.sched.Wake()
	return nil
}

func (s *Service) StartReconciling(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(ReconcileEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("directory: arming the pulls failed", "err", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
