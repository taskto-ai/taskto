package budgets

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

const (
	ReservedInputTokens  = 200_000
	ReservedOutputTokens = 32_000
	ReservationTTL       = 2 * time.Hour
	MaxUnknownOutcomes   = 3
	UnknownGrace         = 10 * time.Minute

	timeFormat = "2006-01-02T15:04:05.000Z"
	dayFormat  = "2006-01-02"
)

type Turn struct {
	Workspace int64
	User      int64
	Engine    string
	Model     string
	Funding   usage.Funding
	ID        string

	Continuation bool
	AlreadyRuns  bool
}

type Gate interface {
	Reserve(ctx context.Context, t Turn) (*Reservation, error)
}

type Service struct {
	db     *sql.DB
	prices *usageprices.Service
	now    func() time.Time
}

func New(db *sql.DB, prices *usageprices.Service) *Service {
	return &Service{db: db, prices: prices, now: time.Now}
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type Reservation struct {
	s         *Service
	id        int64
	workspace int64
	user      int64
	token     string
	released  atomic.Bool
	slot      func()
}

func (r *Reservation) WithSlot(release func()) *Reservation {
	if r == nil {
		r = &Reservation{}
	}
	r.slot = release
	return r
}

func (r *Reservation) EndTurn() {
	if r != nil {
		r.endSlot()
	}
}

func (r *Reservation) endSlot() {
	if r.slot != nil {
		r.slot()
	}
}

func (r *Reservation) Release(ctx context.Context) {
	if r == nil || !r.released.CompareAndSwap(false, true) {
		return
	}
	r.endSlot()
	if r.s == nil {
		return
	}
	if _, err := r.s.db.ExecContext(context.WithoutCancel(ctx), `DELETE FROM usage_budget_reservations WHERE id = ? AND workspace_id = ? AND user_id = ? AND token = ?`,
		r.id, r.workspace, r.user, r.token); err != nil {
		slog.Warn("budgets: releasing a reservation", "err", err)
	}
	r.s.alert(ctx, r.workspace, r.user)
}

func (r *Reservation) Unknown(ctx context.Context) {
	if r == nil || r.released.Load() {
		return
	}
	r.endSlot()
	if r.s == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	tx, err := r.s.db.BeginTx(ctx, nil)
	if err != nil {
		slog.Warn("budgets: marking a reservation as an unknown outcome", "err", err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE usage_budget_reservations SET unknown = 1 WHERE id = ? AND workspace_id = ? AND user_id = ? AND token = ?`,
		r.id, r.workspace, r.user, r.token); err != nil {
		slog.Warn("budgets: marking a reservation as an unknown outcome", "err", err)
		return
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_budget_reservations WHERE workspace_id = ? AND user_id = ? AND unknown = 1
		AND expires_at <= ?
		AND id NOT IN (SELECT id FROM usage_budget_reservations WHERE workspace_id = ? AND user_id = ? AND unknown = 1 ORDER BY id DESC LIMIT ?)`,
		r.workspace, r.user, r.s.now().UTC().Add(ReservationTTL-UnknownGrace).Format(timeFormat), r.workspace, r.user, MaxUnknownOutcomes); err != nil {
		slog.Warn("budgets: trimming the unknown outcomes", "err", err)
		return
	}
	if err := tx.Commit(); err != nil {
		slog.Warn("budgets: marking a reservation as an unknown outcome", "err", err)
	}
}

type ExceededError struct {
	Cap      string
	Currency string
	Resets   string
}

func (e *ExceededError) Error() string { return "budget: the monthly spending cap is reached" }

func (e *ExceededError) API() *apierr.Error {
	return apierr.New(http.StatusForbidden, apierr.CodeBudgetExceeded, "the monthly spending cap is reached",
		apierr.Params{"cap": e.Cap, "currency": e.Currency, "resets": e.Resets})
}

func AsExceeded(err error) (*ExceededError, bool) {
	var e *ExceededError
	return e, errors.As(err, &e)
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func sweepExpired(ctx context.Context, q querier, now time.Time) error {
	_, err := q.ExecContext(ctx, `DELETE FROM usage_budget_reservations WHERE expires_at <= ?`, now.Format(timeFormat))
	return err
}

func reservedFor(ctx context.Context, q querier, workspace, user int64, now time.Time) (*big.Int, error) {
	rows, err := q.QueryContext(ctx, `SELECT amount FROM usage_budget_reservations WHERE workspace_id = ? AND user_id = ? AND expires_at > ?`,
		workspace, user, now.Format(timeFormat))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := new(big.Int)
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		total.Add(total, big.NewInt(n))
	}
	return total, rows.Err()
}

func capScaled(micro int64) *big.Int {
	n := big.NewInt(micro)
	return n.Mul(n, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(usageprices.CostScale()-currency.PriceDecimals)), nil))
}

