package spacedeletion_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/spacedeletion"
)

const stampFormat = "2006-01-02T15:04:05.000Z"

type files struct {
	*knowledge.Store
	failures     int
	dropFailures int
	afterStash   func()
	stashed      int
	unstashed    int
}

func (f *files) StashSpace(sp access.Space) error {
	if f.failures > 0 {
		f.failures--
		return errors.New("the disk refused")
	}
	err := f.Store.StashSpace(sp)
	f.stashed++
	if f.afterStash != nil {
		f.afterStash()
	}
	return err
}

func (f *files) UnstashSpace(sp access.Space) error {
	f.unstashed++
	return f.Store.UnstashSpace(sp)
}

func (f *files) DropStashedSpace(sp access.Space) error {
	if f.dropFailures > 0 {
		f.dropFailures--
		return errors.New("the disk refused")
	}
	return f.Store.DropStashedSpace(sp)
}

var agentIDs int64

type folders struct {
	released []int64
	failures int
}

func (f *folders) ReleaseSpace(_ context.Context, space, _ int64) error {
	if f.failures > 0 {
		f.failures--
		return errors.New("the computer is offline")
	}
	f.released = append(f.released, space)
	return nil
}

type world struct {
	t        *testing.T
	db       *sql.DB
	dir      string
	now      time.Time
	kb       *files
	purger   *spacedeletion.Purger
	sched    *schedule.Service
	alice    int64
	bob      int64
	one, two int64
	keep     int64
	foreign  int64
	target   int64
	gen      int64
	deletion int64
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return v
}

