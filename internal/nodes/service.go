// Package nodes holds the unwired storage operations for pairing computers.
package nodes

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/ratelimit"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	InstallUser      = "user"
	InstallProtected = "protected"
)

var (
	ErrRefused      = errors.New("nodes: refused")
	ErrPairingLimit = errors.New("nodes: three pairing codes are open")
	ErrInvalidName  = errors.New("nodes: invalid name")

	ErrReauthRequired = errors.New("nodes: adding a workspace asks for the password again")
	ErrNodesOff       = errors.New("nodes: computers are turned off in this workspace")
)

type Service struct {
	db          *sql.DB
	key         *serverkey.Key
	now         func() time.Time
	sched       *schedule.Service
	reg         *Registry
	home        *homeRoute
	poll        time.Duration
	health      time.Duration
	touchGap    time.Duration
	upgradeWait time.Duration
	bodyWait    time.Duration
	upgrades    chan struct{}
	step        func(string)
	choices     choiceEpochs
	tools       atomic.Pointer[ToolsAccess]
	approvals   atomic.Pointer[ApprovalAccess]
	sender      atomic.Pointer[WakeSender]
	toolCalls   map[int64]int
	commits     sync.RWMutex
	version     atomic.Pointer[string]
	desk        *deskTerminals
	signIns     SignIns
	own         browser.Own

	modelsChanged func(context.Context) error
	modelReads    *ratelimit.Limiter

	mu     sync.Mutex
	closed bool
	work   sync.WaitGroup
}

func (s *Service) SetServerVersion(version string) { s.version.Store(&version) }

func (s *Service) SetOwnAddresses(own browser.Own) { s.own = own }

func (s *Service) serverVersion() string {
	if v := s.version.Load(); v != nil {
		return *v
	}
	return ""
}

func New(db *sql.DB, key *serverkey.Key) *Service {
	return &Service{db: db, key: key, now: time.Now, reg: NewRegistry(), home: newHomeRoute(), poll: tunnelPoll, health: tunnelHealthWait, touchGap: tunnelTouchEvery, upgradeWait: tunnelUpgradeWait, bodyWait: connectBodyWait, upgrades: make(chan struct{}, maxUpgrades), modelReads: ratelimit.New(modelRefreshes, modelRefreshEvery, time.Now)}
}

func (s *Service) UsesDB(d *sql.DB) bool { return s.db == d }

type Pending struct {
	ID                 int64
	User               int64
	Credential, Phrase string
	Identity           string
}
type Metadata struct{ Name, OS, Version, Address, Install string }

func random(n int) ([]byte, error) { b := make([]byte, n); _, err := rand.Read(b); return b, err }
func (s *Service) write(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = f(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func active(ctx context.Context, tx *sql.Tx, user int64) (string, error) {
	var identity string
	err := tx.QueryRowContext(ctx, `SELECT cli_identity FROM users WHERE id=? AND disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions WHERE user_id=users.id)`, user).Scan(&identity)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrRefused
	}
	return identity, err
}
func (s *Service) createIn(ctx context.Context, tx *sql.Tx, user int64) (NodePairing, error) {
	b, err := random(20)
	if err != nil {
		return NodePairing{}, err
	}
	raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	groups := make([]string, 0, 8)
	for i := 0; i < len(raw); i += 4 {
		groups = append(groups, raw[i:i+4])
	}
	code := strings.Join(groups, "-")
	now := s.now().UTC()
	expiry := now.Add(10 * time.Minute)
	identity, err := active(ctx, tx, user)
	if err != nil {
		return NodePairing{}, err
	}
	var count int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM node_pairings WHERE user_id=? AND used_at IS NULL AND expires_at>?`, user, now.UnixMilli()).Scan(&count); err != nil {
		return NodePairing{}, err
	}
	if count >= 3 {
		return NodePairing{}, ErrPairingLimit
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO node_pairings(code_hash,user_id,identity,expires_at) VALUES(?,?,?,?)`, s.key.MAC("node pairing code v1", []byte(code)), user, identity, expiry.UnixMilli()); err != nil {
		return NodePairing{}, err
	}
	if err = audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodePairingCreated, TargetType: audit.TargetUser, Target: user}); err != nil {
		return NodePairing{}, err
	}
	if err = s.arm(ctx, tx, user, 0); err != nil {
		return NodePairing{}, err
	}
	return NodePairing{Code: code, ExpiresAt: expiry}, nil
}

