package adoption

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/audit"
)

const (
	DefaultRangeDays = 30
	RetentionDays    = retentionDays
)

var errGroupsDiffer = errors.New("the two readers listed different groups in one snapshot")

type RangeInput struct {
	From *string `json:"from"`
	To   *string `json:"to"`
}

type OverviewFigures struct {
	Usage         Figures     `json:"usage"`
	Created       MadeFigures `json:"created"`
	Conversations Started     `json:"conversations"`
}

type OverviewGroup struct {
	Position int          `json:"position"`
	Status   Status       `json:"status"`
	Name     *string      `json:"name"`
	Usage    *Figures     `json:"usage"`
	Created  *MadeFigures `json:"created"`
}

type Overview struct {
	From       string           `json:"from"`
	To         string           `json:"to"`
	MinGroup   int64            `json:"min_group"`
	Suppressed bool             `json:"suppressed"`
	Workspace  *OverviewFigures `json:"workspace"`
	Groups     []OverviewGroup  `json:"groups" apitypes:"nonnull"`
}

func (s *Service) rangeOf(in RangeInput) (string, string) {
	today := s.now().UTC().Truncate(24 * time.Hour)
	to := today.Format(dayFormat)
	if in.To != nil {
		to = *in.To
	}
	if in.From != nil {
		return *in.From, to
	}
	end, err := time.Parse(dayFormat, to)
	if err != nil {
		return "", to
	}
	return end.AddDate(0, 0, 1-DefaultRangeDays).Format(dayFormat), to
}

func (s *Service) View(ctx context.Context, workspace, actor int64, in RangeInput) (Overview, error) {
	from, to := s.rangeOf(in)
	if err := s.checkRange(from, to); err != nil {
		return Overview{}, err
	}
	out, err := s.readOverview(ctx, workspace, actor, from, to)
	if err != nil {
		return Overview{}, err
	}
	if err := s.recordView(ctx, workspace, actor, from, to); err != nil {
		return Overview{}, err
	}
	return out, nil
}

func (s *Service) readOverview(ctx context.Context, workspace, actor int64, from, to string) (Overview, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Overview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return overviewIn(ctx, tx, workspace, actor, from, to)
}

func overviewIn(ctx context.Context, tx *sql.Tx, workspace, actor int64, from, to string) (Overview, error) {
	if err := stillAdmin(ctx, tx, workspace, actor); err != nil {
		return Overview{}, err
	}
	settings, err := readSettings(ctx, tx, workspace)
	if err != nil {
		return Overview{}, err
	}
	limit := EffectiveMin(settings.MinGroupSize)
	usage, err := usageIn(ctx, tx, workspace, from, to, limit)
	if err != nil {
		return Overview{}, err
	}
	made, err := createdIn(ctx, tx, workspace, from, to, limit)
	if err != nil {
		return Overview{}, err
	}
	return join(usage, made)
}

func join(usage Report, made MadeReport) (Overview, error) {
	out := Overview{From: usage.From, To: usage.To, MinGroup: usage.MinGroup, Suppressed: usage.Suppressed, Groups: []OverviewGroup{}}
	if len(usage.Groups) != len(made.Groups) || usage.Suppressed != made.Suppressed || (usage.Workspace == nil) != (made.Workspace == nil || made.Conversations == nil) {
		return Overview{}, errGroupsDiffer
	}
	if usage.Workspace != nil {
		out.Workspace = &OverviewFigures{Usage: *usage.Workspace, Created: *made.Workspace, Conversations: *made.Conversations}
	}
	for i, g := range usage.Groups {
		m := made.Groups[i]
		if g.Position != m.Position || g.Status != m.Status {
			return Overview{}, errGroupsDiffer
		}
		out.Groups = append(out.Groups, OverviewGroup{Position: g.Position, Status: g.Status, Name: g.Name, Usage: g.Figures, Created: m.Figures})
	}
	return out, nil
}

func (s *Service) recordView(ctx context.Context, workspace, actor int64, from, to string) error {
	days, err := rangeDays(from, to)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := stillAdmin(ctx, tx, workspace, actor); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: actor, Action: audit.AdoptionReportViewed, TargetType: audit.TargetWorkspace, Target: workspace,
		Details: audit.Details{"days": days},
	}); err != nil {
		return err
	}
	return tx.Commit()
}