func (w *world) text(q string, args ...any) string {
	w.t.Helper()
	var v sql.NullString
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

func stamp(t time.Time) string { return t.UTC().Format(stampFormat) }

func newWorld(t *testing.T, slice time.Duration, batch int) *world {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, dir: dir, now: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return w.now }
	w.kb = &files{Store: knowledge.New(dir, knowledge.Options{})}
	w.sched = schedule.New(d, access.New(d, nil), schedule.Options{Clock: clock})
	w.purger = spacedeletion.NewPurger(spacedeletion.PurgeOptions{
		DB: d, DataDir: dir, Scheduler: w.sched, Knowledge: w.kb, Clock: clock, Batch: batch, Slice: slice,
	})
	if err := w.purger.Attach(); err != nil {
		t.Fatal(err)
	}
	w.alice = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('alice@example.com', 'Alice', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.one = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.two = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'member'), (?, ?, 'admin')`,
		w.one, w.alice, w.one, w.bob, w.two, w.bob)
	w.keep = w.shared(w.one, "Keep")
	w.foreign = w.shared(w.two, "Foreign")
	w.target = w.shared(w.one, "Team")
	w.gen = w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.target)
	for _, sp := range []int64{w.keep, w.foreign, w.target} {
		w.seed(sp)
	}
	return w
}

func (w *world) shared(workspace int64, name string) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, workspace, name)
}

func (w *world) workspaceOf(space int64) int64 {
	return w.scalar(`SELECT workspace_id FROM spaces WHERE id = ?`, space)
}

func (w *world) seed(space int64) {
	w.t.Helper()
	ws := w.workspaceOf(space)
	gen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)
	n := fmt.Sprintf("%d", space)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.bob)
	board := w.scalar(`INSERT INTO boards (space_id, kind, name) VALUES (?, 'team', 'Board') RETURNING id`, space)
	for i := range 3 {
		w.exec(`INSERT INTO cards (board_id, title, col, rank) VALUES (?, 'Card', 'todo', ?)`, board, fmt.Sprintf("a%d", i))
	}
	w.exec(`INSERT INTO search_spaces (space_id, commit_id) VALUES (?, 'c')`, space)
	for i := range 3 {
		doc := w.scalar(`INSERT INTO search_docs (space_id, path, version, markdown, title) VALUES (?, ?, 'v', 1, 'T') RETURNING id`,
			space, fmt.Sprintf("doc%d.md", i))
		w.exec(`INSERT INTO search_chunks (doc_id, seq, text, vector) VALUES (?, 0, 'text', X'00')`, doc)
	}
	collection := w.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
		VALUES (?, ?, 'notes', 1, '{"fields":{},"scope":"all"}') RETURNING id`, space, gen)
	var record int64
	for range 3 {
		record = w.scalar(`INSERT INTO records (collection_id, data, declared) VALUES (?, '{}', 1) RETURNING id`, collection)
		w.exec(`INSERT INTO record_history (record_id, collection_id, op, data, version, via) VALUES (?, ?, 'create', '{}', 1, 'api')`, record, collection)
	}
	w.exec(`INSERT INTO collection_links (workspace_id, space_id, space_generation, collection_id, title, spec, token_hash, token_hint)
		VALUES (?, ?, ?, ?, 'Link', '{}', ?, 'x')`, ws, space, gen, collection, "link"+n)
	app := w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'App', '{}') RETURNING id`, space)
	appRecord := w.scalar(`INSERT INTO records (collection_id, data, declared)
		VALUES ((SELECT id FROM record_collections WHERE app_id = ?), '{}', 1) RETURNING id`, app)
	w.exec(`INSERT INTO app_attachments (id, app_id, space_id, field, status, size, content_type, row_id)
		VALUES (?, ?, ?, 'photo', 'ready', 1, 'image/png', ?)`, fmt.Sprintf("%032x", space), app, space, appRecord)
	w.exec(`INSERT INTO document_pins (workspace_id, space_id, space_generation, path, removal_seq) VALUES (?, ?, ?, 'a.md', 0)`, ws, space, gen)
	thread := w.scalar(`INSERT INTO document_threads (workspace_id, space_id, space_generation, path, removal_seq) VALUES (?, ?, ?, 'a.md', 0) RETURNING id`, ws, space, gen)
	w.exec(`INSERT INTO document_comments (thread_id, body) VALUES (?, 'hello')`, thread)
	w.exec(`INSERT INTO document_removals (space_id, space_generation, path) VALUES (?, ?, 'gone.md')`, space, gen)
	pub := w.scalar(`INSERT INTO publications (workspace_id, space_id, space_generation, kind, subject, token_hash, token_hint, title)
		VALUES (?, ?, ?, 'document', 'a.md', ?, 'x', 'Doc') RETURNING id`, ws, space, gen, "pub"+n)
	w.exec(`INSERT INTO publication_snapshots (publication_id, content, source_version, removal_seq) VALUES (?, 'c', 'v', 0)`, pub)
	board2 := w.scalar(`INSERT INTO whiteboards (space_id, generation, path, version) VALUES (?, ?, 'w.whiteboard.json', 'v') RETURNING id`, space, gen)
	for i := 1; i <= 3; i++ {
		w.exec(`INSERT INTO whiteboard_ops (board_id, seq, ops) VALUES (?, ?, '[]')`, board2, i)
	}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("%032x", i)
		w.exec(`INSERT INTO whiteboard_images (space_id, generation, id, state, content_type, size, width, height, sha256, created_at)
			VALUES (?, ?, ?, 'ready', 'image/png', 1, 1, 1, ?, '2026-01-01T00:00:00.000Z')`, space, gen, id, id+id)
		w.exec(`INSERT INTO whiteboard_image_links (space_id, path, image_id) VALUES (?, 'w.whiteboard.json', ?)`, space, id)
	}
	w.exec(`INSERT INTO skills (workspace_id, scope, space_id, space_generation, name, title, description, body)
		VALUES (?, 'space', ?, ?, 'skill', 'Skill', 'd', 'b')`, ws, space, gen)
	root := access.SpaceDir(w.dir, ws, space)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.md"), []byte("hello"), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) request(space int64, requestedAt, purgeAfter time.Time) int64 {
	w.t.Helper()
	gen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)
	id := w.scalar(`INSERT INTO space_deletions (workspace_id, space_id, space_generation, was_archived, requested_by, requested_at, purge_after)
		VALUES (?, ?, ?, 0, ?, ?, ?) RETURNING id`, w.workspaceOf(space), space, gen, w.alice, stamp(requestedAt), stamp(purgeAfter))
	w.exec(`UPDATE spaces SET archived_at = ? WHERE id = ?`, stamp(requestedAt), space)
	return id
}

func (w *world) requestTarget() {
	w.t.Helper()
	w.deletion = w.request(w.target, w.now.Add(-48*time.Hour), w.now.Add(-time.Hour))
}

func (w *world) backupAt(t time.Time) {
	w.t.Helper()
	w.backupRun(t.Add(-time.Second), t)
}

func (w *world) backupRun(started, finished time.Time) {
	w.t.Helper()
	w.writeStatus(backup.Status{LastAttempt: started, LastSuccess: finished, At: "02:00"})
}

func (w *world) writeStatus(st backup.Status) {
	w.t.Helper()
	dir := filepath.Join(w.dir, backup.StatusDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(backup.StatusPath(w.dir), raw, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) hold(space int64) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by, created_at) VALUES (?, 'space', ?, ?, ?, ?) RETURNING id`,
		w.workspaceOf(space), space, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, space), w.alice, stamp(w.now))
}

func (w *world) release(hold int64) {
	w.t.Helper()
	w.exec(`UPDATE legal_holds SET released_at = ?, released_by = ? WHERE id = ?`, stamp(w.now.Add(time.Minute)), w.alice, hold)
}

func (w *world) state() string {
	return w.text(`SELECT state FROM space_deletions WHERE id = ?`, w.deletion)
}

func (w *world) blocked() string {
	return w.text(`SELECT purge_blocked FROM space_deletions WHERE id = ?`, w.deletion)
}

func (w *world) purge() spacedeletion.Outcome {
	w.t.Helper()
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err != nil {
		w.t.Fatalf("purge: %v", err)
	}
	return out
}

func (w *world) untouched() {
	w.t.Helper()
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 || w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.target) != 3 ||
		w.scalar(`SELECT count(*) FROM cards WHERE board_id IN (SELECT id FROM boards WHERE space_id = ?)`, w.target) != 3 {
		w.t.Fatal("the space lost rows")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); err != nil {
		w.t.Fatalf("the space lost its files: %v", err)
	}
}

