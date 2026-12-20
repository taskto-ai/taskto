package auditretention

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	MinDays = 30
	MaxDays = 36500

	day            = 24 * time.Hour
	receiptPurpose = "taskto audit_retention receipt v1"
	noWindow       = "off"
)

type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Window struct {
	KeepDays          *int64  `json:"keep_days"`
	ServerKeepDays    *int64  `json:"server_keep_days"`
	EffectiveKeepDays *int64  `json:"effective_keep_days"`
	Version           int64   `json:"version"`
	UpdatedAt         *string `json:"updated_at"`
	UpdatedBy         *Person `json:"updated_by"`
}

type Receipt struct {
	Count   int64  `json:"count"`
	Receipt string `json:"receipt"`
}

type Preview struct {
	KeepDays int64   `json:"keep_days"`
	Receipt  Receipt `json:"receipt"`
}

type Change struct {
	KeepDays *int64   `json:"keep_days"`
	Version  int64    `json:"version"`
	Receipt  *Receipt `json:"receipt"`
}

type Service struct {
	db     *sql.DB
	key    *serverkey.Key
	server retention.Policy
	now    func() time.Time
}

func New(db *sql.DB, key *serverkey.Key, server retention.Policy) *Service {
	return &Service{db: db, key: key, server: server, now: time.Now}
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type row struct {
	keepDays    sql.NullInt64
	version     int64
	updatedAt   string
	updatedBy   sql.NullInt64
	updatedName sql.NullString
}

func (s *Service) Get(ctx context.Context, workspace, actor int64) (Window, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Window{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Window{}, err
	}
	return s.window(ctx, tx, workspace)
}

func (s *Service) Preview(ctx context.Context, workspace, actor, keepDays int64) (Preview, error) {
	if err := checkDays(keepDays); err != nil {
		return Preview{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Preview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Preview{}, err
	}
	server, err := s.server(ctx, tx)
	if err != nil {
		return Preview{}, err
	}
	if err := shorterThanServer(server, keepDays); err != nil {
		return Preview{}, err
	}
	current, err := load(ctx, tx, workspace)
	if err != nil {
		return Preview{}, err
	}
	count, err := s.count(ctx, tx, workspace, keepDays, s.now())
	if err != nil {
		return Preview{}, err
	}
	before := effectiveLabel(server, current)
	return Preview{KeepDays: keepDays, Receipt: s.issue(actor, workspace, current.version, before, keepDays, count)}, nil
}

func (s *Service) SetTx(ctx context.Context, tx *sql.Tx, workspace, actor int64, in Change) (Window, error) {
	now := s.now()
	if in.KeepDays != nil {
		if err := checkDays(*in.KeepDays); err != nil {
			return Window{}, err
		}
	}
	if err := mustAdmin(ctx, tx, workspace, actor); err != nil {
		return Window{}, err
	}
	current, err := load(ctx, tx, workspace)
	if err != nil {
		return Window{}, err
	}
	if in.Version != current.version {
		return Window{}, apierr.New(http.StatusConflict, apierr.CodeAuditRetentionChanged, "the audit retention changed since it was read", apierr.Params{"version": current.version})
	}
	if in.KeepDays == nil {
		if !current.keepDays.Valid {
			return s.window(ctx, tx, workspace)
		}
		if err := s.write(ctx, tx, workspace, actor, nil, current.version+1, now); err != nil {
			return Window{}, err
		}
		if err := s.record(ctx, tx, workspace, actor, audit.Details{"cleared": true}); err != nil {
			return Window{}, err
		}
		return s.window(ctx, tx, workspace)
	}
	after := *in.KeepDays
	server, err := s.server(ctx, tx)
	if err != nil {
		return Window{}, err
	}
	if err := shorterThanServer(server, after); err != nil {
		return Window{}, err
	}
	if current.keepDays.Valid && current.keepDays.Int64 == after {
		return s.window(ctx, tx, workspace)
	}
	if shortens(server, current, after) {
		count, err := s.count(ctx, tx, workspace, after, now)
		if err != nil {
			return Window{}, err
		}
		if !s.receiptHolds(actor, workspace, current.version, effectiveLabel(server, current), after, in.Receipt, count) {
			return Window{}, apierr.New(http.StatusConflict, apierr.CodeAuditRetentionConfirmationRequired, "the change needs a preview that was confirmed", apierr.Params{"count": count})
		}
	}
	if err := s.write(ctx, tx, workspace, actor, &after, current.version+1, now); err != nil {
		return Window{}, err
	}
	if err := s.record(ctx, tx, workspace, actor, audit.Details{"keep_days": after}); err != nil {
		return Window{}, err
	}
	return s.window(ctx, tx, workspace)
}

func (s *Service) write(ctx context.Context, tx *sql.Tx, workspace, actor int64, days *int64, version int64, now time.Time) error {
	stamp := retention.Stamp(now)
	if version == 1 {
		_, err := tx.ExecContext(ctx, `INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?)`, workspace, days, version, stamp, actor)
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE workspace_audit_retention SET keep_days = ?, version = ?, updated_at = ?, updated_by = ?
		WHERE workspace_id = ? AND version = ?`, days, version, stamp, actor, workspace, version-1)
	if err != nil {
		return err
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return apierr.New(http.StatusConflict, apierr.CodeAuditRetentionChanged, "the audit retention changed since it was read", apierr.Params{"version": version - 1})
	}
	return nil
}

func (s *Service) record(ctx context.Context, tx *sql.Tx, workspace, actor int64, details audit.Details) error {
	return audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.AuditRetentionChanged, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: details,
	})
}

func (s *Service) count(ctx context.Context, q retention.Counter, workspace, days int64, now time.Time) (int64, error) {
	return audit.CountWorkspaceBefore(ctx, q, workspace, now.Add(-time.Duration(days)*day))
}

func (s *Service) window(ctx context.Context, q querier, workspace int64) (Window, error) {
	server, err := s.server(ctx, q)
	if err != nil {
		return Window{}, err
	}
	current, err := load(ctx, q, workspace)
	if err != nil {
		return Window{}, err
	}
	out := Window{Version: current.version}
	if current.version > 0 {
		out.UpdatedAt = &current.updatedAt
		if current.updatedBy.Valid {
			out.UpdatedBy = &Person{ID: current.updatedBy.Int64, Name: current.updatedName.String}
		}
	}
	if current.keepDays.Valid {
		out.KeepDays = &current.keepDays.Int64
	}
	if !server.Off() {
		days := int64(server.Keep / day)
		out.ServerKeepDays = &days
	}
	if effective, ok := effectiveDays(server, current); ok {
		out.EffectiveKeepDays = &effective
	}
	return out, nil
}

func load(ctx context.Context, q querier, workspace int64) (row, error) {
	var r row
	err := q.QueryRowContext(ctx, `SELECT r.keep_days, r.version, r.updated_at, r.updated_by, u.name
		FROM workspace_audit_retention r LEFT JOIN users u ON u.id = r.updated_by WHERE r.workspace_id = ?`, workspace).
		Scan(&r.keepDays, &r.version, &r.updatedAt, &r.updatedBy, &r.updatedName)
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, nil
	}
	return r, err
}

func effectiveDays(server retention.Decision, current row) (int64, bool) {
	serverDays := int64(server.Keep / day)
	switch {
	case current.keepDays.Valid && (server.Off() || current.keepDays.Int64*int64(day) < int64(server.Keep)):
		return current.keepDays.Int64, true
	case server.Off():
		return 0, false
	}
	return serverDays, true
}

func effectiveLabel(server retention.Decision, current row) string {
	days, ok := effectiveDays(server, current)
	if !ok {
		return noWindow
	}
	return strconv.FormatInt(days, 10)
}

func shortens(server retention.Decision, current row, after int64) bool {
	days, ok := effectiveDays(server, current)
	return !ok || after < days
}

func shorterThanServer(server retention.Decision, days int64) error {
	if server.Off() || time.Duration(days)*day < server.Keep {
		return nil
	}
	return apierr.New(http.StatusBadRequest, apierr.CodeAuditRetentionNotShorter, "a workspace keeps its audit events for less time than the server does, never more")
}

func checkDays(days int64) error {
	if days < 1 || days > MaxDays {
		return apierr.New(http.StatusBadRequest, apierr.CodeAuditRetentionKeep, "the days are a whole number from 30 to 36500")
	}
	if days < MinDays {
		return apierr.New(http.StatusBadRequest, apierr.CodeAuditRetentionFloor, "a workspace keeps its audit events for at least 30 days", apierr.Params{"minimum": MinDays})
	}
	return nil
}

func (s *Service) mac(actor, workspace, version int64, before string, after, count int64) []byte {
	var msg []byte
	for _, field := range []string{
		strconv.FormatInt(actor, 10), strconv.FormatInt(workspace, 10), strconv.FormatInt(version, 10),
		before, strconv.FormatInt(after, 10), strconv.FormatInt(count, 10),
	} {
		msg = binary.AppendUvarint(msg, uint64(len(field)))
		msg = append(msg, field...)
	}
	return s.key.MAC(receiptPurpose, msg)
}

func (s *Service) issue(actor, workspace, version int64, before string, after, count int64) Receipt {
	return Receipt{Count: count, Receipt: hex.EncodeToString(s.mac(actor, workspace, version, before, after, count))}
}

func (s *Service) receiptHolds(actor, workspace, version int64, before string, after int64, r *Receipt, count int64) bool {
	if r == nil || r.Count < count {
		return false
	}
	got, err := hex.DecodeString(r.Receipt)
	if err != nil {
		return false
	}
	return hmac.Equal(got, s.mac(actor, workspace, version, before, after, r.Count))
}

func mustAdmin(ctx context.Context, q querier, workspace, actor int64) error {
	role, member, err := auth.MemberRole(ctx, q, workspace, actor)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	return nil
}

func ClearNotShorter(ctx context.Context, tx *sql.Tx, actor int64, server time.Duration, now time.Time) (int, error) {
	least := int64((server + day - 1) / day)
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id, version FROM workspace_audit_retention
		WHERE keep_days IS NOT NULL AND keep_days >= ? ORDER BY workspace_id`, least)
	if err != nil {
		return 0, err
	}
	type found struct{ workspace, version int64 }
	var list []found
	for rows.Next() {
		var f found
		if err := rows.Scan(&f.workspace, &f.version); err != nil {
			_ = rows.Close()
			return 0, err
		}
		list = append(list, f)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, f := range list {
		if _, err := tx.ExecContext(ctx, `UPDATE workspace_audit_retention SET keep_days = NULL, version = ?, updated_at = ?, updated_by = NULL
			WHERE workspace_id = ? AND version = ?`, f.version+1, retention.Stamp(now), f.workspace, f.version); err != nil {
			return 0, err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Workspace: f.workspace, Actor: actor, Action: audit.AuditRetentionChanged, TargetType: audit.TargetWorkspace, Target: f.workspace,
			Details: audit.Details{"cleared": true, "server_shortened": true},
		}); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}