var codeShape = regexp.MustCompile(`[A-Z2-7]{4}(?:-[A-Z2-7]{4}){7}`)

var words = []string{"amber", "apple", "birch", "blue", "brisk", "cedar", "cloud", "coral", "dawn", "dune", "fern", "field", "flint", "forest", "frost", "gold", "green", "harbor", "hazel", "hill", "lake", "leaf", "maple", "moon", "north", "ocean", "pine", "river", "stone", "sun", "valley", "wind"}

func (s *Service) Redeem(ctx context.Context, code string, m Metadata) (Pending, error) {
	name, named := validName(m.Name)
	if len(code) != 39 || !named || len(m.OS) > 100 || len(m.Version) > 100 || len(m.Address) > 255 {
		return Pending{}, ErrRefused
	}
	m.Name = name
	switch m.Install {
	case "":
		m.Install = InstallProtected
	case InstallUser, InstallProtected:
	default:
		return Pending{}, ErrRefused
	}
	for _, field := range []string{m.Name, m.OS, m.Version} {
		if codeShape.MatchString(strings.ToUpper(field)) {
			return Pending{}, ErrRefused
		}
	}
	b, err := random(32)
	if err != nil {
		return Pending{}, err
	}
	credential := base64.RawURLEncoding.EncodeToString(b)
	p, err := random(3)
	if err != nil {
		return Pending{}, err
	}
	phrase := fmt.Sprintf("%s %s %s", words[int(p[0])%len(words)], words[int(p[1])%len(words)], words[int(p[2])%len(words)])
	var id, user int64
	var identity string
	err = s.write(ctx, func(tx *sql.Tx) error {
		now := s.now().UnixMilli()
		err := tx.QueryRowContext(ctx, `UPDATE node_pairings SET used_at=? WHERE code_hash=? AND used_at IS NULL AND expires_at>? AND EXISTS (SELECT 1 FROM users u WHERE u.id=node_pairings.user_id AND u.cli_identity=node_pairings.identity AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)) RETURNING user_id,identity`, now, s.key.MAC("node pairing code v1", []byte(code)), now).Scan(&user, &identity)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRefused
		}
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,install,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, user, identity, s.key.MAC("node credential v1", []byte(credential)), m.Name, m.OS, m.Version, m.Address, phrase, m.Install, now+int64((10*time.Minute)/time.Millisecond))
		if err != nil {
			return err
		}
		if id, err = result.LastInsertId(); err != nil {
			return err
		}
		return s.arm(ctx, tx, user, 0)
	})
	if err != nil {
		return Pending{}, err
	}
	return Pending{ID: id, User: user, Credential: credential, Phrase: phrase, Identity: identity}, nil
}