func (s *Service) Reserve(ctx context.Context, t Turn) (*Reservation, error) {
	if !t.Funding.WorkspacePaid() && !t.AlreadyRuns || t.AlreadyRuns && t.ID == "" {
		return nil, nil
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := sweepExpired(ctx, tx, now); err != nil {
		return nil, err
	}
	if own, err := s.ownReservation(ctx, tx, t); err != nil || own != nil || t.AlreadyRuns {
		if err == nil {
			err = tx.Commit()
		}
		return own, err
	}
	eff, err := effectiveCapOf(ctx, tx, t.Workspace, t.User)
	if err != nil || !eff.capped {
		return s.commitWithout(tx, err)
	}
	micro := eff.micro
	bound, priced, err := s.prices.TurnBound(ctx, tx, t.Workspace, now, t.Engine, t.Model, ReservedInputTokens, ReservedOutputTokens)
	if err != nil || !priced {
		return s.commitWithout(tx, err)
	}
	held, err := amountOf(bound)
	if err != nil {
		return nil, err
	}
	spend, err := s.prices.WorkspacePaidMonth(ctx, tx, t.Workspace, t.User, now)
	if err != nil {
		return nil, err
	}
	reserved, err := reservedFor(ctx, tx, t.Workspace, t.User, now)
	if err != nil {
		return nil, err
	}
	if new(big.Int).Add(spend.Cost, reserved).Cmp(capScaled(micro)) >= 0 {
		_ = tx.Rollback()
		s.alert(ctx, t.Workspace, t.User)
		return nil, &ExceededError{Cap: currency.FormatPrice(micro), Currency: spend.Currency, Resets: usageprices.MonthStart(now).AddDate(0, 1, 0).Format(dayFormat)}
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO usage_budget_reservations (workspace_id, user_id, amount, expires_at, token, turn) VALUES (?, ?, ?, ?, ?, ?)`,
		t.Workspace, t.User, held, now.Add(ReservationTTL).Format(timeFormat), token, t.ID)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Reservation{s: s, id: id, workspace: t.Workspace, user: t.User, token: token}, nil
}

func (s *Service) ownReservation(ctx context.Context, tx *sql.Tx, t Turn) (*Reservation, error) {
	if t.ID == "" {
		return nil, nil
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	own := &Reservation{s: s, workspace: t.Workspace, user: t.User, token: token}
	err = tx.QueryRowContext(ctx, `UPDATE usage_budget_reservations SET token = ? WHERE workspace_id = ? AND user_id = ? AND turn = ? AND unknown = 0 RETURNING id`,
		token, t.Workspace, t.User, t.ID).Scan(&own.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return own, nil
}

func HeldTurns(ctx context.Context, db *sql.DB) ([]Turn, error) {
	rows, err := db.QueryContext(ctx, `SELECT workspace_id, user_id, turn FROM usage_budget_reservations WHERE turn <> '' AND unknown = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Turn
	for rows.Next() {
		var t Turn
		if err := rows.Scan(&t.Workspace, &t.User, &t.ID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func newToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func amountOf(bound *big.Int) (int64, error) {
	if !bound.IsInt64() {
		return 0, errors.New("budgets: the turn bound is out of range")
	}
	return bound.Int64(), nil
}

func (s *Service) commitWithout(tx *sql.Tx, err error) (*Reservation, error) {
	if err != nil {
		return nil, err
	}
	return nil, tx.Commit()
}

func (s *Service) SetCap(ctx context.Context, workspace, actor int64, user *int64, amount string) error {
	micro, err := currency.ParsePrice(amount)
	if err != nil {
		return apierr.New(http.StatusBadRequest, apierr.CodeBudgetCapInvalid, "a cap is an amount from 0 to 1000000 with at most 6 decimals")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	code, err := s.priceCurrency(ctx, tx, workspace)
	if err != nil {
		return err
	}
	target, err := s.target(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_budgets (workspace_id, user_id, cap_micro, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (workspace_id, ifnull(user_id, 0)) DO UPDATE SET cap_micro = excluded.cap_micro, updated_at = excluded.updated_at`,
		workspace, user, micro, s.now().UTC().Format(timeFormat)); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageBudgetChanged, TargetType: target.kind, Target: target.id,
		Details: audit.Details{"workspace_default": user == nil, "currency": code, "cleared": false, "unlimited": false},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) SetUnlimited(ctx context.Context, workspace, actor, user int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	code, err := s.priceCurrency(ctx, tx, workspace)
	if err != nil {
		return err
	}
	target, err := s.target(ctx, tx, workspace, &user)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_budgets (workspace_id, user_id, cap_micro, updated_at) VALUES (?, ?, NULL, ?)
		ON CONFLICT (workspace_id, ifnull(user_id, 0)) DO UPDATE SET cap_micro = NULL, updated_at = excluded.updated_at`,
		workspace, user, s.now().UTC().Format(timeFormat)); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageBudgetChanged, TargetType: target.kind, Target: target.id,
		Details: audit.Details{"workspace_default": false, "currency": code, "cleared": false, "unlimited": true},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ClearCap(ctx context.Context, workspace, actor int64, user *int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	code, err := s.priceCurrency(ctx, tx, workspace)
	if err != nil {
		return err
	}
	target, err := s.target(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM usage_budgets WHERE workspace_id = ? AND ifnull(user_id, 0) = ifnull(?, 0)`, workspace, user)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageBudgetChanged, TargetType: target.kind, Target: target.id,
		Details: audit.Details{"workspace_default": user == nil, "currency": code, "cleared": true, "unlimited": false},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

type auditTarget struct {
	kind string
	id   int64
}

func (s *Service) target(ctx context.Context, q querier, workspace int64, user *int64) (auditTarget, error) {
	if user == nil {
		return auditTarget{audit.TargetWorkspace, workspace}, nil
	}
	var member bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?)`, workspace, *user).Scan(&member); err != nil {
		return auditTarget{}, err
	}
	if !member {
		return auditTarget{}, apierr.New(http.StatusNotFound, apierr.CodeBudgetMemberUnknown, "that person isn't a member of this workspace")
	}
	return auditTarget{audit.TargetUser, *user}, nil
}

func (s *Service) priceCurrency(ctx context.Context, q querier, workspace int64) (string, error) {
	var code string
	err := q.QueryRowContext(ctx, `SELECT currency FROM usage_price_versions WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierr.New(http.StatusConflict, apierr.CodeBudgetNoPrices, "the workspace has no price table: a cap is in its currency")
	}
	return code, err
}
