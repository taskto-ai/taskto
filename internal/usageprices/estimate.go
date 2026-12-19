package usageprices

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/usage"
)

const (
	costScale      = 12
	monthFormat    = "2006-01"
	maxMonths      = 13
	defaultMonths  = 3
	maxGroupsShown = 200
)

type Reason string

const (
	UnknownModel    Reason = "unknown_model"
	UnpricedModel   Reason = "unpriced_model"
	UnreportedCount Reason = "unreported_count"
)

type Person struct {
	User          *int64 `json:"user_id"`
	Name          string `json:"name"`
	Member        bool   `json:"member"`
	Month         string `json:"month"`
	EstimatedCost string `json:"estimated_cost"`
	PricedRows    int64  `json:"priced_rows"`
	PricedTurns   int64  `json:"priced_turns"`
	UnpricedRows  int64  `json:"unpriced_rows"`
	UnpricedTurns int64  `json:"unpriced_turns"`
}

type UnpricedGroup struct {
	Engine string  `json:"engine"`
	Model  *string `json:"model"`
	Reason Reason  `json:"reason"`
	Rows   int64   `json:"rows"`
	Turns  int64   `json:"turns"`
}

type PricedGroup struct {
	Engine        string      `json:"engine"`
	Model         string      `json:"model"`
	PriceSource   PriceSource `json:"price_source"`
	Rows          int64       `json:"rows"`
	Turns         int64       `json:"turns"`
	EstimatedCost string      `json:"estimated_cost"`
}

type Estimate struct {
	Currency      string          `json:"currency"`
	From          string          `json:"from"`
	To            string          `json:"to"`
	EstimatedCost string          `json:"estimated_cost"`
	PricedRows    int64           `json:"priced_rows"`
	PricedTurns   int64           `json:"priced_turns"`
	DefaultRows   int64           `json:"default_rows"`
	UnpricedRows  int64           `json:"unpriced_rows"`
	UnpricedTurns int64           `json:"unpriced_turns"`
	People        []Person        `json:"people" apitypes:"nonnull"`
	Priced        []PricedGroup   `json:"priced" apitypes:"nonnull"`
	Unpriced      []UnpricedGroup `json:"unpriced" apitypes:"nonnull"`
}

type pricedVersion struct {
	effective string
	entries   map[[2]string]micro
}

type tally struct {
	cost          big.Int
	pricedRows    int64
	pricedTurns   int64
	unpricedRows  int64
	unpricedTurns int64
}

type personMonth struct {
	user      int64
	workspace bool
	month     string
}

type groupKey struct {
	engine, model string
	known         bool
	reason        Reason
}

type pricedKey struct {
	engine, model string
	source        PriceSource
}

type pricedTally struct {
	cost  big.Int
	rows  int64
	turns int64
}

type category struct {
	count   *int64
	partial bool
	price   *int64
}

func categories(r usage.Row, entry micro) ([4]category, bool) {
	cats := [4]category{
		{r.InputTokens, r.InputPartial, entry.input},
		{r.OutputTokens, r.OutputPartial, entry.output},
		{r.CacheReadTokens, r.CacheReadPartial, entry.cacheRead},
		{r.CacheWriteTokens, r.CacheWritePartial, entry.cacheWrite},
	}
	if usage.CacheReadInInput(r.Source, r.Engine) && r.InputTokens != nil && r.CacheReadTokens != nil {
		if *r.CacheReadTokens > *r.InputTokens {
			return cats, false
		}
		rest := *r.InputTokens - *r.CacheReadTokens
		cats[0].count = &rest
		cats[0].partial = r.InputPartial || r.CacheReadPartial
	}
	return cats, true
}

func entryFor(r usage.Row, versions []pricedVersion, defaults map[[2]string]micro) (micro, bool, PriceSource) {
	key := [2]string{r.Engine, *r.Model}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].effective <= r.Day {
			entry, found := versions[i].entries[key]
			return entry, found, SourceWorkspace
		}
	}
	entry, found := defaults[key]
	return entry, found, SourceDefault
}

func priceRow(r usage.Row, versions []pricedVersion, defaults map[[2]string]micro) (*big.Int, PriceSource, Reason) {
	if r.Model == nil {
		return nil, "", UnknownModel
	}
	entry, found, source := entryFor(r, versions, defaults)
	if !found || !entry.priced() {
		return nil, "", UnpricedModel
	}
	cats, consistent := categories(r, entry)
	if !consistent {
		return nil, "", UnreportedCount
	}
	total := new(big.Int)
	for _, k := range cats {
		switch {
		case k.price != nil && (k.count == nil || k.partial):
			return nil, "", UnreportedCount
		case k.price == nil && k.count != nil && *k.count > 0:
			return nil, "", UnpricedModel
		case k.price != nil:
			total.Add(total, new(big.Int).Mul(big.NewInt(*k.count), big.NewInt(*k.price)))
		}
	}
	return total, source, ""
}

