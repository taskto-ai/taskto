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
	out := Spend{Currency: code, Cost: new(big.Int)}
	err = usage.EachWorkspacePaid(ctx, q, workspace, user, first, last, func(r usage.Row) error {
		cost, _ := priceRow(r, versions)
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
	day = day.UTC()
	versions, _, err := schedule(ctx, q, workspace, day.Format(dayFormat), day.Format(dayFormat))
	if err != nil {
		return nil, false, err
	}
	for i := len(versions) - 1; i >= 0; i-- {
		if versions[i].effective > day.Format(dayFormat) {
			continue
		}
		entry, found := versions[i].entries[[2]string{engine, model}]
		if !found || entry.input == nil || entry.output == nil {
			return nil, false, nil
		}
		bound := new(big.Int).Mul(big.NewInt(input), big.NewInt(*entry.input))
		bound.Add(bound, new(big.Int).Mul(big.NewInt(output), big.NewInt(*entry.output)))
		return bound, true, nil
	}
	return nil, false, nil
}

func (s *Service) WorkspacePaidAll(ctx context.Context, q querier, workspace int64, month time.Time) (map[int64]*Spend, string, error) {
	first := MonthStart(month)
	last := first.AddDate(0, 1, -1)
	versions, code, err := schedule(ctx, q, workspace, first.Format(dayFormat), last.Format(dayFormat))
	if err != nil {
		return nil, "", err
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
		cost, _ := priceRow(r, versions)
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
