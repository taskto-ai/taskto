package adoption

import (
	"context"
	"database/sql"
	"math"

	"taskto.ai/taskto/internal/usage"
)

type person struct {
	turns  int64
	input  *int64
	output *int64
}

type directoryGroup struct {
	name    string
	members []int64
}

const currentMembers = `SELECT m.user_id FROM memberships m JOIN users u ON u.id = m.user_id AND u.disabled_at IS NULL WHERE m.workspace_id = ?`

func readMembers(ctx context.Context, tx *sql.Tx, workspace int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, currentMembers, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		members = append(members, id)
	}
	return members, rows.Err()
}

func readGroups(ctx context.Context, tx *sql.Tx, workspace int64) ([]directoryGroup, error) {
	rows, err := tx.QueryContext(ctx, `SELECT g.id, g.display_name, gm.user_id FROM scim_groups g
		LEFT JOIN scim_group_members gm ON gm.group_id = g.id AND gm.user_id IN (`+currentMembers+`)
		WHERE g.workspace_id = ? ORDER BY g.id`, workspace, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var groups []directoryGroup
	last := int64(-1)
	for rows.Next() {
		var id int64
		var name string
		var user sql.NullInt64
		if err := rows.Scan(&id, &name, &user); err != nil {
			return nil, err
		}
		if id != last {
			groups = append(groups, directoryGroup{name: name})
			last = id
		}
		if user.Valid {
			g := &groups[len(groups)-1]
			g.members = append(g.members, user.Int64)
		}
	}
	return groups, rows.Err()
}

func readAgentUsers(ctx context.Context, tx *sql.Tx, workspace int64, from, to string) (map[int64]*person, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.user_id, d.turns, d.input_tokens, d.output_tokens FROM agent_usage_daily d
		WHERE d.workspace_id = ? AND d.user_id IS NOT NULL AND d.day >= ? AND d.day <= ? AND d.source IN (?, ?)`,
		workspace, from, to, usage.SourceCLI, usage.SourceAgent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	people := map[int64]*person{}
	for rows.Next() {
		var user, turns int64
		var in, out sql.NullInt64
		if err := rows.Scan(&user, &turns, &in, &out); err != nil {
			return nil, err
		}
		p := people[user]
		if p == nil {
			p = &person{}
			people[user] = p
		}
		p.turns = saturate(p.turns, turns)
		p.input = addTokens(p.input, in)
		p.output = addTokens(p.output, out)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id, p := range people {
		if p.turns == 0 {
			delete(people, id)
		}
	}
	return people, nil
}

type tally struct {
	members int64
	agents  int64
	turns   int64
	input   *int64
	output  *int64
}

func tallyOf(users []int64, agents map[int64]*person) tally {
	t := tally{members: int64(len(users))}
	for _, id := range users {
		p := agents[id]
		if p == nil {
			continue
		}
		t.agents++
		t.turns = saturate(t.turns, p.turns)
		t.input = addCount(t.input, p.input)
		t.output = addCount(t.output, p.output)
	}
	return t
}

func saturate(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func addTokens(total *int64, n sql.NullInt64) *int64 {
	if !n.Valid {
		return total
	}
	return addCount(total, &n.Int64)
}

func addCount(total, n *int64) *int64 {
	if n == nil {
		return total
	}
	if total == nil {
		v := *n
		return &v
	}
	v := saturate(*total, *n)
	return &v
}