func (w *world) others() {
	w.t.Helper()
	for _, sp := range []int64{w.keep, w.foreign} {
		for _, q := range []string{
			`SELECT count(*) FROM spaces WHERE id = ?`,
			`SELECT count(*) FROM space_members WHERE space_id = ?`,
			`SELECT count(*) FROM cards WHERE board_id IN (SELECT id FROM boards WHERE space_id = ?)`,
			`SELECT count(*) FROM search_chunks WHERE doc_id IN (SELECT id FROM search_docs WHERE space_id = ?)`,
			`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?)`,
			`SELECT count(*) FROM record_history WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?)`,
			`SELECT count(*) FROM whiteboard_ops WHERE board_id IN (SELECT id FROM whiteboards WHERE space_id = ?)`,
			`SELECT count(*) FROM whiteboard_images WHERE space_id = ?`,
			`SELECT count(*) FROM whiteboard_image_links WHERE space_id = ?`,
			`SELECT count(*) FROM app_attachments WHERE space_id = ?`,
			`SELECT count(*) FROM skills WHERE space_id = ?`,
			`SELECT count(*) FROM publications WHERE space_id = ?`,
		} {
			if w.scalar(q, sp) == 0 {
				w.t.Fatalf("space %d lost rows: %s", sp, q)
			}
		}
		ws := w.workspaceOf(sp)
		if _, err := os.Stat(access.SpaceDir(w.dir, ws, sp)); err != nil {
			w.t.Fatalf("space %d lost its files: %v", sp, err)
		}
	}
}

func TestNothingIsPurgedBeforeItsPurgeAfter(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.deletion = w.request(w.target, w.now.Add(-time.Hour), w.now.Add(time.Hour))
	w.backupAt(w.now)
	if out := w.purge(); out != spacedeletion.OutcomeNotDue {
		t.Fatalf("outcome = %v", out)
	}
	if w.state() != spacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
	w.now = w.now.Add(time.Hour + time.Second)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome after the grace period = %v", out)
	}
}

