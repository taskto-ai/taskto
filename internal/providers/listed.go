package providers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	maxListed     = 2000
	listedMaxAge  = 24 * time.Hour
	refreshPeriod = time.Hour
)

type ListedModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int64  `json:"context_window,omitempty"`
	MaxTokens     int64  `json:"max_tokens,omitempty"`
	Images        bool   `json:"images,omitempty"`
}

type ModelList struct {
	Models    []ListedModel `json:"models" apitypes:"nonnull"`
	FetchedAt string        `json:"fetched_at,omitempty"`
}

type listedEntry struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	ContextLength float64 `json:"context_length"`
	ContextWindow float64 `json:"context_window"`
	TopProvider   *struct {
		MaxCompletionTokens float64 `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Architecture *struct {
		InputModalities []string `json:"input_modalities"`
	} `json:"architecture"`
}

func listedModels(data []json.RawMessage) []ListedModel {
	seen := map[string]bool{}
	out := []ListedModel{}
	for _, raw := range data {
		var e listedEntry
		if json.Unmarshal(raw, &e) != nil {
			e = listedEntry{}
			var id struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw, &id) != nil {
				continue
			}
			e.ID = id.ID
		}
		if e.ID == "" || jsLen(e.ID) > maxModelText || !printable(e.ID) || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		m := ListedModel{ID: e.ID, Name: strings.TrimSpace(e.Name), ContextWindow: count(max(e.ContextLength, e.ContextWindow))}
		if m.Name == "" || jsLen(m.Name) > maxModelText || !printable(m.Name) {
			m.Name = m.ID
		}
		if e.TopProvider != nil {
			m.MaxTokens = count(e.TopProvider.MaxCompletionTokens)
		}
		if e.Architecture != nil {
			m.Images = slices.Contains(e.Architecture.InputModalities, "image")
		}
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b ListedModel) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func capped(models []ListedModel) []ListedModel {
	if len(models) > maxListed {
		return models[:maxListed]
	}
	return models
}

func count(f float64) int64 {
	if f < 1 || f > maxSafeInt || f != float64(int64(f)) {
		return 0
	}
	return int64(f)
}

func (s *Store) listed(ctx context.Context, id int64) (ModelList, error) {
	var models string
	var at sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT models, fetched_at FROM provider_listed_models WHERE account_id = ?`, id).Scan(&models, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return ModelList{Models: []ListedModel{}}, nil
	}
	if err != nil {
		return ModelList{}, err
	}
	list := ModelList{FetchedAt: at.String}
	if err := json.Unmarshal([]byte(models), &list.Models); err != nil {
		return ModelList{}, err
	}
	if list.Models == nil {
		list.Models = []ListedModel{}
	}
	return list, nil
}

func (s *Store) allListed(ctx context.Context) (map[int64][]ListedModel, error) {
	return s.listedWhere(ctx, `SELECT account_id, models FROM provider_listed_models`)
}

func (s *Store) listedOf(ctx context.Context, o owner) (map[int64][]ListedModel, error) {
	return s.listedWhere(ctx, `SELECT l.account_id, l.models FROM provider_listed_models l
		JOIN provider_accounts a ON a.id = l.account_id WHERE `+ownerCond, o.args()...)
}

func (s *Store) listedWhere(ctx context.Context, query string, args ...any) (map[int64][]ListedModel, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]ListedModel{}
	for rows.Next() {
		var id int64
		var models string
		if err := rows.Scan(&id, &models); err != nil {
			return nil, err
		}
		var list []ListedModel
		if err := json.Unmarshal([]byte(models), &list); err != nil {
			return nil, err
		}
		out[id] = list
	}
	return out, rows.Err()
}

func (s *Store) saveListed(ctx context.Context, rec record, models []ListedModel) (ModelList, error) {
	body, err := json.Marshal(models)
	if err != nil {
		return ModelList{}, err
	}
	at := s.now().UTC().Format(timeFormat)
	res, err := s.db.ExecContext(ctx, `INSERT INTO provider_listed_models (account_id, models, fetched_at, tried_at)
		SELECT id, ?, ?, ? FROM provider_accounts WHERE id = ? AND base_url = ? AND api_key IS ? AND `+ownerCond+`
		ON CONFLICT (account_id) DO UPDATE SET models = excluded.models, fetched_at = excluded.fetched_at, tried_at = excluded.tried_at`,
		append([]any{string(body), at, at, rec.ID, rec.BaseURL, rec.sealed}, rec.owner.args()...)...)
	if err != nil {
		return ModelList{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return ModelList{}, errors.Join(err, errNotFound)
	}
	return ModelList{Models: models, FetchedAt: at}, nil
}

func (s *Store) triedListing(ctx context.Context, rec record) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO provider_listed_models (account_id, tried_at)
		SELECT id, ? FROM provider_accounts WHERE id = ? AND base_url = ? AND api_key IS ? AND `+ownerCond+`
		ON CONFLICT (account_id) DO UPDATE SET tried_at = excluded.tried_at`,
		append([]any{s.now().UTC().Format(timeFormat), rec.ID, rec.BaseURL, rec.sealed}, rec.owner.args()...)...)
	return err
}

func (s *Store) staleListed(ctx context.Context, before time.Time) ([]record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+columns+` FROM provider_accounts a
		WHERE NOT EXISTS (SELECT 1 FROM provider_listed_models l WHERE l.account_id = a.id AND l.tried_at >= ?)
		ORDER BY id`, before.UTC().Format(timeFormat))
	if err != nil {
		return nil, err
	}
	return collect(rows)
}

func withListed(models []Model, listed []ListedModel) []Model {
	out := append([]Model(nil), models...)
	have := make(map[string]bool, len(models))
	for _, m := range models {
		have[m.ID] = true
	}
	for _, m := range listed {
		if !have[m.ID] {
			out = append(out, Model{ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens, Images: m.Images})
		}
	}
	return out
}
