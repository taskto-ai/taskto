package usageprices

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/usage"
)

const (
	MaxEntries    = 500
	dayFormat     = "2006-01-02"
	timeFormat    = "2006-01-02T15:04:05.000Z"
	maxFutureDays = 366
)

type Price struct {
	Engine     string  `json:"engine"`
	Model      string  `json:"model"`
	Input      *string `json:"input"`
	Output     *string `json:"output"`
	CacheRead  *string `json:"cache_read"`
	CacheWrite *string `json:"cache_write"`
}

type Version struct {
	Version       int64  `json:"version"`
	Currency      string `json:"currency"`
	EffectiveFrom string `json:"effective_from"`
	CreatedAt     string `json:"created_at"`
	Models        int64  `json:"models"`
}

type Table struct {
	Version       int64         `json:"version"`
	Currency      string        `json:"currency"`
	EffectiveFrom string        `json:"effective_from"`
	CreatedAt     string        `json:"created_at"`
	Prices        []Price       `json:"prices" apitypes:"nonnull"`
	History       []Version     `json:"history" apitypes:"nonnull"`
	Defaults      DefaultPrices `json:"defaults"`
}

type Change struct {
	Version       int64   `json:"version"`
	Currency      string  `json:"currency"`
	EffectiveFrom string  `json:"effective_from"`
	Prices        []Price `json:"prices" apitypes:"nonnull"`
}

type Service struct {
	db       *sql.DB
	now      func() time.Time
	defaults *defaultSet
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now, defaults: loadBundled()} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

var errNoVersion = apierr.New(http.StatusNotFound, apierr.CodeUsagePricesNotFound, "no such price version")

func (s *Service) Table(ctx context.Context, workspace, version int64) (Table, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Table{}, err
	}
	defer func() { _ = tx.Rollback() }()
	t, err := readTable(ctx, tx, workspace, version)
	if err != nil {
		return Table{}, err
	}
	t.Defaults = s.defaultPrices()
	return t, nil
}

func readTable(ctx context.Context, q querier, workspace, version int64) (Table, error) {
	t := Table{Prices: []Price{}, History: []Version{}}
	rows, err := q.QueryContext(ctx, `SELECT v.version, v.currency, v.effective_from, v.created_at,
		(SELECT count(*) FROM usage_prices p WHERE p.workspace_id = v.workspace_id AND p.version = v.version)
		FROM usage_price_versions v WHERE v.workspace_id = ? ORDER BY v.version DESC`, workspace)
	if err != nil {
		return Table{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Version, &v.Currency, &v.EffectiveFrom, &v.CreatedAt, &v.Models); err != nil {
			return Table{}, err
		}
		t.History = append(t.History, v)
	}
	if err := rows.Err(); err != nil {
		return Table{}, err
	}
	if len(t.History) == 0 {
		if version != 0 {
			return Table{}, errNoVersion
		}
		return t, nil
	}
	chosen := t.History[0]
	if version != 0 {
		found := false
		for _, v := range t.History {
			if v.Version == version {
				chosen, found = v, true
			}
		}
		if !found {
			return Table{}, errNoVersion
		}
	}
	t.Version, t.Currency, t.EffectiveFrom, t.CreatedAt = chosen.Version, chosen.Currency, chosen.EffectiveFrom, chosen.CreatedAt
	entries, err := q.QueryContext(ctx, `SELECT engine, model, input_micro, output_micro, cache_read_micro, cache_write_micro
		FROM usage_prices WHERE workspace_id = ? AND version = ? ORDER BY engine, model`, workspace, chosen.Version)
	if err != nil {
		return Table{}, err
	}
	defer entries.Close()
	for entries.Next() {
		var p Price
		var in, out, cr, cw sql.NullInt64
		if err := entries.Scan(&p.Engine, &p.Model, &in, &out, &cr, &cw); err != nil {
			return Table{}, err
		}
		p.Input, p.Output, p.CacheRead, p.CacheWrite = text(in), text(out), text(cr), text(cw)
		t.Prices = append(t.Prices, p)
	}
	return t, entries.Err()
}

func text(n sql.NullInt64) *string {
	if !n.Valid {
		return nil
	}
	s := currency.FormatPrice(n.Int64)
	return &s
}

type micro struct{ input, output, cacheRead, cacheWrite *int64 }

func (m micro) priced() bool {
	return m.input != nil || m.output != nil || m.cacheRead != nil || m.cacheWrite != nil
}

type checkedEntry struct {
	engine, model string
	micro
}

func invalid(code apierr.Code, msg string) *apierr.Error {
	return apierr.New(http.StatusBadRequest, code, msg)
}

