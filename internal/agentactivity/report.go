package agentactivity

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/usage"
)

var ErrNotAdmin = apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")

var ErrNotMember = apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")

type ToolCount struct {
	Tool  string `json:"tool"`
	Calls int64  `json:"calls"`
}

type DenialCount struct {
	Rule  string `json:"rule"`
	Count int64  `json:"count"`
}

type ApprovalCount struct {
	Class       string `json:"class"`
	Asked       int64  `json:"asked"`
	Allowed     int64  `json:"allowed"`
	Denied      int64  `json:"denied"`
	Expired     int64  `json:"expired"`
	Unavailable int64  `json:"unavailable"`
	Busy        int64  `json:"busy"`
}

type CloudFileCount struct {
	Source   string `json:"source"`
	Listed   int64  `json:"listed"`
	Searched int64  `json:"searched"`
	Read     int64  `json:"read"`
	Sent     int64  `json:"sent"`
}

type Day struct {
	Day              string           `json:"day"`
	Turns            int64            `json:"turns"`
	InputTokens      *int64           `json:"input_tokens"`
	OutputTokens     *int64           `json:"output_tokens"`
	CacheReadTokens  *int64           `json:"cache_read_tokens"`
	CacheWriteTokens *int64           `json:"cache_write_tokens"`
	Engines          []string         `json:"engines" apitypes:"nonnull"`
	Tools            []ToolCount      `json:"tools" apitypes:"nonnull"`
	Denials          []DenialCount    `json:"denials" apitypes:"nonnull"`
	Approvals        []ApprovalCount  `json:"approvals" apitypes:"nonnull"`
	CloudFiles       []CloudFileCount `json:"cloud_files" apitypes:"nonnull"`
}

type RoutineState struct {
	Active           int64 `json:"active"`
	Paused           int64 `json:"paused"`
	PausedByCalls    int64 `json:"paused_by_calls"`
	PausedByFailures int64 `json:"paused_by_failures"`
	PausedByAdmin    int64 `json:"paused_by_admin"`
}

type Member struct {
	ID               int64        `json:"id"`
	Name             string       `json:"name"`
	Routines         RoutineState `json:"routines"`
	PendingApprovals int64        `json:"pending_approvals"`
	Days             []Day        `json:"days" apitypes:"nonnull"`
}

type WorkspaceBucket struct {
	Days []Day `json:"days" apitypes:"nonnull"`
}

type Totals struct {
	Routines         RoutineState `json:"routines"`
	PendingApprovals int64        `json:"pending_approvals"`
	Days             []Day        `json:"days" apitypes:"nonnull"`
}

type Report struct {
	From            string          `json:"from"`
	To              string          `json:"to"`
	DenialsRecorded bool            `json:"denials_recorded"`
	ByName          bool            `json:"by_name"`
	Members         []Member        `json:"members" apitypes:"nonnull"`
	Workspace       WorkspaceBucket `json:"workspace"`
	Totals          Totals          `json:"totals"`
}

type Mine struct {
	From            string `json:"from"`
	To              string `json:"to"`
	DenialsRecorded bool   `json:"denials_recorded"`
	ByName          bool   `json:"by_name"`
	Member          Member `json:"member"`
}

const everyone int64 = -1

type dayBuild struct {
	Day
	engines   map[string]bool
	tools     map[string]int64
	denials   map[string]int64
	approvals map[string]*ApprovalCount
	files     map[string]*CloudFileCount
}

func (d *dayBuild) file(source string) *CloudFileCount {
	f := d.files[source]
	if f == nil {
		f = &CloudFileCount{Source: source}
		d.files[source] = f
	}
	return f
}

func (d *dayBuild) approval(class string) *ApprovalCount {
	a := d.approvals[class]
	if a == nil {
		a = &ApprovalCount{Class: class}
		d.approvals[class] = a
	}
	return a
}

type dayKey struct {
	user int64
	day  string
}

