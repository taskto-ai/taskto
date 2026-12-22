package removals

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"taskto.ai/taskto/internal/audit"
)

type Outcome int

const (
	Applied Outcome = iota + 1
	Unchanged
	Skipped
)

type Accounts interface {
	ReplayMemberRemovalTx(ctx context.Context, tx *sql.Tx, workspace, user, generation int64) (found, changed bool, err error)
	ReplayDisableTx(ctx context.Context, tx *sql.Tx, user int64) (found, changed bool, err error)
	ReplayDeletionTx(ctx context.Context, tx *sql.Tx, user int64, requested time.Time, purged bool) (found, changed bool, err error)
}

type Spaces interface {
	ReplaySpaceRemovalTx(ctx context.Context, tx *sql.Tx, workspace, space, generation, user int64) (found, changed bool, err error)
}

func outcomeOf(found, changed bool, err error) (Outcome, error) {
	switch {
	case err != nil:
		return 0, err
	case !found:
		return Skipped, nil
	case !changed:
		return Unchanged, nil
	}
	return Applied, nil
}

type Deletions interface {
	DelayDeletionsTx(ctx context.Context, tx *sql.Tx) ([]int64, error)
}

type Appliers struct {
	Accounts Accounts
	Spaces   Spaces
	Delay    Deletions
}

type Result struct {
	Records          int     `json:"records"`
	After            int     `json:"after_snapshot"`
	Applied          int     `json:"applied"`
	Unchanged        int     `json:"unchanged"`
	Skipped          int     `json:"skipped"`
	Reversed         int     `json:"reversed"`
	LeftWithoutAdmin int     `json:"left_without_admin"`
	Delayed          int     `json:"deletions_delayed"`
	NoAdmin          []int64 `json:"-"`
	Short            bool
	Behind           bool
}

const WarningNoAdmin = "removals_left_no_admin"

type tally struct {
	membersRemoved      int64
	spaceMembersRemoved int64
	accountsDisabled    int64
	deletionsRequested  int64
	deletionsDelayed    int64
}

func (t *tally) add(k Kind) {
	switch k {
	case MemberRemoved:
		t.membersRemoved++
	case SpaceMemberRemoved:
		t.spaceMembersRemoved++
	case AccountDisabled:
		t.accountsDisabled++
	case AccountDeletionRequested, AccountPurged:
		t.deletionsRequested++
	}
}

func Replay(ctx context.Context, sqlDB *sql.DB, c Contents, a Appliers, acceptShort bool) (Result, error) {
	res := Result{Records: len(c.Records)}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()
	installation, err := Installation(ctx, tx)
	if err != nil {
		return res, err
	}
	if installation != c.Installation {
		return res, problem(ProblemOtherInstallation, errors.New("the removals log belongs to another installation"))
	}
	counter, err := Counter(ctx, tx)
	if err != nil {
		return res, err
	}
	if c.Since > counter && !acceptShort {
		return res, problem(ProblemTooShort, errors.New("the removals log no longer holds every removal made after this backup"))
	}
	reached, err := reaches(ctx, tx, c, counter)
	if err != nil {
		return res, err
	}
	if res, err = apply(ctx, tx, c, counter, a); err != nil {
		return res, err
	}
	res.Short, res.Behind = c.Since > counter, !reached
	return res, tx.Commit()
}

func apply(ctx context.Context, tx *sql.Tx, c Contents, counter int64, a Appliers) (Result, error) {
	res := Result{Records: len(c.Records)}
	byWorkspace := map[int64]*tally{}
	count := func(ws int64, k Kind) {
		if byWorkspace[ws] == nil {
			byWorkspace[ws] = &tally{}
		}
		byWorkspace[ws].add(k)
	}
	after := c.After(counter)
	reversedAt := lastReversals(after)
	withAdmin, err := workspacesWithAdmin(ctx, tx)
	if err != nil {
		return res, err
	}
	for _, r := range after {
		res.After++
		if r.Kind.reversal() {
			res.Unchanged++
			continue
		}
		if undo, ok := reversalOf[r.Kind]; ok && reversedAt[userKind{r.User, undo}] > r.Seq {
			res.Reversed++
			continue
		}
		workspaces := []int64{r.Workspace}
		if r.Workspace == 0 {
			var err error
			if workspaces, err = memberOf(ctx, tx, r.User); err != nil {
				return res, err
			}
		}
		outcome, err := applyOne(ctx, tx, r, a)
		if err != nil {
			return res, err
		}
		switch outcome {
		case Applied:
			res.Applied++
			for _, ws := range workspaces {
				count(ws, r.Kind)
			}
		case Unchanged:
			res.Unchanged++
		default:
			res.Skipped++
		}
	}
	if a.Delay != nil {
		delayed, err := delayDeletions(ctx, tx, a.Delay, func(ws int64) {
			if byWorkspace[ws] == nil {
				byWorkspace[ws] = &tally{}
			}
			byWorkspace[ws].deletionsDelayed++
		})
		if err != nil {
			return res, err
		}
		res.Delayed = delayed
	}
	stillWithAdmin, err := workspacesWithAdmin(ctx, tx)
	if err != nil {
		return res, err
	}
	for ws := range withAdmin {
		if !stillWithAdmin[ws] {
			res.NoAdmin = append(res.NoAdmin, ws)
		}
	}
	slices.Sort(res.NoAdmin)
	res.LeftWithoutAdmin = len(res.NoAdmin)
	if _, err := tx.ExecContext(ctx, `DELETE FROM removals_outbox WHERE id > ?`, counter); err != nil {
		return res, err
	}
	if err := setCounter(ctx, tx, max(counter, c.Last())); err != nil {
		return res, err
	}
	ids := make([]int64, 0, len(byWorkspace))
	for ws := range byWorkspace {
		ids = append(ids, ws)
	}
	slices.Sort(ids)
	for _, ws := range ids {
		t := byWorkspace[ws]
		if err := recordIn(ctx, tx, ws, audit.Event{Action: audit.RemovalsReplayed, Details: audit.Details{
			"members_removed": t.membersRemoved, "space_members_removed": t.spaceMembersRemoved,
			"accounts_disabled": t.accountsDisabled, "deletions_requested": t.deletionsRequested,
			"deletions_delayed": t.deletionsDelayed,
		}}); err != nil {
			return res, err
		}
	}
	return res, nil
}

