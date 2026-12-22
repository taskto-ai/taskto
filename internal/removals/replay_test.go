package removals_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/removals"
)

type world struct {
	t        *testing.T
	ctx      context.Context
	dir      string
	logDir   string
	db       *sql.DB
	recorder *removals.Recorder
	ws       int64
	alice    int64
	bob      int64
	carol    int64
	dave     int64
	erin     int64
	space    int64
}

func appliers(sqlDB *sql.DB) removals.Appliers {
	return removals.Appliers{Accounts: auth.New(sqlDB, auth.Options{}), Spaces: access.New(sqlDB, nil)}
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, ctx: context.Background(), dir: t.TempDir(), logDir: filepath.Join(t.TempDir(), "removals")}
	w.recorder = removals.NewRecorder()
	sqlDB, err := db.OpenServer(w.ctx, filepath.Join(w.dir, db.FileName), nil, w.recorder.BeforeCommit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		_ = w.recorder.Close()
	})
	if _, err := dbtest.Migrate(w.ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	w.db = sqlDB
	w.ws = w.id(`INSERT INTO workspaces (name) VALUES ('Acme') RETURNING id`)
	for _, p := range []struct {
		id   *int64
		name string
		role string
	}{{&w.alice, "Alice", "admin"}, {&w.bob, "Bob", "admin"}, {&w.carol, "Carol", "member"}, {&w.dave, "Dave", "member"}, {&w.erin, "Erin", "member"}} {
		*p.id = w.id(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`, strings.ToLower(p.name)+"@example.com", p.name)
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, ?)`, w.ws, *p.id, p.role)
	}
	w.space = w.id(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Plans') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.space, w.dave)
	if _, err := w.recorder.Start(w.ctx, sqlDB, w.logDir, appliers(sqlDB)); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *world) id(q string, args ...any) int64 {
	w.t.Helper()
	var id int64
	if err := w.db.QueryRow(q, args...).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func inTx(sqlDB *sql.DB, q string, args ...any) error {
	tx, err := sqlDB.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(q, args...); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (w *world) remove(q string, args ...any) {
	w.t.Helper()
	if err := inTx(w.db, q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) purge(user int64) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, q := range []string{`DELETE FROM spaces WHERE owner_id = ?`, `DELETE FROM memberships WHERE user_id = ?`, `DELETE FROM users WHERE id = ?`} {
		if _, err := tx.Exec(q, user); err != nil {
			_ = tx.Rollback()
			w.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) snapshot() string {
	w.t.Helper()
	p := filepath.Join(w.t.TempDir(), db.FileName)
	w.exec(`VACUUM INTO ?`, p)
	return p
}

func openCopy(t *testing.T, p string) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

func scalar(t *testing.T, sqlDB *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := sqlDB.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *world) removeEveryone() {
	w.remove(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	w.remove(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.carol)
	w.remove(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.space, w.dave)
	w.remove(`INSERT INTO account_deletions (user_id, requested_at, purge_at, was_disabled) VALUES (?, '2026-12-01T00:00:00.000Z', '2026-12-15T00:00:00.000Z', 0)`, w.erin)
}

func read(t *testing.T, dir string) removals.Contents {
	t.Helper()
	c, err := removals.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEveryRemovalIsInTheLogWhenItCommitsAndTheOutboxIsEmpty(t *testing.T) {
	w := newWorld(t)
	w.removeEveryone()
	c := read(t, w.logDir)
	kinds := map[removals.Kind]int{}
	for _, r := range c.Records {
		kinds[r.Kind]++
	}
	want := map[removals.Kind]int{removals.MemberRemoved: 1, removals.AccountDisabled: 1, removals.SpaceMemberRemoved: 1, removals.AccountDeletionRequested: 1}
	for k, n := range want {
		if kinds[k] != n {
			t.Fatalf("records %+v, want %v", c.Records, want)
		}
	}
	if n := scalar(t, w.db, `SELECT count(*) FROM removals_outbox`); n != 0 {
		t.Fatalf("%d rows are left in the outbox", n)
	}
	if n, err := removals.Counter(w.ctx, w.db); err != nil || n != c.Last() {
		t.Fatalf("counter %d, %v; the log ends at %d", n, err, c.Last())
	}
}

func TestACommitWhoseLogCannotBeWrittenIsRolledBack(t *testing.T) {
	w := newWorld(t)
	if err := w.recorder.Close(); err != nil {
		t.Fatal(err)
	}
	if err := inTx(w.db, `DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob); err == nil {
		t.Fatal("a removal committed without its record in the log")
	}
	if n := scalar(t, w.db, `SELECT count(*) FROM memberships WHERE user_id = ?`, w.bob); n != 1 {
		t.Fatal("the removal stayed although its record was not written")
	}
	if err := inTx(w.db, `UPDATE workspaces SET name = 'Acme 2' WHERE id = ?`, w.ws); err != nil {
		t.Fatalf("a change that removes nothing needs no log: %v", err)
	}
}

func TestTheLogHoldsNoNameOrAddress(t *testing.T) {
	w := newWorld(t)
	w.removeEveryone()
	w.purge(w.erin)
	raw, err := os.ReadFile(filepath.Join(w.logDir, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"@", "example", "Bob", "Carol", "Dave", "Erin", "Plans", "Acme"} {
		if strings.Contains(string(raw), s) {
			t.Fatalf("the log holds %q:\n%s", s, raw)
		}
	}
	kinds := map[removals.Kind]bool{}
	for _, r := range read(t, w.logDir).Records {
		kinds[r.Kind] = true
	}
	if !kinds[removals.AccountPurged] {
		t.Fatal("an account's purge is not in the log")
	}
}

func TestReplayTakesARestoredSnapshotToTheRemovalsMadeAfterIt(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	w.removeEveryone()
	restored := openCopy(t, snap)
	res, err := removals.Replay(w.ctx, restored, read(t, w.logDir), appliers(restored), false)
	if err != nil {
		t.Fatal(err)
	}
	if res.After != 4 || res.Applied != 4 || res.Skipped != 0 || res.Short {
		t.Fatalf("result %+v", res)
	}
	for _, c := range []struct {
		q    string
		who  int64
		want int64
	}{
		{`SELECT count(*) FROM memberships WHERE user_id = ?`, w.bob, 0},
		{`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, w.carol, 1},
		{`SELECT count(*) FROM space_members WHERE user_id = ?`, w.dave, 0},
		{`SELECT count(*) FROM account_deletions d JOIN users u ON u.id = d.user_id WHERE u.id = ? AND u.disabled_at IS NOT NULL`, w.erin, 1},
		{`SELECT count(*) FROM memberships WHERE user_id = ?`, w.alice, 1},
	} {
		if got := scalar(t, restored, c.q, c.who); got != c.want {
			t.Errorf("%s (%d) = %d, want %d", c.q, c.who, got, c.want)
		}
	}
	if n := scalar(t, restored, `SELECT count(*) FROM removals_outbox`); n != 0 {
		t.Fatalf("the replay left %d rows in the outbox", n)
	}
	if n, _ := removals.Counter(w.ctx, restored); n != read(t, w.logDir).Last() {
		t.Fatalf("the restored counter is %d, the log ends at %d", n, read(t, w.logDir).Last())
	}
	var details string
	var actor sql.NullInt64
	if err := restored.QueryRow(`SELECT details, actor_id FROM audit_events WHERE action = 'removals_replayed' AND workspace_id = ?`, w.ws).Scan(&details, &actor); err != nil {
		t.Fatal(err)
	}
	if actor.Valid || !strings.Contains(details, `"members_removed":1`) || !strings.Contains(details, `"space_members_removed":1`) ||
		!strings.Contains(details, `"accounts_disabled":1`) || !strings.Contains(details, `"deletions_requested":1`) {
		t.Fatalf("the audit event: %s, actor %v", details, actor)
	}
}

func TestReplayIsIdempotent(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	w.removeEveryone()
	c := read(t, w.logDir)
	c.Records = append(c.Records, c.Records...)
	restored := openCopy(t, snap)
	before, _ := removals.Counter(w.ctx, restored)
	first, err := removals.Replay(w.ctx, restored, c, appliers(restored), false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Applied != 4 {
		t.Fatalf("a log with every record twice applied %+v", first)
	}
	if _, err := restored.Exec(`UPDATE sqlite_sequence SET seq = ? WHERE name = 'removals_outbox'`, before); err != nil {
		t.Fatal(err)
	}
	second, err := removals.Replay(w.ctx, restored, c, appliers(restored), false)
	if err != nil {
		t.Fatal(err)
	}
	if second.Applied != 0 || second.Unchanged+second.Skipped != second.After {
		t.Fatalf("a second replay changed something: %+v", second)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM audit_events WHERE action = 'removals_replayed'`); n != 1 {
		t.Fatalf("%d replay events, want the first replay's only", n)
	}
}

func TestReplaySkipsRecordsOfIdsTheSnapshotNeverHad(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	late := w.id(`INSERT INTO users (email, name, password_hash) VALUES ('late@example.com', 'Late', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, late)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, w.space, late)
	w.remove(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, late)
	w.remove(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, late)
	w.purge(late)
	other := w.id(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Other') RETURNING id`, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, other, w.dave)
	w.remove(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, other, w.dave)
	restored := openCopy(t, snap)
	res, err := removals.Replay(w.ctx, restored, read(t, w.logDir), appliers(restored), false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != 0 || res.Skipped != res.After || res.After < 4 {
		t.Fatalf("records of ids the snapshot never had: %+v", res)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM space_members WHERE user_id = ?`, w.dave); n != 1 {
		t.Fatal("a removal from a later space took a membership of the snapshot's")
	}
}

func TestReplayRefusesALogThatNoLongerReachesTheSnapshotOrIsAnotherInstallations(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	w.removeEveryone()
	c := read(t, w.logDir)
	short := c
	short.Since, short.Records = c.Records[0].Seq, c.Records[1:]
	restored := openCopy(t, snap)
	if _, err := removals.Replay(w.ctx, restored, short, appliers(restored), false); err == nil {
		t.Fatal("a log that lost records after the snapshot was replayed")
	} else if p, _ := removals.ProblemOf(err); p != removals.ProblemTooShort {
		t.Fatalf("err = %v", err)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM memberships WHERE user_id = ?`, w.bob); n != 1 {
		t.Fatal("a refused replay changed the data")
	}
	foreign := c
	foreign.Installation = strings.Repeat("e", 32)
	if _, err := removals.Replay(w.ctx, restored, foreign, appliers(restored), false); err == nil {
		t.Fatal("another installation's log was replayed")
	} else if p, _ := removals.ProblemOf(err); p != removals.ProblemOtherInstallation {
		t.Fatalf("err = %v", err)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM audit_events WHERE action = 'removals_replayed'`); n != 0 {
		t.Fatalf("a refused replay recorded %d events", n)
	}
	res, err := removals.Replay(w.ctx, restored, short, appliers(restored), true)
	if err != nil || !res.Short || res.Applied != 3 {
		t.Fatalf("an accepted short log: %+v, %v", res, err)
	}
}

func TestAServerStartedOnAnOlderCopyOfItsDatabaseReplaysTheLogFirst(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	w.removeEveryone()
	if err := w.recorder.Close(); err != nil {
		t.Fatal(err)
	}
	recorder := removals.NewRecorder()
	server, err := db.OpenServer(w.ctx, snap, nil, recorder.BeforeCommit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = server.Close()
		_ = recorder.Close()
	})
	res, err := recorder.Start(w.ctx, server, w.logDir, appliers(server))
	if err != nil || res.Applied != 4 {
		t.Fatalf("start: %+v, %v", res, err)
	}
	if n := scalar(t, server, `SELECT count(*) FROM memberships WHERE user_id = ?`, w.bob); n != 0 {
		t.Fatal("the server started with a removed member")
	}
	before := len(read(t, w.logDir).Records)
	if err := inTx(server, `DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.carol); err != nil {
		t.Fatal(err)
	}
	c := read(t, w.logDir)
	if len(c.Records) != before+1 || c.Records[len(c.Records)-1].Seq <= c.Records[before-1].Seq {
		t.Fatalf("a removal after the start continues the log: %+v", c.Records)
	}
}

func (w *world) inOneTx(qs ...string) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	for _, q := range qs {
		if _, err := tx.Exec(q); err != nil {
			_ = tx.Rollback()
			w.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func replayed(t *testing.T, w *world, snap string, c removals.Contents, a func(*sql.DB) removals.Appliers) (*sql.DB, removals.Result) {
	t.Helper()
	restored := openCopy(t, snap)
	res, err := removals.Replay(w.ctx, restored, c, a(restored), false)
	if err != nil {
		t.Fatal(err)
	}
	return restored, res
}

func TestADeletionCancelledAfterTheBackupIsNotMadeAgainByTheReplay(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	erin := strconv.FormatInt(w.erin, 10)
	w.inOneTx(`INSERT INTO account_deletions (user_id, requested_at, purge_at, was_disabled) VALUES (`+erin+`, '2026-12-01T00:00:00.000Z', '2026-12-02T00:00:00.000Z', 0)`,
		`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = `+erin)
	w.inOneTx(`DELETE FROM account_deletions WHERE user_id = `+erin, `UPDATE users SET disabled_at = NULL WHERE id = `+erin)
	c := read(t, w.logDir)
	kinds := []removals.Kind{}
	for _, r := range c.Records {
		kinds = append(kinds, r.Kind)
	}
	if !slices.Equal(kinds, []removals.Kind{removals.AccountDeletionRequested, removals.AccountDisabled, removals.AccountDeletionCancelled, removals.AccountEnabled}) {
		t.Fatalf("the log holds %v", kinds)
	}
	restored, res := replayed(t, w, snap, c, appliers)
	if res.Applied != 0 || res.Reversed != 2 || res.Unchanged != 2 {
		t.Fatalf("result %+v", res)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM account_deletions WHERE user_id = ?`, w.erin); n != 0 {
		t.Fatal("a deletion cancelled after the backup is pending again")
	}
	if n := scalar(t, restored, `SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL`, w.erin); n != 1 {
		t.Fatal("the account whose deletion was cancelled is disabled")
	}
}

func TestADisableUndoneAfterTheBackupIsNotMadeAgainButALaterOneIs(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	carol, dave := strconv.FormatInt(w.carol, 10), strconv.FormatInt(w.dave, 10)
	w.remove(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ` + carol)
	w.remove(`UPDATE users SET disabled_at = NULL WHERE id = ` + carol)
	w.remove(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ` + dave)
	w.remove(`UPDATE users SET disabled_at = NULL WHERE id = ` + dave)
	w.remove(`UPDATE users SET disabled_at = '2026-12-02T00:00:00.000Z' WHERE id = ` + dave)
	restored, res := replayed(t, w, snap, read(t, w.logDir), appliers)
	if res.Applied != 1 || res.Reversed != 2 {
		t.Fatalf("result %+v", res)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL`, w.carol); n != 1 {
		t.Fatal("an account enabled again after the backup was disabled by the replay")
	}
	if n := scalar(t, restored, `SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, w.dave); n != 1 {
		t.Fatal("an account disabled again after it was enabled came back enabled")
	}
}

func TestAReversalGrantsNothingOnItsOwn(t *testing.T) {
	w := newWorld(t)
	w.remove(`UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.carol)
	snap := w.snapshot()
	w.remove(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.carol)
	restored, res := replayed(t, w, snap, read(t, w.logDir), appliers)
	if res.Applied != 0 || res.Unchanged != 1 {
		t.Fatalf("result %+v", res)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, w.carol); n != 1 {
		t.Fatal("an account disabled in the backup was enabled by the replay")
	}
}

func TestAReplayedDeletionRequestIsDueAGraceAfterTheReplayNeverAtOnce(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	w.removeEveryone()
	c := read(t, w.logDir)
	old := time.Now().UTC().AddDate(0, -3, 0).Format("2006-01-02T15:04:05.000Z")
	for i, r := range c.Records {
		if r.Kind == removals.AccountDeletionRequested {
			c.Records[i].At = old
		}
	}
	grace := 30 * 24 * time.Hour
	before := time.Now()
	restored, res := replayed(t, w, snap, c, func(d *sql.DB) removals.Appliers {
		return removals.Appliers{Accounts: auth.New(d, auth.Options{AccountDeletionGrace: grace}), Spaces: access.New(d, nil)}
	})
	if res.Applied != 4 {
		t.Fatalf("result %+v", res)
	}
	var purgeAt string
	if err := restored.QueryRow(`SELECT purge_at FROM account_deletions WHERE user_id = ?`, w.erin).Scan(&purgeAt); err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339Nano, purgeAt)
	if err != nil {
		t.Fatal(err)
	}
	if at.Before(before.Add(grace - time.Minute)) {
		t.Fatalf("a deletion asked for three months before the replay is due at %s, before the grace from the replay", purgeAt)
	}
}

func TestAReplayLeavesASpaceOrMembershipOfAnotherGenerationAlone(t *testing.T) {
	w := newWorld(t)
	snap := w.snapshot()
	space := strconv.FormatInt(w.space, 10)
	w.remove(`DELETE FROM spaces WHERE id = ` + space)
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Later') RETURNING id`, w.space, w.ws)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.space, w.dave)
	w.remove(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.space, w.dave)
	w.remove(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob)
	c := read(t, w.logDir)
	var spaceRecords int
	for i, r := range c.Records {
		switch r.Kind {
		case removals.SpaceMemberRemoved:
			spaceRecords++
		case removals.MemberRemoved:
			c.Records[i].Generation += 1000
		}
	}
	if spaceRecords != 1 {
		t.Fatalf("the log holds %+v", c.Records)
	}
	restored, res := replayed(t, w, snap, c, appliers)
	if res.Applied != 0 || res.Skipped != 2 {
		t.Fatalf("result %+v", res)
	}
	if n := scalar(t, restored, `SELECT count(*) FROM space_members WHERE space_id = ? AND user_id = ?`, w.space, w.dave); n != 1 {
		t.Fatal("a removal from a later space with the same id took a membership of the backup's space")
	}
	if n := scalar(t, restored, `SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob); n != 1 {
		t.Fatal("a removal of another membership of the same person took the backup's")
	}
}

func TestRemovalsPendingAtStartWithNoLogFileAreLoggedAfterTheNewHeader(t *testing.T) {
	w := newWorld(t)
	if err := w.recorder.Close(); err != nil {
		t.Fatal(err)
	}
	plain, err := db.Open(w.ctx, filepath.Join(w.dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := inTx(plain, `DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob); err != nil {
		t.Fatal(err)
	}
	_ = plain.Close()
	if n := scalar(t, w.db, `SELECT count(*) FROM removals_outbox`); n != 1 {
		t.Fatalf("%d pending rows", n)
	}
	if err := os.Remove(filepath.Join(w.logDir, removals.FileName)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		recorder := removals.NewRecorder()
		server, err := db.OpenServer(w.ctx, filepath.Join(w.dir, db.FileName), nil, recorder.BeforeCommit)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := recorder.Start(w.ctx, server, w.logDir, appliers(server)); err != nil {
			t.Fatalf("start: %v", err)
		}
		_ = server.Close()
		_ = recorder.Close()
	}
	c := read(t, w.logDir)
	if len(c.Records) != 1 || c.Records[0].Kind != removals.MemberRemoved || c.Records[0].Seq <= c.Since {
		t.Fatalf("the log after a start with a pending removal: %+v", c)
	}
	if n, _ := removals.Counter(w.ctx, w.db); n != c.Last() {
		t.Fatalf("the counter is %d, the log ends at %d", n, c.Last())
	}
}