func TestNothingIsPurgedWithoutANewerSuccessfulBackup(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	requested := w.now.Add(-48 * time.Hour)

	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedNoBackupSchedule {
		t.Fatalf("with no schedule: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.backupAt(requested.Add(-time.Hour))
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupPending {
		t.Fatalf("with an older backup: %v, %q", out, w.blocked())
	}
	w.backupAt(requested)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupPending {
		t.Fatalf("with a backup at the very request time: %v, %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StateRequested || w.text(`SELECT purge_started_at FROM space_deletions WHERE id = ?`, w.deletion) != "" {
		t.Fatal("the purge started")
	}
	if w.text(`SELECT purge_checked_at FROM space_deletions WHERE id = ?`, w.deletion) != stamp(w.now) {
		t.Fatal("the pass was not recorded")
	}
	w.untouched()

	if err := os.WriteFile(backup.StatusPath(w.dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupUnreadable {
		t.Fatalf("with an unreadable status: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.backupAt(requested.Add(time.Minute))
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("with a newer backup: %v", out)
	}
	if w.blocked() != "" || w.state() != spacedeletion.StatePurged {
		t.Fatalf("state %s, blocked %q", w.state(), w.blocked())
	}
}

func TestADeletionShowsWhatItWaitsFor(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.purge()
	svc := spacedeletion.New(w.db, access.New(w.db, nil), 0)
	d, err := svc.Current(context.Background(), w.one, w.target)
	if err != nil {
		t.Fatal(err)
	}
	if d.PurgeBlocked == nil || *d.PurgeBlocked != spacedeletion.BlockedNoBackupSchedule || d.PurgeCheckedAt == nil || *d.PurgeCheckedAt != stamp(w.now) {
		t.Fatalf("deletion = %+v", d)
	}
}

func TestNothingIsPurgedUnderALegalHold(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	hold := w.hold(w.target)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("under a hold: %v, %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
	w.release(hold)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("after the release: %v", out)
	}
}

func TestAHoldOnAnotherSpaceOrGenerationDoesNotStopThePurge(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.hold(w.keep)
	w.hold(w.foreign)
	w.exec(`INSERT INTO legal_holds (workspace_id, kind, range_from, placed_by, created_at) VALUES (?, 'audit_range', ?, ?, ?)`, w.one, stamp(w.now.Add(-time.Hour)), w.alice, stamp(w.now))
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
}

func TestAHoldPlacedDuringTheGraceStopsThePurgeBeforeItStarts(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.deletion = w.request(w.target, w.now.Add(-time.Hour), w.now.Add(24*time.Hour))
	w.backupAt(w.now)
	hold := w.hold(w.target)
	w.now = w.now.Add(25 * time.Hour)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
	w.release(hold)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
}

func TestAHoldPlacedWhilePurgingStopsBeforeTheNextBatchAndResumesAfterTheRelease(t *testing.T) {
	w := newWorld(t, time.Nanosecond, 1)
	w.requestTarget()
	w.backupAt(w.now)
	if out := w.purge(); out != spacedeletion.OutcomeMore || w.state() != spacedeletion.StatePurging {
		t.Fatalf("first pass: %v, %s", out, w.state())
	}
	hold := w.hold(w.target)
	left := w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.target) + w.scalar(`SELECT count(*) FROM app_attachments WHERE space_id = ?`, w.target)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("under the hold: %v, %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StatePurging {
		t.Fatalf("state = %s", w.state())
	}
	if now := w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.target) + w.scalar(`SELECT count(*) FROM app_attachments WHERE space_id = ?`, w.target); now != left {
		t.Fatalf("a batch ran under the hold: %d rows left, %d before", now, left)
	}
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the space went under a hold")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); err != nil {
		t.Fatalf("the files went under a hold: %v", err)
	}
	w.release(hold)
	for range 200 {
		if w.purge() == spacedeletion.OutcomePurged {
			break
		}
	}
	if w.state() != spacedeletion.StatePurged {
		t.Fatalf("state = %s", w.state())
	}
	w.others()
}

func TestACancelledRequestPurgesNothing(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`UPDATE space_deletions SET state = 'cancelled', cancelled_at = ?, cancelled_by = ? WHERE id = ?`, stamp(w.now.Add(-time.Minute)), w.alice, w.deletion)
	if out := w.purge(); out != spacedeletion.OutcomeEnded {
		t.Fatalf("outcome = %v", out)
	}
	if w.state() != spacedeletion.StateCancelled {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
}

func TestAnUnknownDeletionEndsTheJob(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	out, err := w.purger.Purge(context.Background(), 999)
	if err != nil || out != spacedeletion.OutcomeEnded {
		t.Fatalf("outcome %v, err %v", out, err)
	}
}

func TestOnlyThatSpaceGoesAndNothingOfItIsLeft(t *testing.T) {
	w := newWorld(t, time.Minute, 2)
	w.requestTarget()
	w.backupAt(w.now)
	for range 100 {
		if w.purge() == spacedeletion.OutcomePurged {
			break
		}
	}
	if w.state() != spacedeletion.StatePurged || w.text(`SELECT purged_at FROM space_deletions WHERE id = ?`, w.deletion) == "" {
		t.Fatalf("state = %s", w.state())
	}
	w.others()
	assertNothingLeft(t, w, w.target, w.gen)
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the space's directory is still there: %v", err)
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_deleted' AND workspace_id = ?`, w.one); got != 1 {
		t.Fatalf("%d audit events", got)
	}
	if got := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_deleted' AND workspace_id = ?`, w.two); got != 0 {
		t.Fatalf("%d audit events in another workspace", got)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'space_deleted'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var counts map[string]int
	if err := json.Unmarshal([]byte(details), &counts); err != nil {
		t.Fatal(err)
	}
	if counts["boards"] != 1 || counts["apps"] != 1 || counts["members"] != 1 || len(counts) != 8 {
		t.Fatalf("details = %s", details)
	}
	if w.scalar(`SELECT count(*) FROM space_deletions WHERE id = ?`, w.deletion) != 1 {
		t.Fatal("the ledger row is gone")
	}
}

func TestAPurgeThatCrashesResumesAndFinishes(t *testing.T) {
	w := newWorld(t, time.Nanosecond, 1)
	w.requestTarget()
	w.backupAt(w.now)
	passes := 0
	for w.state() != spacedeletion.StatePurged {
		passes++
		if passes > 200 {
			t.Fatal("the purge never finished")
		}
		if out := w.purge(); out == spacedeletion.OutcomeMore {
			if w.state() != spacedeletion.StatePurging {
				t.Fatalf("state = %s", w.state())
			}
			w.purger = spacedeletion.NewPurger(spacedeletion.PurgeOptions{
				DB: w.db, DataDir: w.dir, Scheduler: w.sched, Knowledge: w.kb, Clock: func() time.Time { return w.now }, Batch: 1, Slice: time.Nanosecond,
			})
		}
	}
	if passes < 5 {
		t.Fatalf("the purge ran in %d passes: it was not in batches", passes)
	}
	w.others()
	assertNothingLeft(t, w, w.target, w.gen)
}

func TestFilesThatCannotBeRemovedAreRetriedAndKeepTheSpace(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.kb.failures = 2
	for range 2 {
		out, err := w.purger.Purge(context.Background(), w.deletion)
		if err == nil || out != spacedeletion.OutcomeBlocked {
			t.Fatalf("outcome %v, err %v", out, err)
		}
		if w.state() != spacedeletion.StatePurging || w.blocked() != spacedeletion.BlockedFilesNotRemoved {
			t.Fatalf("state %s, blocked %q", w.state(), w.blocked())
		}
		if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
			t.Fatal("the space row went before its files")
		}
	}
	if out := w.purge(); out != spacedeletion.OutcomePurged || w.blocked() != "" {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	assertNothingLeft(t, w, w.target, w.gen)
}

func TestASpaceThatGetsTheIdBackInheritsNothing(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.purge()
	again := w.shared(w.one, "Team")
	if again != w.target {
		t.Skipf("the id was not given again (%d, %d)", again, w.target)
	}
	gen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, again)
	if gen == w.gen {
		t.Fatalf("the new space has the old generation %d", gen)
	}
	assertNothingLeft(t, w, again, gen)
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, again)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the new space has files: %v", err)
	}
	var pending bool
	if err := w.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM space_deletions WHERE space_id = ? AND space_generation = ? AND state IN ('requested', 'purging'))`,
		again, gen).Scan(&pending); err != nil || pending {
		t.Fatalf("the new space has a deletion pending: %v %v", pending, err)
	}
	if out, err := w.purger.Purge(context.Background(), w.deletion); err != nil || out != spacedeletion.OutcomeEnded {
		t.Fatalf("a purged deletion ran again: %v %v", out, err)
	}
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, again) != 1 {
		t.Fatal("the new space was purged")
	}
}

func TestTheJobPurgesADueRequestOnItsOwnAndLeavesNoJobBehind(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge' AND user_id = ?`, w.alice) != 1 {
		t.Fatal("no job was armed for the requester")
	}
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`) != 1 {
		t.Fatal("a second job was armed")
	}
	w.sched.RunDue(context.Background())
	if w.state() != spacedeletion.StatePurged {
		t.Fatalf("state = %s", w.state())
	}
	if n := w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
	assertNothingLeft(t, w, w.target, w.gen)
}

func TestTheJobSurvivesTheRequesterLeavingTheWorkspaceAndIsArmedForAnotherAdmin(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin') ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin'`, w.one, w.bob)
	w.requestTarget()
	w.backupAt(w.now)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.one, w.alice)
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`) != 1 {
		t.Fatal("leaving the workspace dropped the job")
	}
	w.exec(`DELETE FROM scheduled_jobs`)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge' AND user_id = ?`, w.bob) != 1 {
		t.Fatal("the job was not armed for the remaining admin")
	}
}