func applyOne(ctx context.Context, tx *sql.Tx, r Record, a Appliers) (Outcome, error) {
	switch r.Kind {
	case MemberRemoved:
		return outcomeOf(a.Accounts.ReplayMemberRemovalTx(ctx, tx, r.Workspace, r.User, r.Generation))
	case AccountDisabled:
		return outcomeOf(a.Accounts.ReplayDisableTx(ctx, tx, r.User))
	case AccountDeletionRequested:
		return outcomeOf(a.Accounts.ReplayDeletionTx(ctx, tx, r.User, r.Time(), false))
	case AccountPurged:
		return outcomeOf(a.Accounts.ReplayDeletionTx(ctx, tx, r.User, r.Time(), true))
	case SpaceMemberRemoved:
		return outcomeOf(a.Spaces.ReplaySpaceRemovalTx(ctx, tx, r.Workspace, r.Target, r.Generation, r.User))
	}
	return Skipped, nil
}

type userKind struct {
	user int64
	kind Kind
}

func lastReversals(recs []Record) map[userKind]int64 {
	out := map[userKind]int64{}
	for _, r := range recs {
		if r.Kind.reversal() {
			k := userKind{r.User, r.Kind}
			out[k] = max(out[k], r.Seq)
		}
	}
	return out
}

func workspacesWithAdmin(ctx context.Context, tx *sql.Tx) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT m.workspace_id FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.role = 'admin' AND u.disabled_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func delayDeletions(ctx context.Context, tx *sql.Tx, d Deletions, count func(ws int64)) (int, error) {
	users, err := d.DelayDeletionsTx(ctx, tx)
	if err != nil {
		return 0, err
	}
	for _, user := range users {
		workspaces, err := memberOf(ctx, tx, user)
		if err != nil {
			return 0, err
		}
		if len(workspaces) == 0 {
			var setup sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces ORDER BY is_setup DESC, id LIMIT 1`).Scan(&setup); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return 0, err
			}
			if setup.Valid {
				workspaces = []int64{setup.Int64}
			}
		}
		for _, ws := range workspaces {
			count(ws)
		}
	}
	return len(users), nil
}

func memberOf(ctx context.Context, tx *sql.Tx, user int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT workspace_id FROM memberships WHERE user_id = ? ORDER BY workspace_id`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func setCounter(ctx context.Context, tx *sql.Tx, seq int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE sqlite_sequence SET seq = ? WHERE name = 'removals_outbox'`, seq)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	if seq == 0 {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) VALUES ('removals_outbox', ?)`, seq)
	return err
}

func recordIn(ctx context.Context, tx *sql.Tx, workspace int64, e audit.Event) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspaces WHERE id = ?)`, workspace).Scan(&exists); err != nil || !exists {
		return err
	}
	e.Workspace, e.TargetType, e.Target = workspace, audit.TargetWorkspace, workspace
	return audit.Record(ctx, tx, e)
}

func RecordWithoutLog(ctx context.Context, sqlDB *sql.DB, p Problem, d Deletions) (int, error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	delayedIn := map[int64]int64{}
	delayed := 0
	if d != nil {
		if delayed, err = delayDeletions(ctx, tx, d, func(ws int64) { delayedIn[ws]++ }); err != nil {
			return 0, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM workspaces ORDER BY id`)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for _, ws := range ids {
		details := audit.Details{"reason": string(p)}
		if d != nil {
			details["deletions_delayed"] = delayedIn[ws]
		}
		if err := recordIn(ctx, tx, ws, audit.Event{Action: audit.RestoreWithoutRemovalsLog, Details: details}); err != nil {
			return 0, err
		}
	}
	return delayed, tx.Commit()
}
