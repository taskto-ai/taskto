package usageinvoices

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

const (
	MaxInvoices   = 1000
	maxMonths     = 12
	defaultMonths = 3
	maxEngineLen  = 64
	monthFormat   = "2006-01"
	timeFormat    = "2006-01-02T15:04:05.000Z"
	dayFormat     = "2006-01-02"
	microScale    = currency.PriceDecimals
)

type Figure struct {
	Amount    string `json:"amount"`
	Currency  string `json:"currency"`
	UpdatedAt string `json:"updated_at"`
}

type Row struct {
	Month               string  `json:"month"`
	Engine              string  `json:"engine"`
	Invoice             *Figure `json:"invoice"`
	EstimatedCost       string  `json:"estimated_cost"`
	LowerBound          bool    `json:"lower_bound"`
	Difference          *string `json:"difference"`
	CurrencyMismatch    bool    `json:"currency_mismatch"`
	PricedTurns         int64   `json:"priced_turns"`
	UnpricedTurns       int64   `json:"unpriced_turns"`
	DefaultPricedTurns  int64   `json:"default_priced_turns"`
	UnknownFundingTurns int64   `json:"unknown_funding_turns"`
}

type Report struct {
	Currency string `json:"currency"`
	From     string `json:"from"`
	To       string `json:"to"`
	Rows     []Row  `json:"rows" apitypes:"nonnull"`
}

type Input struct {
	Amount string `json:"amount"`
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

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) Report(ctx context.Context, workspace int64, fromMonth, toMonth string) (Report, error) {
	from, to, err := s.monthRange(fromMonth, toMonth)
	if err != nil {
		return Report{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return s.report(ctx, tx, workspace, from, to)
}

func (s *Service) Set(ctx context.Context, workspace, actor int64, month, engine, amount string) (Row, error) {
	start, err := s.single(month)
	if err != nil {
		return Row{}, err
	}
	if !validEngine(engine) {
		return Row{}, apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceEngine, "an engine is a name without line breaks or spaces around it")
	}
	micro, err := currency.ParsePrice(amount)
	if err != nil {
		return Row{}, apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceAmount, "an invoice is an amount from 0 to 1000000 with at most 6 decimals")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Row{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillAdmin(ctx, tx, workspace, actor); err != nil {
		return Row{}, err
	}
	code, err := priceCurrency(ctx, tx, workspace)
	if err != nil {
		return Row{}, err
	}
	stamp := s.now().UTC().Format(timeFormat)
	res, err := tx.ExecContext(ctx, `UPDATE usage_invoices SET currency = ?, amount_micro = ?, updated_at = ?
		WHERE workspace_id = ? AND month = ? AND engine = ?`, code, micro, stamp, workspace, month, engine)
	if err != nil {
		return Row{}, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return Row{}, err
	} else if n == 0 {
		var held int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM usage_invoices WHERE workspace_id = ?`, workspace).Scan(&held); err != nil {
			return Row{}, err
		}
		if held >= MaxInvoices {
			return Row{}, apierr.New(http.StatusConflict, apierr.CodeUsageInvoiceLimit, "a workspace keeps at most 1000 invoices")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_invoices (workspace_id, month, engine, currency, amount_micro, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			workspace, month, engine, code, micro, stamp); err != nil {
			return Row{}, err
		}
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageInvoiceChanged, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"month": month, "currency": code, "cleared": false},
	}); err != nil {
		return Row{}, err
	}
	report, err := s.report(ctx, tx, workspace, start, start)
	if err != nil {
		return Row{}, err
	}
	if err := tx.Commit(); err != nil {
		return Row{}, err
	}
	for _, row := range report.Rows {
		if row.Engine == engine {
			return row, nil
		}
	}
	return Row{}, errors.New("usage invoices: the saved invoice is not in its report")
}

func (s *Service) Clear(ctx context.Context, workspace, actor int64, month, engine string) error {
	if _, err := time.Parse(monthFormat, month); err != nil || len(month) != len(monthFormat) {
		return apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceMonth, "a month is YYYY-MM")
	}
	if !validEngine(engine) {
		return apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceEngine, "an engine is a name without line breaks or spaces around it")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillAdmin(ctx, tx, workspace, actor); err != nil {
		return err
	}
	var code string
	err = tx.QueryRowContext(ctx, `SELECT currency FROM usage_invoices WHERE workspace_id = ? AND month = ? AND engine = ?`, workspace, month, engine).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.New(http.StatusNotFound, apierr.CodeUsageInvoiceNotFound, "no invoice is recorded for that month and engine")
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_invoices WHERE workspace_id = ? AND month = ? AND engine = ?`, workspace, month, engine); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsageInvoiceChanged, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"month": month, "currency": code, "cleared": true},
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) report(ctx context.Context, q querier, workspace int64, from, to time.Time) (Report, error) {
	paid, code, err := s.prices.WorkspacePaidByEngine(ctx, q, workspace, from, to)
	if err != nil {
		return Report{}, err
	}
	invoices, err := readInvoices(ctx, q, workspace, from.Format(monthFormat), to.Format(monthFormat))
	if err != nil {
		return Report{}, err
	}
	keys := map[usageprices.MonthEngine]bool{}
	for k := range paid {
		keys[k] = true
	}
	for k := range invoices {
		keys[k] = true
	}
	scale := usageprices.CostScale()
	out := Report{Currency: code, From: from.Format(monthFormat), To: to.Format(monthFormat), Rows: []Row{}}
	for k := range keys {
		totals := paid[k]
		if totals == nil {
			totals = &usageprices.PaidTotals{Cost: new(big.Int)}
		}
		row := Row{
			Month: k.Month, Engine: k.Engine, EstimatedCost: currency.FormatScaled(totals.Cost, scale),
			LowerBound: totals.UnpricedTurns > 0, PricedTurns: totals.PricedTurns, UnpricedTurns: totals.UnpricedTurns,
			DefaultPricedTurns: totals.DefaultPricedTurns, UnknownFundingTurns: totals.UnknownFundingTurns,
		}
		if inv, ok := invoices[k]; ok {
			row.Invoice = &Figure{Amount: currency.FormatPrice(inv.micro), Currency: inv.currency, UpdatedAt: inv.updatedAt}
			if inv.currency != code {
				row.CurrencyMismatch = true
			} else {
				exact := new(big.Int).Mul(big.NewInt(inv.micro), new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale-microScale)), nil))
				diff := currency.FormatScaled(exact.Sub(exact, totals.Cost), scale)
				row.Difference = &diff
			}
		}
		out.Rows = append(out.Rows, row)
	}
	slices.SortFunc(out.Rows, func(a, b Row) int {
		return cmp.Or(strings.Compare(b.Month, a.Month), strings.Compare(a.Engine, b.Engine))
	})
	return out, nil
}