type builder struct {
	days map[dayKey]*dayBuild
}

func (b *builder) day(user int64, day string) *dayBuild {
	k := dayKey{user, day}
	d := b.days[k]
	if d == nil {
		d = &dayBuild{Day: Day{Day: day}, engines: map[string]bool{}, tools: map[string]int64{}, denials: map[string]int64{}, approvals: map[string]*ApprovalCount{}, files: map[string]*CloudFileCount{}}
		b.days[k] = d
	}
	return d
}

func (s *Service) View(ctx context.Context, workspace, admin int64, from, to string) (Report, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback() }()
	byName, err := readByName(ctx, tx, workspace)
	if err != nil {
		return Report{}, err
	}
	report, err := s.read(ctx, tx, workspace, admin, from, to, byName)
	if err != nil {
		return Report{}, err
	}
	days, err := daysBetween(from, to)
	if err != nil {
		return Report{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: admin, Action: audit.AgentActivityViewed,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{"days": days},
	}); err != nil {
		return Report{}, err
	}
	if err := tx.Commit(); err != nil {
		return Report{}, err
	}
	return report, nil
}

func daysBetween(from, to string) (int, error) {
	start, err := time.Parse(dayFormat, from)
	if err != nil {
		return 0, err
	}
	end, err := time.Parse(dayFormat, to)
	if err != nil {
		return 0, err
	}
	return int(end.Sub(start)/(24*time.Hour)) + 1, nil
}

func (s *Service) read(ctx context.Context, tx *sql.Tx, workspace, admin int64, from, to string, byName bool) (Report, error) {
	if err := requireAdmin(ctx, tx, workspace, admin); err != nil {
		return Report{}, err
	}
	members := map[int64]*Member{}
	if byName {
		var err error
		if members, err = readMembers(ctx, tx, workspace, everyone); err != nil {
			return Report{}, err
		}
	}
	return s.figures(ctx, tx, members, workspace, everyone, from, to, byName)
}

func (s *Service) Mine(ctx context.Context, workspace, user int64, from, to string) (Mine, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Mine{}, err
	}
	defer func() { _ = tx.Rollback() }()
	byName, err := readByName(ctx, tx, workspace)
	if err != nil {
		return Mine{}, err
	}
	members, err := readMembers(ctx, tx, workspace, user)
	if err != nil {
		return Mine{}, err
	}
	if members[user] == nil {
		return Mine{}, ErrNotMember
	}
	report, err := s.figures(ctx, tx, members, workspace, user, from, to, byName)
	if err != nil {
		return Mine{}, err
	}
	return Mine{From: from, To: to, DenialsRecorded: report.DenialsRecorded, ByName: byName, Member: report.Members[0]}, nil
}

func (s *Service) figures(ctx context.Context, tx *sql.Tx, members map[int64]*Member, workspace, only int64, from, to string, byName bool) (Report, error) {
	b := &builder{days: map[dayKey]*dayBuild{}}
	if err := readUsage(ctx, tx, b, workspace, only, from, to); err != nil {
		return Report{}, err
	}
	if err := readCounters(ctx, tx, b, workspace, only, from, to); err != nil {
		return Report{}, err
	}
	var totals Totals
	if err := readRoutines(ctx, tx, members, &totals.Routines, workspace, only); err != nil {
		return Report{}, err
	}
	if err := readPending(ctx, tx, members, &totals, workspace, only, s.now().UnixMilli()); err != nil {
		return Report{}, err
	}
	report := assemble(b, members, from, to)
	report.ByName = byName
	report.Totals.Routines, report.Totals.PendingApprovals = totals.Routines, totals.PendingApprovals
	return report, nil
}

func inDays(query string, workspace, only int64, from, to string) (string, []any) {
	query += ` WHERE workspace_id = ? AND day >= ? AND day <= ?`
	args := []any{workspace, from, to}
	if only == everyone {
		return query, args
	}
	return query + ` AND user_id = ?`, append(args, only)
}