func (s *Service) Estimate(ctx context.Context, workspace int64, fromMonth, toMonth string) (Estimate, error) {
	from, to, err := s.months(fromMonth, toMonth)
	if err != nil {
		return Estimate{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Estimate{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out, err := estimateFrom(ctx, tx, workspace, from, to, s.defaults)
	if err != nil {
		return Estimate{}, err
	}
	return out, tx.Commit()
}

func estimateFrom(ctx context.Context, q querier, workspace int64, from, to time.Time, fallback *defaultSet) (Estimate, error) {
	firstDay, lastDay := from, to.AddDate(0, 1, -1)
	out := Estimate{From: from.Format(monthFormat), To: to.Format(monthFormat), People: []Person{}, Priced: []PricedGroup{}, Unpriced: []UnpricedGroup{}}
	versions, code, err := schedule(ctx, q, workspace, firstDay.Format(dayFormat), lastDay.Format(dayFormat))
	if err != nil {
		return Estimate{}, err
	}
	defaults := fallback.appliesTo(code)
	out.Currency = code
	if code == "" && defaults != nil {
		out.Currency = fallback.public.Currency
	}
	people := map[personMonth]*tally{}
	pricedGroups := map[pricedKey]*pricedTally{}
	groups := map[groupKey]*UnpricedGroup{}
	var total big.Int
	err = usage.EachInWorkspace(ctx, q, workspace, firstDay, lastDay, func(user *int64, r usage.Row) error {
		who := personMonth{month: r.Day[:7], workspace: user == nil}
		if user != nil {
			who.user = *user
		}
		t := people[who]
		if t == nil {
			t = &tally{}
			people[who] = t
		}
		cost, source, reason := priceRow(r, versions, defaults)
		if cost != nil {
			t.cost.Add(&t.cost, cost)
			total.Add(&total, cost)
			t.pricedRows++
			t.pricedTurns += r.Turns
			out.PricedRows++
			out.PricedTurns += r.Turns
			if source == SourceDefault {
				out.DefaultRows++
			}
			pk := pricedKey{engine: r.Engine, model: *r.Model, source: source}
			g := pricedGroups[pk]
			if g == nil {
				g = &pricedTally{}
				pricedGroups[pk] = g
			}
			g.cost.Add(&g.cost, cost)
			g.rows++
			g.turns += r.Turns
			return nil
		}
		t.unpricedRows++
		t.unpricedTurns += r.Turns
		out.UnpricedRows++
		out.UnpricedTurns += r.Turns
		key := groupKey{engine: r.Engine, reason: reason}
		if r.Model != nil {
			key.model, key.known = *r.Model, true
		}
		g := groups[key]
		if g == nil {
			g = &UnpricedGroup{Engine: r.Engine, Model: r.Model, Reason: reason}
			groups[key] = g
		}
		g.Rows++
		g.Turns += r.Turns
		return nil
	})
	if err != nil {
		return Estimate{}, err
	}
	out.EstimatedCost = currency.FormatScaled(&total, costScale)
	names, err := readNames(ctx, q, workspace, people)
	if err != nil {
		return Estimate{}, err
	}
	for k, t := range people {
		p := Person{
			Month: k.month, EstimatedCost: currency.FormatScaled(&t.cost, costScale),
			PricedRows: t.pricedRows, PricedTurns: t.pricedTurns, UnpricedRows: t.unpricedRows, UnpricedTurns: t.unpricedTurns,
		}
		if !k.workspace {
			id := k.user
			who := names[id]
			p.User, p.Name, p.Member = &id, who.name, who.member
		}
		out.People = append(out.People, p)
	}
	slices.SortFunc(out.People, comparePeople)
	for k, g := range pricedGroups {
		out.Priced = append(out.Priced, PricedGroup{
			Engine: k.engine, Model: k.model, PriceSource: k.source, Rows: g.rows, Turns: g.turns,
			EstimatedCost: currency.FormatScaled(&g.cost, costScale),
		})
	}
	slices.SortFunc(out.Priced, func(a, b PricedGroup) int {
		return cmp.Or(
			cmp.Compare(b.Turns, a.Turns),
			strings.Compare(a.Engine, b.Engine),
			strings.Compare(a.Model, b.Model),
			strings.Compare(string(a.PriceSource), string(b.PriceSource)),
		)
	})
	if len(out.Priced) > maxGroupsShown {
		out.Priced = out.Priced[:maxGroupsShown]
	}
	for _, g := range groups {
		out.Unpriced = append(out.Unpriced, *g)
	}
	slices.SortFunc(out.Unpriced, func(a, b UnpricedGroup) int {
		if a.Turns != b.Turns {
			return int(b.Turns - a.Turns)
		}
		if c := strings.Compare(a.Engine, b.Engine); c != 0 {
			return c
		}
		return strings.Compare(modelName(a.Model), modelName(b.Model))
	})
	if len(out.Unpriced) > maxGroupsShown {
		out.Unpriced = out.Unpriced[:maxGroupsShown]
	}
	return out, nil
}

func comparePeople(a, b Person) int {
	if c := strings.Compare(b.Month, a.Month); c != 0 {
		return c
	}
	if (a.User == nil) != (b.User == nil) {
		if a.User == nil {
			return 1
		}
		return -1
	}
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		return c
	}
	if a.User == nil {
		return 0
	}
	return cmp.Compare(*a.User, *b.User)
}

func modelName(m *string) string {
	if m == nil {
		return ""
	}
	return *m
}

func (s *Service) months(fromMonth, toMonth string) (time.Time, time.Time, error) {
	bad := apierr.New(http.StatusBadRequest, apierr.CodeUsageRangeInvalid, "from and to are months, from not after to, at most 13 months apart")
	to := time.Date(s.now().UTC().Year(), s.now().UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	var err error
	if toMonth != "" {
		if to, err = time.Parse(monthFormat, toMonth); err != nil {
			return time.Time{}, time.Time{}, bad
		}
	}
	from := to.AddDate(0, -(defaultMonths - 1), 0)
	if fromMonth != "" {
		if from, err = time.Parse(monthFormat, fromMonth); err != nil {
			return time.Time{}, time.Time{}, bad
		}
	}
	if from.After(to) || from.Year() < 2000 || to.Year() > 9998 || to.AddDate(0, -(maxMonths-1), 0).After(from) {
		return time.Time{}, time.Time{}, bad
	}
	return from, to, nil
}

func schedule(ctx context.Context, q querier, workspace int64, firstDay, lastDay string) ([]pricedVersion, string, error) {
	var code string
	err := q.QueryRowContext(ctx, `SELECT currency FROM usage_price_versions WHERE workspace_id = ? ORDER BY version DESC LIMIT 1`, workspace).Scan(&code)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	rows, err := q.QueryContext(ctx, `SELECT version, effective_from FROM usage_price_versions
		WHERE workspace_id = ?1 AND effective_from <= ?3
		  AND version >= ifnull((SELECT max(version) FROM usage_price_versions WHERE workspace_id = ?1 AND effective_from <= ?2), 0)
		ORDER BY version`, workspace, firstDay, lastDay)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var versions []pricedVersion
	var numbers []int64
	for rows.Next() {
		var n int64
		var v pricedVersion
		if err := rows.Scan(&n, &v.effective); err != nil {
			return nil, "", err
		}
		v.entries = map[[2]string]micro{}
		versions, numbers = append(versions, v), append(numbers, n)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if len(versions) == 0 {
		return nil, code, nil
	}
	entries, err := q.QueryContext(ctx, `SELECT version, engine, model, input_micro, output_micro, cache_read_micro, cache_write_micro
		FROM usage_prices WHERE workspace_id = ? AND version BETWEEN ? AND ?`, workspace, numbers[0], numbers[len(numbers)-1])
	if err != nil {
		return nil, "", err
	}
	defer entries.Close()
	for entries.Next() {
		var n int64
		var engine, model string
		var in, out, cr, cw sql.NullInt64
		if err := entries.Scan(&n, &engine, &model, &in, &out, &cr, &cw); err != nil {
			return nil, "", err
		}
		if i, ok := slices.BinarySearch(numbers, n); ok {
			versions[i].entries[[2]string{engine, model}] = micro{nullable(in), nullable(out), nullable(cr), nullable(cw)}
		}
	}
	return versions, code, entries.Err()
}

func nullable(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}

type who struct {
	name   string
	member bool
}

func readNames(ctx context.Context, q querier, workspace int64, people map[personMonth]*tally) (map[int64]who, error) {
	seen := map[int64]bool{}
	ids := []int64{}
	for k := range people {
		if !k.workspace && !seen[k.user] {
			seen[k.user] = true
			ids = append(ids, k.user)
		}
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, `SELECT u.id, u.name, EXISTS (SELECT 1 FROM memberships m WHERE m.user_id = u.id AND m.workspace_id = ?)
		FROM users u WHERE u.id IN (SELECT value FROM json_each(?))`, workspace, string(list))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]who{}
	for rows.Next() {
		var id int64
		var w who
		if err := rows.Scan(&id, &w.name, &w.member); err != nil {
			return nil, err
		}
		if !w.member {
			w.name = ""
		}
		out[id] = w
	}
	return out, rows.Err()
}
