package providers

import (
	"context"
	"strconv"
)

func (s *Service) Offers(ctx context.Context, provider, model string, user, workspace int64) (bool, error) {
	if !Usable(provider, user, workspace) {
		return false, nil
	}
	var choices []Choice
	if m := providerRe.FindStringSubmatch(provider); m == nil {
		if s.feed != nil {
			choices = s.feed.Instance()
		}
	} else {
		id, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			return false, err
		}
		o := owner{user: id}
		if m[1] == "ws" {
			o = owner{workspace: id}
		}
		recs, err := s.store.list(ctx, o)
		if err != nil {
			return false, err
		}
		listed, err := s.store.listedOf(ctx, o)
		if err != nil {
			return false, err
		}
		for _, rec := range recs {
			choices = append(choices, choiceOf(rec, listed[rec.ID]))
		}
	}
	for _, c := range choices {
		if c.Provider != provider {
			continue
		}
		if c.Has(model) {
			return true, nil
		}
	}
	return false, nil
}
