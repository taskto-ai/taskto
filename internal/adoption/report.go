package adoption

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	MaxRangeDays  = 92
	retentionDays = 400
	dayFormat     = "2006-01-02"
)

var ErrRange = errors.New("the dates must be days, the start not after the end, covering at most 92 days and none before the last 400")

type Figures struct {
	Members      Figure    `json:"members"`
	AgentUsers   Figure    `json:"agent_users"`
	Turns        Figure    `json:"turns"`
	InputTokens  Figure    `json:"input_tokens"`
	OutputTokens Figure    `json:"output_tokens"`
	Estimate     *Estimate `json:"estimate,omitempty"`
}

type Group struct {
	Position int      `json:"position"`
	Status   Status   `json:"status"`
	Name     *string  `json:"name"`
	Figures  *Figures `json:"figures"`
}

type Report struct {
	From       string   `json:"from"`
	To         string   `json:"to"`
	MinGroup   int64    `json:"min_group"`
	Suppressed bool     `json:"suppressed"`
	Workspace  *Figures `json:"workspace"`
	Groups     []Group  `json:"groups" apitypes:"nonnull"`
}

type Service struct {
	db  *sql.DB
	now func() time.Time
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) checkRange(from, to string) error {
	start, err := time.Parse(dayFormat, from)
	if err != nil {
		return ErrRange
	}
	end, err := time.Parse(dayFormat, to)
	if err != nil {
		return ErrRange
	}
	today := s.now().UTC().Truncate(24 * time.Hour)
	if start.After(end) || start.Before(today.AddDate(0, 0, -retentionDays)) || end.Sub(start) >= MaxRangeDays*24*time.Hour {
		return ErrRange
	}
	return nil
}

func (s *Service) Usage(ctx context.Context, workspace int64, from, to string, minGroup int64) (Report, error) {
	if err := s.checkRange(from, to); err != nil {
		return Report{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return usageIn(ctx, tx, workspace, from, to, EffectiveMin(minGroup))
}

func usageIn(ctx context.Context, tx *sql.Tx, workspace int64, from, to string, limit int64) (Report, error) {
	members, err := readMembers(ctx, tx, workspace)
	if err != nil {
		return Report{}, err
	}
	report := Report{From: from, To: to, MinGroup: limit, Groups: []Group{}}
	if !GroupShown(int64(len(members)), limit) {
		report.Suppressed = true
		return report, nil
	}
	settings, err := readSettings(ctx, tx, workspace)
	if err != nil {
		return Report{}, err
	}
	minutes := settings.MinutesPerTurn
	agents, err := readAgentUsers(ctx, tx, workspace, from, to)
	if err != nil {
		return Report{}, err
	}
	groups, err := readGroups(ctx, tx, workspace)
	if err != nil {
		return Report{}, err
	}
	whole := tallyOf(members, agents)
	report.Workspace = figures(whole, true, SplitShown(whole.agents, whole.members, limit), minutes)
	tallies := make([]tally, len(groups))
	agentsShown := make([]bool, len(groups))
	for i, g := range groups {
		tallies[i] = tallyOf(g.members, agents)
		agentsShown[i] = GroupShown(tallies[i].members, limit) &&
			GroupAgentsShown(tallies[i].agents, tallies[i].members, whole.agents, whole.members, limit)
	}
	for i := range groups {
		for j := range groups {
			if agentsShown[i] && agentsShown[j] && i != j && strictSubset(groups[j].members, groups[i].members) &&
				!SplitShown(differenceTally(groups[i].members, groups[j].members, agents).agents, int64(len(groups[i].members)-len(groups[j].members)), limit) {
				agentsShown[j] = false
			}
		}
	}
	membersShown := membersShownOf(groups, whole.members, limit)
	guardAtoms(members, groups, agents, whole, limit, membersShown, agentsShown)
	for i, g := range groups {
		report.Groups = append(report.Groups, groupOf(i+1, g, tallies[i], membersShown[i], agentsShown[i], limit, minutes))
	}
	return report, nil
}

func guardAtoms(members []int64, groups []directoryGroup, agents map[int64]*person, whole tally, limit int64, membersShown, agentsShown []bool) {
	lists := make([][]int64, len(groups))
	candidates := make([]bool, len(groups))
	for i, g := range groups {
		lists[i] = g.members
		candidates[i] = membersShown[i] && GroupShown(int64(len(g.members)), limit)
	}
	GuardAtoms(Counted, members, lists, candidates, nil, limit)
	copy(membersShown, candidates)
	if !SplitShown(whole.agents, whole.members, limit) {
		return
	}
	users := map[int64]bool{}
	for _, id := range members {
		if agents[id] != nil {
			users[id] = true
		}
	}
	GuardAtoms(Split, members, lists, agentsShown, users, limit)
}

func membersShownOf(groups []directoryGroup, workspaceMembers, limit int64) []bool {
	shown := make([]bool, len(groups))
	for i, g := range groups {
		shown[i] = !LeavesFew(workspaceMembers, int64(len(g.members)), limit)
	}
	for i := range groups {
		for j := range groups {
			if i != j && strictSubset(groups[j].members, groups[i].members) &&
				LeavesFew(int64(len(groups[i].members)), int64(len(groups[j].members)), limit) {
				shown[j] = false
			}
		}
	}
	return shown
}

func groupOf(position int, g directoryGroup, t tally, membersShown, agentsShown bool, limit int64, minutes *int64) Group {
	if !GroupShown(t.members, limit) {
		return Group{Position: position, Status: StatusSuppressed}
	}
	name := g.name
	return Group{Position: position, Status: StatusShown, Name: &name, Figures: figures(t, membersShown, agentsShown, minutes)}
}

func strictSubset(inner, outer []int64) bool {
	if len(inner) >= len(outer) {
		return false
	}
	in := make(map[int64]bool, len(outer))
	for _, id := range outer {
		in[id] = true
	}
	for _, id := range inner {
		if !in[id] {
			return false
		}
	}
	return true
}

func differenceTally(outer, inner []int64, agents map[int64]*person) tally {
	skip := make(map[int64]bool, len(inner))
	for _, id := range inner {
		skip[id] = true
	}
	var rest []int64
	for _, id := range outer {
		if !skip[id] {
			rest = append(rest, id)
		}
	}
	return tallyOf(rest, agents)
}

func figures(t tally, membersShown, agentsShown bool, minutes *int64) *Figures {
	return &Figures{
		Estimate:     estimateOf(agentsShown, t.turns, minutes),
		Members:      gated(membersShown, t.members),
		AgentUsers:   gated(agentsShown, t.agents),
		Turns:        gated(agentsShown, t.turns),
		InputTokens:  gatedTokens(agentsShown, t.input),
		OutputTokens: gatedTokens(agentsShown, t.output),
	}
}