func TestACancelledOrPurgedRequestGetsNoJob(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.exec(`UPDATE space_deletions SET state = 'cancelled', cancelled_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`) != 0 {
		t.Fatal("a job was armed")
	}
}

func TestEveryTableKeyedBySpaceIsEitherPurgedOrKeptOnPurpose(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	known := map[string]bool{}
	for _, name := range []string{
		"agent_private_paths", "agent_profiles", "app_attachments", "apps", "boards", "collection_links", "desk_items", "document_pins",
		"document_removals", "document_threads", "folder_skills", "skill_folders", "home_defaults", "integration_spaces", "publications", "record_collections",
		"scheduled_jobs", "scim_group_spaces", "search_docs", "search_embedding_consent", "search_spaces", "skills", "space_access_requests",
		"space_members", "space_retention", "space_retention_passes", "whiteboards", "whiteboard_images", "whiteboard_image_links",
		"app_effect_cards", "assistant_batch_items", "purge_anonymized", "cli_file_copies", "conversation_agents",
	} {
		known[name] = true
	}
	kept := map[string]string{
		"space_deletions":       "the ledger of the deletion itself",
		"legal_holds":           "the ledger of the holds",
		"conversation_children": "a conversation's child is conversation content, tied to its generation and retired with its conversation",
		"purge_held_rewrites":   "an account purge's own record of a held space it rewrote, by the space's generation, kept until that purge ends",
	}
	tables := w.names(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	for _, table := range tables {
		columns := w.names(fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, table))
		if !slices.Contains(columns, "space_id") {
			continue
		}
		if !known[table] && kept[table] == "" {
			t.Errorf("%s has a space_id and the purge neither removes it nor lists why it keeps it", table)
		}
	}
	for table := range kept {
		if !slices.Contains(tables, table) {
			t.Errorf("kept table %s is not in the schema", table)
		}
	}
	found := map[string]bool{}
	for _, column := range w.names(`SELECT m.name || '.' || p.name FROM sqlite_master m, pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND p.name LIKE '%space%' AND p.name NOT LIKE '%workspace%'
		AND p.name NOT LIKE '%generation%' AND p.name <> 'space_id' ORDER BY 1`) {
		found[column] = true
	}
	for column := range spaceColumns {
		table, name, _ := strings.Cut(column, ".")
		if !slices.Contains(w.names(fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, table)), name) {
			t.Errorf("listed column %s is not in the schema", column)
		}
	}
	for column := range found {
		if spaceColumns[column] == "" {
			t.Errorf("%s names a space and the purge neither handles it nor lists why it stays", column)
		}
	}
	for column, reason := range spaceColumns {
		if !found[column] && !strings.HasPrefix(reason, "refers by content: ") {
			t.Errorf("listed column %s is not one that names a space", column)
		}
	}
}

var spaceColumns = map[string]string{
	"conversations.origin_space_id":    "the space a conversation was started in is conversation content; it is kept as a bare number that no space matches again, since a removed space's ID is never read as a generation-less reference",
	"agent_policies.denied_spaces":     "a deny-only list: a purged space's entry denies nothing and stays in the policy until an admin saves it again",
	"gallery_apps.recommended_space":   "a name the gallery catalog recommends for installs, not a reference to a space of this server",
	"starter_pack_applications.spaces": "a count of the spaces an apply made, not a reference to a space",
	"notifications.ref":                "refers by content: a notification is a reference that is rendered from what the reader may read when it is read, so a purged space renders nothing",
}