func parseOne(text *string) (*int64, error) {
	if text == nil {
		return nil, nil
	}
	v, err := currency.ParsePrice(*text)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func checkPrices(prices []Price) ([]checkedEntry, error) {
	if len(prices) > MaxEntries {
		return nil, invalid(apierr.CodeUsagePricesLimit, "too many models in one price table")
	}
	seen := map[[2]string]bool{}
	out := make([]checkedEntry, 0, len(prices))
	for _, p := range prices {
		if !validName(p.Engine, 64) || !validName(p.Model, usage.MaxModelUnits*4) || !usage.ValidModel(p.Model) {
			return nil, invalid(apierr.CodeUsagePricesModel, "an engine and a model need a name without line breaks or spaces around it")
		}
		key := [2]string{p.Engine, p.Model}
		if seen[key] {
			return nil, invalid(apierr.CodeUsagePricesDuplicate, "a model is listed twice")
		}
		seen[key] = true
		var e checkedEntry
		e.engine, e.model = p.Engine, p.Model
		var err error
		for _, f := range []struct {
			in  *string
			out **int64
		}{{p.Input, &e.input}, {p.Output, &e.output}, {p.CacheRead, &e.cacheRead}, {p.CacheWrite, &e.cacheWrite}} {
			if *f.out, err = parseOne(f.in); err != nil {
				return nil, invalid(apierr.CodeUsagePricesPrice, "a price is a number from 0 to 1000000 with at most 6 decimals")
			}
		}
		out = append(out, e)
	}
	return out, nil
}

func validName(s string, max int) bool {
	if s == "" || len(s) > max || strings.TrimSpace(s) != s {
		return false
	}
	return !strings.ContainsFunc(s, unicode.IsControl)
}

func (s *Service) Replace(ctx context.Context, workspace, actor int64, c Change) (Table, error) {
	if !currency.Known(c.Currency) {
		return Table{}, invalid(apierr.CodeUsagePricesCurrency, "the currency isn't on the list")
	}
	if c.Prices == nil {
		return Table{}, apierr.New(http.StatusBadRequest, apierr.CodeBadRequest, "prices is a list; send an empty list to clear the table")
	}
	entries, err := checkPrices(c.Prices)
	if err != nil {
		return Table{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Table{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.now().UTC()
	today := now.Truncate(24 * time.Hour)
	effective, err := s.effective(c.EffectiveFrom, today)
	if err != nil {
		return Table{}, err
	}
	var latest int64
	var latestCurrency, latestFrom string
	err = tx.QueryRowContext(ctx, `SELECT version, currency, effective_from FROM usage_price_versions
		WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&latest, &latestCurrency, &latestFrom)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Table{}, err
	}
	if latest != c.Version {
		return Table{}, apierr.New(http.StatusConflict, apierr.CodeUsagePricesChanged, "the price table changed")
	}
	if latest > 0 {
		if latestCurrency != c.Currency {
			return Table{}, invalid(apierr.CodeUsagePricesCurrencyFixed, "the currency of a workspace's prices can't change")
		}
		if effective.Before(today) || effective.Format(dayFormat) < latestFrom {
			return Table{}, invalid(apierr.CodeUsagePricesEffective, "a new version can't take effect before today or before the last version")
		}
	}
	next := latest + 1
	day := effective.Format(dayFormat)
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_price_versions (workspace_id, version, currency, effective_from, created_at)
		VALUES (?, ?, ?, ?, ?)`, workspace, next, c.Currency, day, now.Format(timeFormat)); err != nil {
		return Table{}, err
	}
	for _, e := range entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO usage_prices
			(workspace_id, version, engine, model, input_micro, output_micro, cache_read_micro, cache_write_micro)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, workspace, next, e.engine, e.model, e.input, e.output, e.cacheRead, e.cacheWrite); err != nil {
			return Table{}, err
		}
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.UsagePricesChanged,
		TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"version": next, "currency": c.Currency, "models": len(entries), "effective_from": day},
	}); err != nil {
		return Table{}, err
	}
	table, err := readTable(ctx, tx, workspace, next)
	if err != nil {
		return Table{}, err
	}
	table.Defaults = s.defaultPrices()
	return table, tx.Commit()
}

func (s *Service) effective(given string, today time.Time) (time.Time, error) {
	if given == "" {
		return today, nil
	}
	day, err := time.Parse(dayFormat, given)
	if err != nil || day.Year() < 2000 || day.After(today.AddDate(0, 0, maxFutureDays)) {
		return time.Time{}, invalid(apierr.CodeUsagePricesEffective, "the day a version takes effect isn't a date from 2000 to a year ahead")
	}
	return day, nil
}