func readUsage(ctx context.Context, tx *sql.Tx, b *builder, workspace, only int64, from, to string) error {
	query, args := inDays(`SELECT ifnull(user_id, 0), day, source, engine, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns
		FROM agent_usage_daily`, workspace, only, from, to)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var user, turns int64
		var day, source, engine, funding string
		var in, out, read, write sql.NullInt64
		if err := rows.Scan(&user, &day, &source, &engine, &funding, &in, &out, &read, &write, &turns); err != nil {
			return err
		}
		for _, d := range []*dayBuild{b.day(user, day), b.day(everyone, day)} {
			d.engines[engineLabel(source, engine, usage.Funding(funding))] = true
			d.Turns = saturate(d.Turns, turns)
			d.InputTokens = addTokens(d.InputTokens, in)
			d.OutputTokens = addTokens(d.OutputTokens, out)
			d.CacheReadTokens = addTokens(d.CacheReadTokens, read)
			d.CacheWriteTokens = addTokens(d.CacheWriteTokens, write)
		}
	}
	return rows.Err()
}

func readCounters(ctx context.Context, tx *sql.Tx, b *builder, workspace, only int64, from, to string) error {
	query, args := inDays(`SELECT user_id, day, kind, name, count FROM agent_activity_daily`, workspace, only, from, to)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var user, count int64
		var day, kind, name string
		if err := rows.Scan(&user, &day, &kind, &name, &count); err != nil {
			return err
		}
		b.day(user, day).count(kind, name, count)
		b.day(everyone, day).count(kind, name, count)
	}
	return rows.Err()
}

func (d *dayBuild) count(kind, name string, n int64) {
	switch kind {
	case kindTool:
		d.tools[name] = saturate(d.tools[name], n)
	case kindDenial:
		d.denials[name] = saturate(d.denials[name], n)
	case kindApprovalAsked:
		a := d.approval(name)
		a.Asked = saturate(a.Asked, n)
	case kindApprovalAllowed:
		a := d.approval(name)
		a.Allowed = saturate(a.Allowed, n)
	case kindApprovalDenied:
		a := d.approval(name)
		a.Denied = saturate(a.Denied, n)
	case kindApprovalExpired:
		a := d.approval(name)
		a.Expired = saturate(a.Expired, n)
	case kindApprovalUnavailable:
		a := d.approval(name)
		a.Unavailable = saturate(a.Unavailable, n)
	case kindApprovalBusy:
		a := d.approval(name)
		a.Busy = saturate(a.Busy, n)
	case kindFilePrefix + "list":
		f := d.file(name)
		f.Listed = saturate(f.Listed, n)
	case kindFilePrefix + "search":
		f := d.file(name)
		f.Searched = saturate(f.Searched, n)
	case kindFilePrefix + "read":
		f := d.file(name)
		f.Read = saturate(f.Read, n)
	case kindFilePrefix + "send":
		f := d.file(name)
		f.Sent = saturate(f.Sent, n)
	}
}

func readMembers(ctx context.Context, tx *sql.Tx, workspace, only int64) (map[int64]*Member, error) {
	rows, err := tx.QueryContext(ctx, `SELECT u.id, u.name FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND (? = -1 OR m.user_id = ?)`, workspace, only, only)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := map[int64]*Member{}
	for rows.Next() {
		m := &Member{Days: []Day{}}
		if err := rows.Scan(&m.ID, &m.Name); err != nil {
			return nil, err
		}
		members[m.ID] = m
	}
	return members, rows.Err()
}