type stored struct {
	micro     int64
	currency  string
	updatedAt string
}

func readInvoices(ctx context.Context, q querier, workspace int64, from, to string) (map[usageprices.MonthEngine]stored, error) {
	rows, err := q.QueryContext(ctx, `SELECT month, engine, currency, amount_micro, updated_at FROM usage_invoices
		WHERE workspace_id = ? AND month >= ? AND month <= ?`, workspace, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[usageprices.MonthEngine]stored{}
	for rows.Next() {
		var k usageprices.MonthEngine
		var v stored
		if err := rows.Scan(&k.Month, &k.Engine, &v.currency, &v.micro, &v.updatedAt); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func priceCurrency(ctx context.Context, q querier, workspace int64) (string, error) {
	var code string
	err := q.QueryRowContext(ctx, `SELECT currency FROM usage_price_versions WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&code)
	if errors.Is(err, sql.ErrNoRows) {
		return "", apierr.New(http.StatusConflict, apierr.CodeUsageInvoiceNoPrices, "the workspace has no price table: an invoice is in its currency")
	}
	return code, err
}

func validEngine(s string) bool {
	return s != "" && len(s) <= maxEngineLen && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

func (s *Service) earliest() time.Time {
	cutoff := s.now().UTC().AddDate(0, 0, -usage.RetentionDays)
	cutoff = time.Date(cutoff.Year(), cutoff.Month(), cutoff.Day(), 0, 0, 0, 0, time.UTC)
	first := usageprices.MonthStart(cutoff)
	if first.Before(cutoff) {
		first = first.AddDate(0, 1, 0)
	}
	return first
}

func (s *Service) single(month string) (time.Time, error) {
	t, err := time.Parse(monthFormat, month)
	if err != nil || len(month) != len(monthFormat) || t.After(usageprices.MonthStart(s.now())) || t.Before(s.earliest()) {
		return time.Time{}, apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceMonth, "a month is YYYY-MM, not in the future and not older than the usage that is kept")
	}
	return t, nil
}

func (s *Service) monthRange(fromMonth, toMonth string) (time.Time, time.Time, error) {
	bad := apierr.New(http.StatusBadRequest, apierr.CodeUsageInvoiceRange, "from and to are months, from not after to, at most 12 months, none in the future or older than the usage that is kept")
	current := usageprices.MonthStart(s.now())
	to := current
	var err error
	if toMonth != "" {
		if to, err = time.Parse(monthFormat, toMonth); err != nil || len(toMonth) != len(monthFormat) {
			return time.Time{}, time.Time{}, bad
		}
	}
	from := to.AddDate(0, -(defaultMonths - 1), 0)
	if fromMonth != "" {
		if from, err = time.Parse(monthFormat, fromMonth); err != nil || len(fromMonth) != len(monthFormat) {
			return time.Time{}, time.Time{}, bad
		}
	}
	if from.After(to) || to.After(current) || from.Before(s.earliest()) || to.AddDate(0, -(maxMonths-1), 0).After(from) {
		return time.Time{}, time.Time{}, bad
	}
	return from, to, nil
}

func stillAdmin(ctx context.Context, tx *sql.Tx, workspace, actor int64) error {
	var role string
	err := tx.QueryRowContext(ctx, `SELECT role FROM memberships WHERE workspace_id = ? AND user_id = ?`, workspace, actor).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && role != "admin") {
		return apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	}
	return err
}
