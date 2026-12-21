package adoption

import (
	"context"
	"database/sql"
	"time"
)

type Made struct {
	Total    Figure `json:"total"`
	ByAgent  Figure `json:"by_agent"`
	ByPerson Figure `json:"by_person"`
}

type MadeFigures struct {
	Apps  Made `json:"apps"`
	Cards Made `json:"cards"`
}

type Started struct {
	Total   Figure `json:"total"`
	Manual  Figure `json:"manual"`
	App     Figure `json:"app"`
	Routine Figure `json:"routine"`
}

type MadeGroup struct {
	Position int          `json:"position"`
	Status   Status       `json:"status"`
	Name     *string      `json:"name"`
	Figures  *MadeFigures `json:"figures"`
}

type MadeReport struct {
	From          string       `json:"from"`
	To            string       `json:"to"`
	MinGroup      int64        `json:"min_group"`
	Suppressed    bool         `json:"suppressed"`
	Workspace     *MadeFigures `json:"workspace"`
	Conversations *Started     `json:"conversations"`
	Groups        []MadeGroup  `json:"groups" apitypes:"nonnull"`
}

const (
	appsMade = `SELECT a.created_by, a.created_by_agent, COUNT(*) FROM apps a
		JOIN spaces s ON s.id = a.space_id AND s.kind = 'shared'
		WHERE s.workspace_id = ? AND a.created_at >= ? AND a.created_at < ?
		GROUP BY a.created_by, a.created_by_agent`
	cardsMade = `SELECT c.created_by, c.created_by_agent, COUNT(*) FROM cards c
		JOIN boards b ON b.id = c.board_id
		JOIN spaces s ON s.id = b.space_id AND s.kind = 'shared'
		WHERE s.workspace_id = ? AND c.created_at >= ? AND c.created_at < ?
		GROUP BY c.created_by, c.created_by_agent`
	conversationsStarted = `SELECT owner_id, COALESCE(origin_kind, 'manual'), COUNT(*) FROM conversations
		WHERE workspace_id = ? AND (origin_kind IS NULL OR origin_kind IN ('app', 'routine'))
		AND created_at >= ? AND created_at < ?
		GROUP BY owner_id, 2`
)

type counts struct {
	users map[int64]int64
}

func newCounts() *counts { return &counts{users: map[int64]int64{}} }

func (c *counts) add(user sql.NullInt64, n int64, isMember map[int64]bool) {
	if user.Valid && isMember[user.Int64] {
		c.users[user.Int64] = saturate(c.users[user.Int64], n)
	}
}

func (c *counts) makers(users []int64) int64 {
	var n int64
	for _, id := range users {
		if c.users[id] > 0 {
			n++
		}
	}
	return n
}

func (c *counts) sum(users []int64) int64 {
	var n int64
	for _, id := range users {
		n = saturate(n, c.users[id])
	}
	return n
}

func dayAfter(day string) string {
	t, err := time.Parse(dayFormat, day)
	if err != nil {
		return day
	}
	return t.AddDate(0, 0, 1).Format(dayFormat)
}

type madeCounts struct {
	total, agent, person *counts
}

func readMade(ctx context.Context, tx *sql.Tx, query string, workspace int64, from, to string, isMember map[int64]bool) (madeCounts, error) {
	out := madeCounts{total: newCounts(), agent: newCounts(), person: newCounts()}
	rows, err := tx.QueryContext(ctx, query, workspace, from, dayAfter(to))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var user sql.NullInt64
		var byAgent, n int64
		if err := rows.Scan(&user, &byAgent, &n); err != nil {
			return out, err
		}
		out.total.add(user, n, isMember)
		if byAgent == 1 {
			out.agent.add(user, n, isMember)
		} else {
			out.person.add(user, n, isMember)
		}
	}
	return out, rows.Err()
}

type startedCounts struct {
	total, manual, app, routine *counts
}

func readStarted(ctx context.Context, tx *sql.Tx, workspace int64, from, to string, isMember map[int64]bool) (startedCounts, error) {
	out := startedCounts{total: newCounts(), manual: newCounts(), app: newCounts(), routine: newCounts()}
	rows, err := tx.QueryContext(ctx, conversationsStarted, workspace, from, dayAfter(to))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner sql.NullInt64
		var origin string
		var n int64
		if err := rows.Scan(&owner, &origin, &n); err != nil {
			return out, err
		}
		out.total.add(owner, n, isMember)
		switch origin {
		case "app":
			out.app.add(owner, n, isMember)
		case "routine":
			out.routine.add(owner, n, isMember)
		default:
			out.manual.add(owner, n, isMember)
		}
	}
	return out, rows.Err()
}