func readRoutines(ctx context.Context, tx *sql.Tx, members map[int64]*Member, total *RoutineState, workspace, only int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT owner_id, paused_at IS NOT NULL, paused_reason, count(*) FROM routines
		WHERE workspace_id = ? AND (? = -1 OR owner_id = ?) GROUP BY owner_id, paused_at IS NOT NULL, paused_reason`, workspace, only, only)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, n int64
		var paused bool
		var reason string
		if err := rows.Scan(&owner, &paused, &reason, &n); err != nil {
			return err
		}
		total.add(paused, reason, n)
		if m := members[owner]; m != nil {
			m.Routines.add(paused, reason, n)
		}
	}
	return rows.Err()
}

func (r *RoutineState) add(paused bool, reason string, n int64) {
	if !paused {
		r.Active += n
		return
	}
	r.Paused += n
	switch reason {
	case "calls":
		r.PausedByCalls += n
	case "failures":
		r.PausedByFailures += n
	case "admin":
		r.PausedByAdmin += n
	}
}

func readPending(ctx context.Context, tx *sql.Tx, members map[int64]*Member, total *Totals, workspace, only, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT user_id, count(*) FROM agent_tool_approvals
		WHERE workspace_id = ? AND state = 'pending' AND expires_at > ? AND (? = -1 OR user_id = ?) GROUP BY user_id`, workspace, now, only, only)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var user, n int64
		if err := rows.Scan(&user, &n); err != nil {
			return err
		}
		total.PendingApprovals += n
		if m := members[user]; m != nil {
			m.PendingApprovals = n
		}
	}
	return rows.Err()
}

func assemble(b *builder, members map[int64]*Member, from, to string) Report {
	report := Report{From: from, To: to, DenialsRecorded: true, Members: []Member{}, Workspace: WorkspaceBucket{Days: []Day{}}, Totals: Totals{Days: []Day{}}}
	keys := make([]dayKey, 0, len(b.days))
	for k := range b.days {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y dayKey) int { return strings.Compare(x.day, y.day) })
	for _, k := range keys {
		d := b.days[k].finish()
		if k.user == everyone {
			report.Totals.Days = append(report.Totals.Days, d)
			continue
		}
		if k.user == 0 {
			report.Workspace.Days = append(report.Workspace.Days, d)
			continue
		}
		if m := members[k.user]; m != nil {
			m.Days = append(m.Days, d)
		}
	}
	for _, m := range members {
		report.Members = append(report.Members, *m)
	}
	slices.SortFunc(report.Members, func(x, y Member) int {
		if c := strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name)); c != 0 {
			return c
		}
		return int(x.ID - y.ID)
	})
	return report
}

func (d *dayBuild) finish() Day {
	out := d.Day
	out.Engines = make([]string, 0, len(d.engines))
	for e := range d.engines {
		out.Engines = append(out.Engines, e)
	}
	slices.Sort(out.Engines)
	out.Tools = make([]ToolCount, 0, len(d.tools))
	for name, n := range d.tools {
		out.Tools = append(out.Tools, ToolCount{Tool: name, Calls: n})
	}
	slices.SortFunc(out.Tools, func(x, y ToolCount) int { return strings.Compare(x.Tool, y.Tool) })
	out.Denials = make([]DenialCount, 0, len(d.denials))
	for name, n := range d.denials {
		out.Denials = append(out.Denials, DenialCount{Rule: name, Count: n})
	}
	slices.SortFunc(out.Denials, func(x, y DenialCount) int { return strings.Compare(x.Rule, y.Rule) })
	out.Approvals = make([]ApprovalCount, 0, len(d.approvals))
	for _, a := range d.approvals {
		out.Approvals = append(out.Approvals, *a)
	}
	slices.SortFunc(out.Approvals, func(x, y ApprovalCount) int { return strings.Compare(x.Class, y.Class) })
	out.CloudFiles = make([]CloudFileCount, 0, len(d.files))
	for _, f := range d.files {
		out.CloudFiles = append(out.CloudFiles, *f)
	}
	slices.SortFunc(out.CloudFiles, func(x, y CloudFileCount) int { return strings.Compare(x.Source, y.Source) })
	return out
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
	if total == nil {
		v := n.Int64
		return &v
	}
	v := saturate(*total, n.Int64)
	return &v
}