func (w *world) names(q string) []string {
	w.t.Helper()
	rows, err := w.db.Query(q)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func assertNothingLeft(t *testing.T, w *world, space, generation int64) {
	t.Helper()
	keptTables := []string{"space_deletions", "legal_holds", "conversation_children"}
	for _, table := range w.names(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`) {
		if slices.Contains(keptTables, table) {
			continue
		}
		for _, column := range w.names(fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, table)) {
			if column != "space_id" {
				continue
			}
			if n := w.scalar(fmt.Sprintf(`SELECT count(*) FROM %s WHERE space_id = ?`, table), space); n != 0 {
				t.Errorf("%s still has %d rows of space %d", table, n, space)
			}
		}
	}
	for q, label := range map[string]string{
		`SELECT count(*) FROM cards WHERE board_id NOT IN (SELECT id FROM boards)`:                             "orphan cards",
		`SELECT count(*) FROM search_chunks WHERE doc_id NOT IN (SELECT id FROM search_docs)`:                  "orphan chunks",
		`SELECT count(*) FROM records WHERE collection_id NOT IN (SELECT id FROM record_collections)`:          "orphan records",
		`SELECT count(*) FROM record_history WHERE collection_id NOT IN (SELECT id FROM record_collections)`:   "orphan history",
		`SELECT count(*) FROM whiteboard_ops WHERE board_id NOT IN (SELECT id FROM whiteboards)`:               "orphan whiteboard edits",
		`SELECT count(*) FROM document_comments WHERE thread_id NOT IN (SELECT id FROM document_threads)`:      "orphan comments",
		`SELECT count(*) FROM publication_snapshots WHERE publication_id NOT IN (SELECT id FROM publications)`: "orphan snapshots",
		`SELECT count(*) FROM app_effect_cards WHERE app_id NOT IN (SELECT id FROM apps)`:                      "orphan effect cards",
	} {
		if n := w.scalar(q); n != 0 {
			t.Errorf("%d %s", n, label)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM search_fts WHERE rowid NOT IN (SELECT id FROM search_docs)`,
		`SELECT count(*) FROM record_collections WHERE space_id = ? AND space_generation = ?`,
		`SELECT count(*) FROM document_pins WHERE space_id = ? AND space_generation = ?`,
		`SELECT count(*) FROM publications WHERE space_id = ? AND space_generation = ?`,
		`SELECT count(*) FROM skills WHERE space_id = ? AND space_generation = ?`,
		`SELECT count(*) FROM whiteboards WHERE space_id = ? AND generation = ?`,
	} {
		var n int64
		var err error
		if q[len(q)-len("= ?"):] == "= ?" {
			err = w.db.QueryRow(q, space, generation).Scan(&n)
		} else {
			err = w.db.QueryRow(q).Scan(&n)
		}
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n != 0 {
			t.Errorf("%d rows left: %s", n, q)
		}
	}
}

func (w *world) holdAfterDeletingFrom(table string) {
	w.t.Helper()
	w.exec(fmt.Sprintf(`CREATE TRIGGER hold_appears AFTER DELETE ON %s
		WHEN NOT EXISTS (SELECT 1 FROM legal_holds WHERE space_id = %d)
		BEGIN
			INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, created_at) VALUES (%d, 'space', %d, %d, '%s');
		END`, table, w.target, w.one, w.target, w.gen, stamp(w.now)))
}

func TestAHoldThatAppearsBetweenTwoBatchesStopsTheNextBatch(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.holdAfterDeletingFrom("search_chunks")
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StatePurging {
		t.Fatalf("state = %s", w.state())
	}
	if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.target) != 3 {
		t.Fatal("the batch after the hold ran")
	}
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the space went under a hold")
	}
}

func TestAHoldThatAppearsAfterTheLastBatchStopsTheFilesFromGoing(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.holdAfterDeletingFrom("publication_snapshots")
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); err != nil {
		t.Fatalf("the files went under a hold: %v", err)
	}
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the space went under a hold")
	}
}

