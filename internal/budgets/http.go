package budgets

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/currency"
	"taskto.ai/taskto/internal/usageprices"
)

const (
	maxBody    = 4 << 10
	maxMembers = 5000
)

type Amount struct {
	Amount    string `json:"amount"`
	Unlimited bool   `json:"unlimited"`
}

type Person struct {
	User          int64   `json:"user_id"`
	Name          string  `json:"name"`
	Cap           *string `json:"cap"`
	Unlimited     bool    `json:"unlimited"`
	EffectiveCap  *string `json:"effective_cap"`
	Spent         string  `json:"spent"`
	PricedTurns   int64   `json:"priced_turns"`
	UnpricedTurns int64   `json:"unpriced_turns"`
}

type Overview struct {
	Currency  string   `json:"currency"`
	Month     string   `json:"month"`
	Resets    string   `json:"resets"`
	Default   *string  `json:"default"`
	People    []Person `json:"people" apitypes:"nonnull"`
	Truncated bool     `json:"truncated"`
}

type Mine struct {
	Currency      string  `json:"currency"`
	Month         string  `json:"month"`
	Resets        string  `json:"resets"`
	Cap           *string `json:"cap"`
	Spent         string  `json:"spent"`
	Remaining     *string `json:"remaining"`
	PricedTurns   int64   `json:"priced_turns"`
	UnpricedTurns int64   `json:"unpriced_turns"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/budgets"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdmin(h) }
	mux.Handle("GET "+base, admin(s.handleOverview))
	mux.Handle("PUT "+base+"/default", admin(s.handleSet(false)))
	mux.Handle("DELETE "+base+"/default", admin(s.handleClear(false)))
	mux.Handle("PUT "+base+"/people/{user}", admin(s.handleSet(true)))
	mux.Handle("DELETE "+base+"/people/{user}", admin(s.handleClear(true)))
	mux.Handle("GET "+base+"/me", accounts.RequireMember(http.HandlerFunc(s.handleMine)))
	s.groupRoutes(mux, accounts, base+"/groups")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("budgets: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func target(w http.ResponseWriter, r *http.Request, person bool) (*int64, bool) {
	if !person {
		return nil, true
	}
	id, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || id < 1 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeBudgetMemberUnknown, "that person isn't a member of this workspace")
		return nil, false
	}
	return &id, true
}

func (s *Service) handleSet(person bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in Amount
		if !apierr.ReadJSON(w, r, &in, maxBody) {
			return
		}
		user, ok := target(w, r, person)
		if !ok {
			return
		}
		workspace, actor := caller(r)
		if err := s.apply(r.Context(), workspace, actor, user, in); err != nil {
			fail(w, r, err)
			return
		}
		s.respond(w, r, workspace)
	}
}

func (s *Service) apply(ctx context.Context, workspace, actor int64, user *int64, in Amount) error {
	if !in.Unlimited {
		return s.SetCap(ctx, workspace, actor, user, in.Amount)
	}
	if user == nil || in.Amount != "" {
		return apierr.New(http.StatusBadRequest, apierr.CodeBudgetCapInvalid, "a person has no cap or an amount, and the workspace default always has an amount")
	}
	return s.SetUnlimited(ctx, workspace, actor, *user)
}

func (s *Service) handleClear(person bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := target(w, r, person)
		if !ok {
			return
		}
		workspace, actor := caller(r)
		if err := s.ClearCap(r.Context(), workspace, actor, user); err != nil {
			fail(w, r, err)
			return
		}
		s.respond(w, r, workspace)
	}
}

func (s *Service) respond(w http.ResponseWriter, r *http.Request, workspace int64) {
	out, err := s.Overview(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, out)
}

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	s.respond(w, r, workspace)
}

func (s *Service) handleMine(w http.ResponseWriter, r *http.Request) {
	workspace, user := caller(r)
	out, err := s.Mine(r.Context(), workspace, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, out)
}

func text(micro int64) string { return currency.FormatPrice(micro) }

func (s *Service) Overview(ctx context.Context, workspace int64) (Overview, error) {
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Overview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	spends, code, err := s.prices.WorkspacePaidAll(ctx, tx, workspace, now)
	if err != nil {
		return Overview{}, err
	}
	out := Overview{Currency: code, Month: now.Format("2006-01"), Resets: usageprices.MonthStart(now).AddDate(0, 1, 0).Format(dayFormat), People: []Person{}}
	caps := map[int64]sql.NullInt64{}
	rows, err := tx.QueryContext(ctx, `SELECT user_id, cap_micro FROM usage_budgets WHERE workspace_id = ?`, workspace)
	if err != nil {
		return Overview{}, err
	}
	var defaultCap *int64
	for rows.Next() {
		var user, micro sql.NullInt64
		if err := rows.Scan(&user, &micro); err != nil {
			_ = rows.Close()
			return Overview{}, err
		}
		if user.Valid {
			caps[user.Int64] = micro
		} else {
			defaultCap = &micro.Int64
		}
	}
	if err := rows.Close(); err != nil {
		return Overview{}, err
	}
	if defaultCap != nil {
		d := text(*defaultCap)
		out.Default = &d
	}
	members, err := tx.QueryContext(ctx, `SELECT u.id, u.name FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? ORDER BY u.name, u.id LIMIT ?`, workspace, maxMembers+1)
	if err != nil {
		return Overview{}, err
	}
	defer members.Close()
	for members.Next() {
		if len(out.People) == maxMembers {
			out.Truncated = true
			break
		}
		p := Person{Spent: "0"}
		if err := members.Scan(&p.User, &p.Name); err != nil {
			return Overview{}, err
		}
		if micro, ok := caps[p.User]; ok && micro.Valid {
			c := text(micro.Int64)
			p.Cap, p.EffectiveCap = &c, &c
		} else if ok {
			p.Unlimited = true
		} else {
			p.EffectiveCap = out.Default
		}
		if sp := spends[p.User]; sp != nil {
			p.Spent = currency.FormatScaled(sp.Cost, usageprices.CostScale())
			p.PricedTurns, p.UnpricedTurns = sp.PricedTurns, sp.UnpricedTurns
		}
		out.People = append(out.People, p)
	}
	return out, members.Err()
}

func (s *Service) Mine(ctx context.Context, workspace, user int64) (Mine, error) {
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Mine{}, err
	}
	defer func() { _ = tx.Rollback() }()
	spend, err := s.prices.WorkspacePaidMonth(ctx, tx, workspace, user, now)
	if err != nil {
		return Mine{}, err
	}
	out := Mine{
		Currency: spend.Currency, Month: now.Format("2006-01"), Resets: usageprices.MonthStart(now).AddDate(0, 1, 0).Format(dayFormat),
		Spent: currency.FormatScaled(spend.Cost, usageprices.CostScale()), PricedTurns: spend.PricedTurns, UnpricedTurns: spend.UnpricedTurns,
	}
	micro, capped, err := capOf(ctx, tx, workspace, user)
	if err != nil {
		return Mine{}, err
	}
	if capped {
		c := text(micro)
		left := new(big.Int).Sub(capScaled(micro), spend.Cost)
		if left.Sign() < 0 {
			left.SetInt64(0)
		}
		r := currency.FormatScaled(left, usageprices.CostScale())
		out.Cap, out.Remaining = &c, &r
	}
	return out, nil
}
