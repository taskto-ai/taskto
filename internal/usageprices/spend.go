package usageprices

import (
	"context"
	"math/big"
	"time"

	"taskto.ai/taskto/internal/usage"
)

type Spend struct {
	Currency      string
	Cost          *big.Int
	PricedTurns   int64
	UnpricedTurns int64
}

func CostScale() int { return costScale }

func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (s *Service) WorkspacePaidMonth(ctx context.Context, q querier, workspace, user int64, month time.Time) (Spend, error) {
	first := MonthStart(month)
	last := first.AddDate(0, 1, -1)
	versions, code, err := schedule(ctx, q, workspace, first.Format(dayFormat), last.Format(dayFormat))
	if err != nil {
		return Spend{}, err
	}
	defaults := s.defaults.appliesTo(code)
	out := Spend{Currency: code, Cost: new(big.Int)}
	if code == "" && defaults != nil {
		out.Currency = s.defaults.public.Currency
	}
	err = usage.EachWorkspacePaid(ctx, q, workspace, user, first, last, func(r usage.Row) error {
		cost, _, _ := priceRow(r, versions, defaults)
		if cost == nil {
			out.UnpricedTurns += r.Turns
			return nil
		}
		out.Cost.Add(out.Cost, cost)
		out.PricedTurns += r.Turns
		return nil
	})
	return out, err
}

func (s *Service) TurnBound(ctx context.Context, q querier, workspace int64, day time.Time, engine, model string, input, output int64) (*big.Int, bool, error) {
	text := day.UTC().Format(dayFormat)
	versions, code, err := schedule(ctx, q, workspace, text, text)
	if err != nil {
		return nil, false, err
	}
	entries := s.defaults.appliesTo(code)
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].effective <= text {
			entries = versions[i].entries
			break
		}
	}
	if isConcreteModel(model) {
		bound, priced := boundOf(entries[[2]string{engine, model}], input, output)
		return bound, priced, nil
	}
	var highest *big.Int
	for key, entry := range entries {
		if key[0] != engine {
			continue
		}
		if bound, priced := boundOf(entry, input, output); priced && (highest == nil || bound.Cmp(highest) > 0) {
			highest = bound
		}
	}
	return highest, highest != nil, nil
}

func isConcreteModel(model string) bool { return model != "" && model != "default" }

func boundOf(entry micro, input, output int64) (*big.Int, bool) {
	if entry.input == nil || entry.output == nil {
		return nil, false
	}
	bound := new(big.Int).Mul(big.NewInt(input), big.NewInt(*entry.input))
	return bound.Add(bound, new(big.Int).Mul(big.NewInt(output), big.NewInt(*entry.output))), true
}

func (s *Service) WorkspacePaidAll(ctx context.Context, q querier, workspace int64, month time.Time) (map[int64]*Spend, string, error) {
	first := MonthStart(month)
	last := first.AddDate(0, 1, -1)
	versions, code, err := schedule(ctx, q, workspace, first.Format(dayFormat), last.Format(dayFormat))
	if err != nil {
		return nil, "", err
	}
	defaults := s.defaults.appliesTo(code)
	if code == "" && defaults != nil {
		code = s.defaults.public.Currency
	}
	out := map[int64]*Spend{}
	err = usage.EachInWorkspace(ctx, q, workspace, first, last, func(user *int64, r usage.Row) error {
		if user == nil || r.Funding == nil || !r.Funding.WorkspacePaid() {
			return nil
		}
		spend := out[*user]
		if spend == nil {
			spend = &Spend{Currency: code, Cost: new(big.Int)}
			out[*user] = spend
		}
		cost, _, _ := priceRow(r, versions, defaults)
		if cost == nil {
			spend.UnpricedTurns += r.Turns
			return nil
		}
		spend.Cost.Add(spend.Cost, cost)
		spend.PricedTurns += r.Turns
		return nil
	})
	return out, code, err
}