func TestAHoldThatAppearsAfterTheFilesAreSetAsideKeepsTheFilesAndTheSpaceRow(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	var hold int64
	w.kb.afterStash = func() {
		if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the files were not set aside before the hold: %v", err)
		}
		hold = w.hold(w.target)
	}
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.state() != spacedeletion.StatePurging || w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
		t.Fatalf("state %s: the space row went under a hold", w.state())
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'space_deleted'`) != 0 {
		t.Fatal("a deletion was audited under a hold")
	}
	if w.kb.unstashed == 0 {
		t.Fatal("the files were not brought back")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target) + ".purging"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the set-aside copy is still there: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(access.SpaceDir(w.dir, w.one, w.target), "readme.md")); err != nil || string(got) != "hello" {
		t.Fatalf("readme = %q, %v", got, err)
	}
	w.kb.afterStash = nil
	w.release(hold)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("after the release: %v", out)
	}
	assertNothingLeft(t, w, w.target, w.gen)
}

func TestAPurgeThatStoppedWithTheFilesSetAsideResumesAndFinishes(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.kb.dropFailures = 1
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err == nil || out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedFilesNotRemoved {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.state() != spacedeletion.StatePurging {
		t.Fatalf("state = %s: the row ended before its files were removed", w.state())
	}
	if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 0 {
		t.Fatal("the space row is still there")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target) + ".purging"); err != nil {
		t.Fatalf("the set-aside copy is gone: %v", err)
	}
	w.purger = spacedeletion.NewPurger(spacedeletion.PurgeOptions{
		DB: w.db, DataDir: w.dir, Scheduler: w.sched, Knowledge: w.kb, Clock: func() time.Time { return w.now },
	})
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	assertNothingLeft(t, w, w.target, w.gen)
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target) + ".purging"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the set-aside copy is still there: %v", err)
	}
}

func TestAPurgeThatCrashedAfterSettingTheFilesAsideResumes(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	if err := w.kb.Store.StashSpace(access.Space{ID: w.target, WorkspaceID: w.one, Generation: w.gen, Access: access.Write}); err != nil {
		t.Fatal(err)
	}
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	assertNothingLeft(t, w, w.target, w.gen)
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target) + ".purging"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the set-aside copy is still there: %v", err)
	}
}

func TestAHoldFoundWhileTheFilesAreSetAsideBringsThemBack(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	if err := w.kb.Store.StashSpace(access.Space{ID: w.target, WorkspaceID: w.one, Generation: w.gen, Access: access.Write}); err != nil {
		t.Fatal(err)
	}
	w.hold(w.target)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	w.untouched()
}

func TestADeletionThatIsNoLongerPurgingEndsTheJobWithoutAFailure(t *testing.T) {
	finishedElsewhere := func(w *world) {
		w.exec(`UPDATE space_deletions SET state = 'purged', purged_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	}
	t.Run("between two batches", func(t *testing.T) {
		w := newWorld(t, time.Minute, 500)
		w.requestTarget()
		w.backupAt(w.now)
		w.exec(fmt.Sprintf(`CREATE TRIGGER finished_midway AFTER DELETE ON search_chunks
			BEGIN
				UPDATE space_deletions SET state = 'purged', purged_at = '%s' WHERE id = %d;
			END`, stamp(w.now), w.deletion))
		out, err := w.purger.Purge(context.Background(), w.deletion)
		if err != nil || out != spacedeletion.OutcomeEnded {
			t.Fatalf("outcome %v, err %v", out, err)
		}
		if w.state() != spacedeletion.StatePurged || w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.target) != 3 {
			t.Fatalf("state %s: a batch ran after the deletion ended", w.state())
		}
	})
	t.Run("before the final step", func(t *testing.T) {
		w := newWorld(t, time.Minute, 500)
		w.requestTarget()
		w.backupAt(w.now)
		w.kb.afterStash = func() { finishedElsewhere(w) }
		out, err := w.purger.Purge(context.Background(), w.deletion)
		if err != nil || out != spacedeletion.OutcomeEnded {
			t.Fatalf("outcome %v, err %v", out, err)
		}
		if w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 || w.kb.unstashed == 0 {
			t.Fatal("the final step ran, or the files were not brought back")
		}
		if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); err != nil {
			t.Fatalf("the files are gone: %v", err)
		}
	})
	t.Run("the job ends and is not retried", func(t *testing.T) {
		w := newWorld(t, time.Minute, 500)
		w.requestTarget()
		w.backupAt(w.now)
		if err := w.purger.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
		w.kb.afterStash = func() { finishedElsewhere(w) }
		w.sched.RunDue(context.Background())
		if n := w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`); n != 0 {
			t.Fatalf("%d jobs left", n)
		}
	})
}

func TestABatchOfAPurgedOrCancelledDeletionRemovesNothing(t *testing.T) {
	for _, state := range []string{spacedeletion.StatePurged, spacedeletion.StateCancelled} {
		t.Run(state, func(t *testing.T) {
			w := newWorld(t, time.Minute, 500)
			w.requestTarget()
			w.backupAt(w.now)
			if state == spacedeletion.StatePurged {
				w.exec(`UPDATE space_deletions SET state = 'purging', purge_started_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
				w.exec(`UPDATE space_deletions SET state = 'purged', purged_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
			} else {
				w.exec(`UPDATE space_deletions SET state = 'cancelled', cancelled_at = ?, cancelled_by = ? WHERE id = ?`, stamp(w.now), w.alice, w.deletion)
			}
			out, err := w.purger.Purge(context.Background(), w.deletion)
			if err != nil || out != spacedeletion.OutcomeEnded {
				t.Fatalf("outcome %v, err %v", out, err)
			}
			w.untouched()
			if w.scalar(`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?)`, w.target) == 0 {
				t.Fatal("records were removed")
			}
			if w.kb.stashed != 0 {
				t.Fatal("the files were set aside")
			}
		})
	}
}

func TestAWorkingFolderOfAConversationIsReleasedBeforeTheFilesAndItsRowsGoWithTheSpace(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	f := &folders{}
	w.purger.SetWorkingFolders(f)
	w.requestTarget()
	w.backupAt(w.now)
	agentIDs++
	conv := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, ?) RETURNING id`, w.one, w.alice, agentIDs)
	copyOf := func(space, generation int64) int64 {
		id := w.scalar(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready) VALUES (?, ?, ?, ?, 'c', 1) RETURNING id`,
			conv, space, generation, fmt.Sprintf("Folder%d", space))
		w.exec(`INSERT INTO cli_file_manifest (copy_id, path, version, sha256, size, mtime) VALUES (?, 'a.md', 'v', 's', 1, 1)`, id)
		return id
	}
	copyOf(w.target, w.gen)
	copyOf(w.keep, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.keep))
	agent := func(space int64, scope string) {
		agentIDs++
		other := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, ?) RETURNING id`, w.one, w.alice, agentIDs)
		var spaceID any
		if scope == "space" {
			spaceID = space
		}
		w.exec(`INSERT INTO conversation_agents (conversation_id, scope, space_id, name, title, instructions, skills_mode) VALUES (?, ?, ?, 'Agent', 'Title', 'Be kind', 'all')`,
			other, scope, spaceID)
	}
	agent(w.target, "space")
	agent(w.keep, "space")
	agent(w.target, "user")

	f.failures = 1
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err == nil || out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedFilesNotRemoved {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.state() != spacedeletion.StatePurging || w.kb.stashed != 0 {
		t.Fatalf("state %s, stashed %d: the files went before the folders were released", w.state(), w.kb.stashed)
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.one, w.target)); err != nil || w.scalar(`SELECT count(*) FROM spaces WHERE id = ?`, w.target) != 1 {
		t.Fatalf("the space went before its folders were released: %v", err)
	}

	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if !slices.Equal(f.released, []int64{w.target}) {
		t.Fatalf("released = %v", f.released)
	}
	if n := w.scalar(`SELECT count(*) FROM cli_file_copies WHERE space_id = ?`, w.target); n != 0 {
		t.Fatalf("%d copies left", n)
	}
	if n := w.scalar(`SELECT count(*) FROM cli_file_manifest WHERE copy_id NOT IN (SELECT id FROM cli_file_copies)`); n != 0 {
		t.Fatalf("%d manifest rows left", n)
	}
	if w.scalar(`SELECT count(*) FROM cli_file_copies WHERE space_id = ?`, w.keep) != 1 || w.scalar(`SELECT count(*) FROM cli_file_manifest`) != 1 {
		t.Fatal("another space's working folder was touched")
	}
	if n := w.scalar(`SELECT count(*) FROM conversation_agents WHERE scope = 'space' AND space_id = ?`, w.target); n != 0 {
		t.Fatalf("%d agents of the space left", n)
	}
	if w.scalar(`SELECT count(*) FROM conversation_agents WHERE scope = 'space' AND space_id = ?`, w.keep) != 1 || w.scalar(`SELECT count(*) FROM conversation_agents WHERE scope = 'user'`) != 1 {
		t.Fatal("another agent was removed")
	}
	assertNothingLeft(t, w, w.target, w.gen)
}