func (s *Service) confirmIn(ctx context.Context, tx *sql.Tx, user, id int64, workspaces []int64) error {
	identity, err := active(ctx, tx, user)
	if err != nil {
		return err
	}
	now := s.now().UnixMilli()
	if err = exactlyOne(tx.ExecContext(ctx, `UPDATE nodes SET confirmed_at=? WHERE id=? AND user_id=? AND identity=? AND confirmed_at IS NULL AND removed_at IS NULL AND expires_at>?`, now, id, user, identity, now)); err != nil {
		return err
	}
	if duplicated(workspaces) {
		return ErrRefused
	}
	for _, ws := range workspaces {
		if err = grant(ctx, tx, id, ws, user); err != nil {
			return err
		}
		if err = audit.Record(ctx, tx, audit.Event{Workspace: ws, Actor: user, Action: audit.NodeWorkspacesChanged, TargetType: audit.TargetNode, Target: id, Details: audit.Details{"allowed": true}}); err != nil {
			return err
		}
	}
	var install string
	if err = tx.QueryRowContext(ctx, `SELECT install FROM nodes WHERE id=? AND user_id=?`, id, user).Scan(&install); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodePaired, TargetType: audit.TargetNode, Target: id, Details: audit.Details{"install": install}})
}
func grant(ctx context.Context, tx *sql.Tx, node, workspace, user int64) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) SELECT ?,m.workspace_id,m.user_id FROM memberships m JOIN workspaces w ON w.id=m.workspace_id WHERE m.workspace_id=? AND m.user_id=? AND w.nodes='allowed'`, node, workspace, user)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 1 {
		return nil
	}
	return refusedGrant(ctx, tx, workspace, user)
}

type grantState int

const (
	grantAllowed grantState = iota
	grantNotMember
	grantOff
)

func (g grantState) refusal() error {
	if g == grantOff {
		return ErrNodesOff
	}
	return ErrRefused
}

func workspaceGrantState(ctx context.Context, tx *sql.Tx, workspace, user int64) (grantState, error) {
	var off bool
	err := tx.QueryRowContext(ctx, `SELECT w.nodes='off' FROM memberships m JOIN workspaces w ON w.id=m.workspace_id WHERE m.workspace_id=? AND m.user_id=?`, workspace, user).Scan(&off)
	if errors.Is(err, sql.ErrNoRows) {
		return grantNotMember, nil
	}
	if err != nil {
		return grantAllowed, err
	}
	if off {
		return grantOff, nil
	}
	return grantAllowed, nil
}

func refusedGrant(ctx context.Context, tx *sql.Tx, workspace, user int64) error {
	state, err := workspaceGrantState(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if state == grantOff {
		return ErrNodesOff
	}
	return ErrRefused
}

func validName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	bad := name == "" || len(name) > 200 || strings.ContainsRune(name, utf8.RuneError) || strings.IndexFunc(name, unicode.IsControl) >= 0
	return name, !bad && !codeShape.MatchString(strings.ToUpper(name))
}

func (s *Service) Rename(ctx context.Context, user, id int64, name string) error {
	name, ok := validName(name)
	if !ok {
		return ErrInvalidName
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		identity, err := active(ctx, tx, user)
		if err != nil {
			return err
		}
		return exactlyOne(tx.ExecContext(ctx, `UPDATE nodes SET name=? WHERE id=? AND user_id=? AND identity=? AND removed_at IS NULL AND (confirmed_at IS NOT NULL OR expires_at>?)`, name, id, user, identity, s.now().UnixMilli()))
	})
}

func exactlyOne(result sql.Result, err error) error {
	if err == nil {
		var n int64
		if n, err = result.RowsAffected(); err == nil && n != 1 {
			err = ErrRefused
		}
	}
	return err
}
func duplicated(workspaces []int64) bool {
	seen := make(map[int64]bool, len(workspaces))
	for _, ws := range workspaces {
		if seen[ws] {
			return true
		}
		seen[ws] = true
	}
	return false
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *Service) grantedTo(ctx context.Context, user, id int64) ([]int64, error) {
	return grantedIn(ctx, s.db, user, id)
}

func (s *Service) addsIn(ctx context.Context, tx *sql.Tx, user, id int64, workspaces []int64) (bool, error) {
	granted, err := grantedIn(ctx, tx, user, id)
	return adds(granted, workspaces), err
}

func grantedIn(ctx context.Context, q querier, user, id int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT nw.workspace_id FROM nodes n JOIN users u ON u.id=n.user_id LEFT JOIN node_workspaces nw ON nw.node_id=n.id AND nw.user_id=n.user_id WHERE n.id=? AND n.user_id=? AND n.identity=u.cli_identity AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL ORDER BY nw.workspace_id`, id, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := false
	var granted []int64
	for rows.Next() {
		found = true
		var ws sql.NullInt64
		if err = rows.Scan(&ws); err != nil {
			return nil, err
		}
		if ws.Valid {
			granted = append(granted, ws.Int64)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if !found {
		return nil, sql.ErrNoRows
	}
	return granted, nil
}

func adds(granted, workspaces []int64) bool {
	for _, ws := range workspaces {
		if !slices.Contains(granted, ws) {
			return true
		}
	}
	return false
}

func (s *Service) setWorkspacesIn(ctx context.Context, tx *sql.Tx, user, id int64, workspaces []int64, mayAdd bool) (lost bool, err error) {
	if duplicated(workspaces) {
		return false, ErrRefused
	}
	want := make(map[int64]bool, len(workspaces))
	for _, ws := range workspaces {
		want[ws] = true
	}
	identity, err := active(ctx, tx, user)
	if err != nil {
		return false, err
	}
	var owned int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM nodes WHERE id=? AND user_id=? AND identity=? AND confirmed_at IS NOT NULL AND removed_at IS NULL`, id, user, identity).Scan(&owned); err != nil {
		return false, err
	}
	if owned != 1 {
		return false, ErrRefused
	}
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id FROM node_workspaces WHERE node_id=? ORDER BY workspace_id`, id)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	have := map[int64]bool{}
	for rows.Next() {
		var ws int64
		if err = rows.Scan(&ws); err != nil {
			return false, err
		}
		have[ws] = true
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	if err = rows.Close(); err != nil {
		return false, err
	}
	if !mayAdd {
		asksForPassword := false
		for _, ws := range slices.Sorted(maps.Keys(want)) {
			if have[ws] {
				continue
			}
			state, err := workspaceGrantState(ctx, tx, ws, user)
			if err != nil {
				return false, err
			}
			if state == grantAllowed {
				asksForPassword = true
				continue
			}
			return false, state.refusal()
		}
		if asksForPassword {
			return false, ErrReauthRequired
		}
	}
	for _, change := range []struct {
		allowed bool
		ids     map[int64]bool
		other   map[int64]bool
	}{{true, want, have}, {false, have, want}} {
		ids := make([]int64, 0, len(change.ids))
		for ws := range change.ids {
			if !change.other[ws] {
				ids = append(ids, ws)
			}
		}
		slices.Sort(ids)
		for _, ws := range ids {
			if change.allowed {
				if err = grant(ctx, tx, id, ws, user); err != nil {
					return false, err
				}
			} else if err = exactlyOne(tx.ExecContext(ctx, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=?`, id, ws)); err != nil {
				return false, err
			}
			if err = audit.Record(ctx, tx, audit.Event{Workspace: ws, Actor: user, Action: audit.NodeWorkspacesChanged, TargetType: audit.TargetNode, Target: id, Details: audit.Details{"allowed": change.allowed}}); err != nil {
				return false, err
			}
		}
	}
	if len(have) > 0 && len(want) == 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, id); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (s *Service) Revoke(ctx context.Context, user, id int64) error {
	if err := s.revokeRow(ctx, user, id); err != nil {
		return err
	}
	lost := s.reg.loseWhere(func(e *Reservation) bool { return e.node == id })
	s.revokeHomeNode(user, id)
	var err error
	for _, e := range lost {
		err = errors.Join(err, e.Close())
	}
	return err
}

func (s *Service) revokeRow(ctx context.Context, user, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := active(ctx, tx, user); err != nil {
			return err
		}
		var confirmed sql.NullInt64
		err := tx.QueryRowContext(ctx, `UPDATE nodes SET removed_at=?, loss_epoch=loss_epoch+1 WHERE id=? AND user_id=? AND removed_at IS NULL RETURNING confirmed_at`, s.now().UnixMilli(), id, user).Scan(&confirmed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRefused
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cli_accounts WHERE node_id=?`, id); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `DELETE FROM node_workspaces WHERE node_id=? RETURNING workspace_id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		var workspaces []int64
		for rows.Next() {
			var workspace int64
			if err := rows.Scan(&workspace); err != nil {
				return err
			}
			workspaces = append(workspaces, workspace)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, workspace := range workspaces {
			if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.NodeWorkspacesChanged, TargetType: audit.TargetNode, Target: id, Details: audit.Details{"allowed": false}}); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.NodeRemoved, TargetType: audit.TargetNode, Target: id, Details: audit.Details{"confirmed": confirmed.Valid}})
	})
}

// Authenticate only identifies confirmed, active nodes; callers must separately enforce workspace policy.
func (s *Service) Authenticate(ctx context.Context, credential string) (int64, int64, error) {
	var id, user int64
	err := s.db.QueryRowContext(ctx, `SELECT n.id,n.user_id FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.credential_hash=? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL AND n.identity=u.cli_identity AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id)`, s.key.MAC("node credential v1", []byte(credential))).Scan(&id, &user)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, ErrRefused
	}
	return id, user, err
}

// Prune removes expired codes and unconfirmed nodes. A future scheduler may call it;
// expiry is enforced independently even when no sweep has run.
func (s *Service) Prune(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		now := s.now().UnixMilli()
		if _, err := tx.ExecContext(ctx, `DELETE FROM node_pairings WHERE expires_at<=?`, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE confirmed_at IS NULL AND expires_at<=?`, now)
		return err
	})
}