func (s *Service) Created(ctx context.Context, workspace int64, from, to string, minGroup int64) (MadeReport, error) {
	if err := s.checkRange(from, to); err != nil {
		return MadeReport{}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return MadeReport{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return createdIn(ctx, tx, workspace, from, to, EffectiveMin(minGroup))
}

func createdIn(ctx context.Context, tx *sql.Tx, workspace int64, from, to string, limit int64) (MadeReport, error) {
	members, err := readMembers(ctx, tx, workspace)
	if err != nil {
		return MadeReport{}, err
	}
	report := MadeReport{From: from, To: to, MinGroup: limit, Groups: []MadeGroup{}}
	whole := int64(len(members))
	if !GroupShown(whole, limit) {
		report.Suppressed = true
		return report, nil
	}
	isMember := make(map[int64]bool, len(members))
	for _, id := range members {
		isMember[id] = true
	}
	apps, err := readMade(ctx, tx, appsMade, workspace, from, to, isMember)
	if err != nil {
		return MadeReport{}, err
	}
	cards, err := readMade(ctx, tx, cardsMade, workspace, from, to, isMember)
	if err != nil {
		return MadeReport{}, err
	}
	started, err := readStarted(ctx, tx, workspace, from, to, isMember)
	if err != nil {
		return MadeReport{}, err
	}
	groups, err := readGroups(ctx, tx, workspace)
	if err != nil {
		return MadeReport{}, err
	}
	appGates := gatesOf(apps, members, groups, limit)
	cardGates := gatesOf(cards, members, groups, limit)
	report.Workspace = &MadeFigures{
		Apps:  madeOf(apps, appGates.workspace, func(c *counts) int64 { return c.sum(members) }),
		Cards: madeOf(cards, cardGates.workspace, func(c *counts) int64 { return c.sum(members) }),
	}
	report.Conversations = startedOf(started, members, whole, limit)
	for i, g := range groups {
		if !GroupShown(int64(len(g.members)), limit) {
			report.Groups = append(report.Groups, MadeGroup{Position: i + 1, Status: StatusSuppressed})
			continue
		}
		own := g.members
		sum := func(c *counts) int64 { return c.sum(own) }
		name := g.name
		report.Groups = append(report.Groups, MadeGroup{
			Position: i + 1,
			Status:   StatusShown,
			Name:     &name,
			Figures: &MadeFigures{
				Apps:  madeOf(apps, appGates.groups[i], sum),
				Cards: madeOf(cards, cardGates.groups[i], sum),
			},
		})
	}
	return report, nil
}

type madeGates struct {
	workspace [3]bool
	groups    [][3]bool
}

func gatesOf(m madeCounts, members []int64, groups []directoryGroup, limit int64) madeGates {
	parts := [3]*counts{m.total, m.agent, m.person}
	out := madeGates{groups: make([][3]bool, len(groups))}
	lists := make([][]int64, len(groups))
	for i, g := range groups {
		lists[i] = g.members
	}
	for k, c := range parts {
		wsMakers := c.makers(members)
		wholeCount := int64(len(members))
		out.workspace[k] = SplitShown(wsMakers, wholeCount, limit)
		shown := make([]bool, len(groups))
		for i, g := range groups {
			own := int64(len(g.members))
			shown[i] = GroupShown(own, limit) && GroupAgentsShown(c.makers(g.members), own, wsMakers, wholeCount, limit)
		}
		for i := range groups {
			for j := range groups {
				if shown[i] && shown[j] && i != j && strictSubset(groups[j].members, groups[i].members) &&
					!SplitShown(c.makers(difference(groups[i].members, groups[j].members)), int64(len(groups[i].members)-len(groups[j].members)), limit) {
					shown[j] = false
				}
			}
		}
		if out.workspace[k] {
			makers := make(map[int64]bool, len(members))
			for _, id := range members {
				if c.users[id] > 0 {
					makers[id] = true
				}
			}
			GuardAtoms(Split, members, lists, shown, makers, limit)
		}
		for i := range groups {
			out.groups[i][k] = shown[i]
		}
	}
	return out
}

func difference(outer, inner []int64) []int64 {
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
	return rest
}

func madeOf(m madeCounts, ok [3]bool, value func(*counts) int64) Made {
	f := family(ok[:], []int64{value(m.total), value(m.agent), value(m.person)})
	return Made{Total: f[0], ByAgent: f[1], ByPerson: f[2]}
}

func startedOf(s startedCounts, members []int64, whole, limit int64) *Started {
	parts := []*counts{s.total, s.manual, s.app, s.routine}
	ok := make([]bool, len(parts))
	values := make([]int64, len(parts))
	for i, c := range parts {
		ok[i] = SplitShown(c.makers(members), whole, limit)
		values[i] = c.sum(members)
	}
	f := family(ok, values)
	return &Started{Total: f[0], Manual: f[1], App: f[2], Routine: f[3]}
}

func family(ok []bool, values []int64) []Figure {
	out := make([]Figure, len(ok))
	for i := range out {
		out[i] = hidden()
	}
	if !ok[0] {
		return out
	}
	out[0] = number(values[0])
	for _, part := range ok[1:] {
		if !part {
			return out
		}
	}
	for i := 1; i < len(ok); i++ {
		out[i] = number(values[i])
	}
	return out
}