func TestTheJobLogsOnceWhenItsWorkspaceHasNoAdminToArmItFor(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND role = 'admin'`, w.one)
	for range 3 {
		if err := w.purger.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(logs.String(), "has no admin"); n != 1 {
		t.Fatalf("%d log lines: %s", n, logs.String())
	}
	if strings.Contains(logs.String(), "Alice") || strings.Contains(logs.String(), "Team") {
		t.Fatalf("the log names someone: %s", logs.String())
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'space.purge'`) != 0 {
		t.Fatal("a job was armed with no admin")
	}
}

func TestABackupThatStartedBeforeTheRequestDoesNotOpenTheGate(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	requested := w.now.Add(-48 * time.Hour)
	w.backupRun(requested.Add(-time.Hour), requested.Add(time.Hour))
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupPending {
		t.Fatalf("a backup that began before the request: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.writeStatus(backup.Status{LastAttempt: w.now.Add(-time.Hour), LastSuccess: requested.Add(time.Hour), At: "02:00"})
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupPending {
		t.Fatalf("a newer attempt that has not succeeded: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.backupRun(requested.Add(time.Hour), requested.Add(2*time.Hour))
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("a backup that began after the request: %v", out)
	}
}

func TestAnHourlyBackupOpensTheGateWhileTheNextOneRuns(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	requested := w.now.Add(-48 * time.Hour)
	running := backup.Status{LastAttempt: w.now.Add(-time.Minute), LastSuccess: w.now.Add(-2 * time.Minute), At: "02:00", EverySeconds: 3600}

	running.LastSuccessStarted = requested.Add(-time.Minute)
	w.writeStatus(running)
	if out := w.purge(); out != spacedeletion.OutcomeBlocked || w.blocked() != spacedeletion.BlockedBackupPending {
		t.Fatalf("the last success began before the request: %v, %q", out, w.blocked())
	}
	w.untouched()

	running.LastSuccessStarted = requested.Add(time.Minute)
	w.writeStatus(running)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("a success that began after the request, with the next backup running: %v, %q", out, w.blocked())
	}
}

func TestThePurgeLeavesAnAccountPurgesRecordOfAHeldRewriteOfTheSpace(t *testing.T) {
	w := newWorld(t, time.Minute, 500)
	w.requestTarget()
	w.backupAt(w.now.Add(-time.Minute))
	gen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.target)
	w.exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (?, '2026-01-01T00:00:00.000Z', '2026-01-15T00:00:00.000Z')`, w.bob)
	w.exec(`INSERT INTO purge_held_rewrites (user_id, space_id, space_generation, workspace_id, workspace_created_at)
		SELECT ?, ?, ?, id, created_at FROM workspaces WHERE id = ?`, w.bob, w.target, gen, w.one)
	if out := w.purge(); out != spacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM purge_held_rewrites WHERE user_id = ? AND space_id = ?`, w.bob, w.target) != 1 {
		t.Fatal("the space's purge took the account purge's record of its held rewrite")
	}
}
