package serversettings

import (
	"cmp"
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
)

const (
	UnitWorkspaces    = "workspaces"
	UnitPrivateSpaces = "private_spaces"
	UnitSpaces        = "spaces"
)

var errNoUsage = errors.New("serversettings: no usage source is set")

type Usage interface {
	Over(ctx context.Context, t quota.Thresholds) (quota.Overage, error)
}

type ResolvedSetting struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type OverCount struct {
	Setting string `json:"setting"`
	Unit    string `json:"unit"`
	Count   int    `json:"count"`
	Of      int    `json:"of"`
}

type Impact struct {
	Settings []ResolvedSetting `json:"settings" apitypes:"nonnull"`
	Over     []OverCount       `json:"over" apitypes:"nonnull"`
	Receipts []Receipt         `json:"receipts" apitypes:"nonnull"`
	Removals []Removal         `json:"removals" apitypes:"nonnull"`
}

func (s *Service) SetUsage(u Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage = u
}

func (s *Service) Impact(ctx context.Context, actor int64, changes []Change) (Impact, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Impact{}, err
	}
	p, err := s.plan(ctx, tx, actor, changes, false)
	_ = tx.Rollback()
	if err != nil {
		return Impact{}, err
	}
	out := Impact{Settings: []ResolvedSetting{}, Over: []OverCount{}, Receipts: []Receipt{}, Removals: []Removal{}}
	for _, c := range p.cuts {
		out.Receipts = append(out.Receipts, s.IssueReceipt(actor, c.rule.name, c.before, c.after, c.count))
		out.Removals = append(out.Removals, Removal{Setting: c.rule.name, Unit: c.rule.unit, Count: c.count})
	}
	for _, d := range p.named {
		value := effective(d, p.after.cfg)
		if d.Secret {
			value = StateNotSet
			if p.after.applied[d.Name] {
				value = StateSet
			}
		}
		out.Settings = append(out.Settings, ResolvedSetting{Name: d.Name, Value: value})
	}
	var t quota.Thresholds
	var asked []string
	for _, d := range p.named {
		field := thresholdField(&t, d.Name)
		if field == nil || !tighter(limitOf(p.before.cfg, d.Name), limitOf(p.after.cfg, d.Name)) {
			continue
		}
		*field = limitOf(p.after.cfg, d.Name)
		asked = append(asked, d.Name)
	}
	if len(asked) == 0 {
		return out, nil
	}
	s.mu.RLock()
	usage := s.usage
	s.mu.RUnlock()
	if usage == nil {
		return Impact{}, errNoUsage
	}
	o, err := usage.Over(ctx, t)
	if err != nil {
		return Impact{}, err
	}
	for _, name := range asked {
		out.Over = append(out.Over, overCount(name, o))
	}
	return out, nil
}

func thresholdField(t *quota.Thresholds, name string) *int64 {
	switch name {
	case "storage_quota_workspace":
		return &t.Workspace
	case "storage_quota_user":
		return &t.User
	case "kb_max_repo_size":
		return &t.Repo
	case "kb_max_unversioned_size":
		return &t.Unversioned
	}
	return nil
}

func overCount(name string, o quota.Overage) OverCount {
	switch name {
	case "storage_quota_workspace":
		return OverCount{Setting: name, Unit: UnitWorkspaces, Count: o.Workspaces, Of: o.WorkspacesOf}
	case "storage_quota_user":
		return OverCount{Setting: name, Unit: UnitPrivateSpaces, Count: o.PrivateSpaces, Of: o.PrivateSpacesOf}
	case "kb_max_repo_size":
		return OverCount{Setting: name, Unit: UnitSpaces, Count: o.RepoSpaces, Of: o.Spaces}
	}
	return OverCount{Setting: name, Unit: UnitSpaces, Count: o.UnversionedSpaces, Of: o.Spaces}
}

func limitOf(c config.Config, name string) int64 {
	switch name {
	case "kb_max_repo_size":
		return min(cmp.Or(c.KBMaxRepoSize, knowledge.DefaultMaxRepoSize), knowledge.MaxLimit)
	case "kb_max_unversioned_size":
		return min(cmp.Or(c.KBMaxUnversionedSize, knowledge.DefaultMaxUnversionedSize), knowledge.MaxLimit)
	}
	return sizeSetting(c, name)
}

func tighter(before, after int64) bool {
	return after > 0 && (before == 0 || after < before)
}
