package workspacedeletion_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/accountdeletion"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/schedule"
	"taskto.ai/taskto/internal/spacedeletion"
	"taskto.ai/taskto/internal/workspacedeletion"
)

const stampFormat = "2006-01-02T15:04:05.000Z"

func stamp(t time.Time) string { return t.UTC().Format(stampFormat) }

type files struct {
	*knowledge.Store
	failures int
}

type hooks struct {
	afterFiles func()
	workerAway bool
}

func (f *files) StashSpace(sp access.Space) error {
	if f.failures > 0 {
		f.failures--
		return errors.New("the disk refused")
	}
	return f.Store.StashSpace(sp)
}

type folders struct {
	onRelease func(space int64)
	real      *clifiles.Service
}

func (f *folders) ReleaseSpace(ctx context.Context, space, generation int64) error {
	if f.onRelease != nil {
		f.onRelease(space)
	}
	if f.real != nil {
		return f.real.ReleaseSpace(ctx, space, generation)
	}
	return nil
}

type sidecar struct {
	mu      sync.Mutex
	retired []int64
	purged  []int64
	down    error
}

func (f *sidecar) Conversations(context.Context) ([]agentrt.ConversationInfo, error) { return nil, nil }

func (f *sidecar) RetireConversation(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return f.down
	}
	f.retired = append(f.retired, id)
	return nil
}

func (f *sidecar) PurgeConversation(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return f.down
	}
	f.purged = append(f.purged, id)
	return nil
}

func (f *sidecar) purgedIDs() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.purged)
	slices.Sort(out)
	return out
}

type world struct {
	t        *testing.T
	db       *sql.DB
	dir      string
	now      time.Time
	kb       *files
	folders  *folders
	agent    *sidecar
	cleanups *accountdeletion.Service
	hooks    *hooks
	purger   *workspacedeletion.Purger
	svc      *workspacedeletion.Service
	sched    *schedule.Service
	alice    int64
	bob      int64
	carol    int64
	setup    int64
	target   int64
	other    int64
	teamOne  int64
	teamTwo  int64
	keep     int64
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
	var err error
	dbtest.Apart(func() { err = w.db.QueryRow(q, args...).Scan(&v) })
	if err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return v.String
}

type options struct {
	batch int
	slice time.Duration
}

func newWorld(t *testing.T, o options) *world {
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
	if o.batch == 0 {
		o.batch = 500
	}
	if o.slice == 0 {
		o.slice = time.Minute
	}
	w := &world{t: t, db: d, dir: dir, now: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return w.now }
	w.kb = &files{Store: knowledge.New(dir, knowledge.Options{})}
	w.folders = &folders{}
	w.hooks = &hooks{}
	w.sched = schedule.New(d, access.New(d, nil), schedule.Options{Clock: clock})
	spaces := spacedeletion.NewPurger(spacedeletion.PurgeOptions{
		DB: d, DataDir: dir, Scheduler: w.sched, Knowledge: w.kb, WorkingFolders: w.folders, Clock: clock, Batch: o.batch, Slice: o.slice,
	})
	w.agent = &sidecar{}
	w.cleanups = accountdeletion.New(accountdeletion.Options{
		DB: d, DataDir: dir, Scheduler: w.sched, Clock: clock,
		Agent: func(context.Context) (conversations.Purger, error) { return w.agent, nil },
	})
	w.purger = workspacedeletion.NewPurger(workspacedeletion.PurgeOptions{
		DB: d, DataDir: dir, Scheduler: w.sched, Spaces: spaces, Cleanups: w.cleanups, WorkerAway: func(context.Context) bool { return w.hooks.workerAway }, Clock: clock, Batch: o.batch, Slice: o.slice,
		RemoveAll: func(path string) error {
			err := os.RemoveAll(path)
			if w.hooks.afterFiles != nil {
				w.hooks.afterFiles()
			}
			return err
		},
	})
	if err := w.purger.Attach(); err != nil {
		t.Fatal(err)
	}
	w.svc = workspacedeletion.New(d, 24*time.Hour).WithClock(clock)
	w.alice = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('alice@example.com', 'Alice', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.carol = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('carol@example.com', 'Carol', 'x') RETURNING id`)
	w.setup = w.scalar(`INSERT INTO workspaces (name, is_setup) VALUES ('Setup', 1) RETURNING id`)
	w.target = w.scalar(`INSERT INTO workspaces (name) VALUES ('Doomed') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Other') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin'), (?, ?, 'admin'), (?, ?, 'member'), (?, ?, 'member'), (?, ?, 'admin')`,
		w.setup, w.alice, w.target, w.bob, w.target, w.carol, w.other, w.bob, w.other, w.carol)
	w.teamOne = w.shared(w.target, "Team one")
	w.teamTwo = w.shared(w.target, "Team two")
	w.keep = w.shared(w.other, "Keep")
	for _, sp := range []int64{w.teamOne, w.teamTwo, w.keep} {
		w.seed(sp)
	}
	for _, sp := range w.allSpaces(w.target) {
		w.files(sp)
	}
	w.files(w.keep)
	w.integration(w.target, w.teamOne, "aa")
	w.integration(w.other, w.keep, "bb")
	w.workspaceRows(w.target, 100)
	w.workspaceRows(w.other, 200)
	for _, ws := range []int64{w.target, w.other} {
		w.exec(`INSERT INTO workspace_audit_retention (workspace_id, keep_days, version, updated_at, updated_by) VALUES (?, 60, 1, ?, ?)`, ws, stamp(w.now), w.alice)
		w.exec(`INSERT INTO workspace_audit_retention_passes (workspace_id, finished_version) VALUES (?, 1)`, ws)
	}
	w.exec(`INSERT INTO audit_events (workspace_id, actor_id, action) VALUES (?, ?, 'invite_created'), (?, ?, 'invite_created'), (?, ?, 'invite_created'), (?, ?, 'invite_created')`,
		w.target, w.bob, w.target, w.bob, w.other, w.bob, w.setup, w.alice)
	return w
}

func (w *world) shared(workspace int64, name string) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, workspace, name)
}

func (w *world) allSpaces(workspace int64) []int64 {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT id FROM spaces WHERE workspace_id = ? ORDER BY id`, workspace)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func (w *world) seed(space int64) {
	w.t.Helper()
	if w.text(`SELECT kind FROM spaces WHERE id = ?`, space) == "shared" {
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.carol)
	}
	gen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)
	var board int64
	if w.text(`SELECT kind FROM spaces WHERE id = ?`, space) == "private" {
		board = w.scalar(`SELECT id FROM boards WHERE space_id = ?`, space)
	} else {
		board = w.scalar(`INSERT INTO boards (space_id, kind, name) VALUES (?, 'team', 'Board') RETURNING id`, space)
	}
	for i := range 3 {
		w.exec(`INSERT INTO cards (board_id, title, col, rank) VALUES (?, 'Card', 'todo', ?)`, board, fmt.Sprintf("a%d", i))
	}
	for i := range 3 {
		doc := w.scalar(`INSERT INTO search_docs (space_id, path, version, markdown, title) VALUES (?, ?, 'v', 1, 'T') RETURNING id`,
			space, fmt.Sprintf("doc%d.md", i))
		w.exec(`INSERT INTO search_chunks (doc_id, seq, text, vector) VALUES (?, 0, 'text', X'00')`, doc)
	}
	collection := w.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration)
		VALUES (?, ?, 'notes', 1, '{"fields":{},"scope":"all"}') RETURNING id`, space, gen)
	for range 3 {
		record := w.scalar(`INSERT INTO records (collection_id, data, declared) VALUES (?, '{}', 1) RETURNING id`, collection)
		w.exec(`INSERT INTO record_history (record_id, collection_id, op, data, version, via) VALUES (?, ?, 'create', '{}', 1, 'api')`, record, collection)
	}
}

func (w *world) integration(workspace, space int64, tag string) {
	w.t.Helper()
	integration := w.scalar(`INSERT INTO integrations (workspace_id, public_id, provider, name, display_name, mode, max_amount_minor, currencies)
		VALUES (?, ?, 'stripe', 'pay', 'Pay', 'test', 100, '["USD"]') RETURNING id`, workspace, fmt.Sprintf("%032s", tag))
	app := w.scalar(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'Shop', '{}') RETURNING id`, space)
	record := w.scalar(`INSERT INTO records (collection_id, data, declared) VALUES ((SELECT id FROM record_collections WHERE app_id = ?), '{}', 1) RETURNING id`, app)
	w.exec(`INSERT INTO integration_refs (token, integration_id, app_id, record_id, slot, amount_minor, currency) VALUES (?, ?, ?, ?, 'pay', 100, 'USD')`,
		fmt.Sprintf("%032s", tag), integration, app, record)
	w.exec(`INSERT INTO app_integration_approvals (app_id, slot, kind, contract_hash, contract, integration_id, status, decided_at)
		VALUES (?, 'pay', 'payment', ?, '{}', ?, 'approved', ?)`, app, fmt.Sprintf("%064s", tag), integration, stamp(w.now))
}

func (w *world) workspaceRows(ws, agentBase int64) {
	w.t.Helper()
	w.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, 'one'), (?, ?, ?, 'two')`,
		ws, w.bob, agentBase+1, ws, w.carol, agentBase+2)
	w.exec(`INSERT INTO conversation_file_reads (conversation_id, ref, source, retrieved_at) SELECT id, 'drive:1:' || id, 'Drive', '2026-12-01T00:00:00.000Z' FROM conversations WHERE workspace_id = ?`, ws)
	w.exec(`INSERT INTO notifications (user_id, workspace_id, kind) VALUES (?, ?, 'card_assigned'), (?, ?, 'card_assigned')`, w.bob, ws, w.carol, ws)
	w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, turns) VALUES (?, ?, '2026-12-01', 'cli', 'claude', 'm', 3)`, w.bob, ws)
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, '2026-12-01', 'tool', 'read', 2)`, w.bob, ws)
	w.exec(`INSERT INTO invites (workspace_id, token_hash, email, role, created_by, expires_at) VALUES (?, ?, ?, 'member', ?, '2027-01-01T00:00:00.000Z')`,
		ws, fmt.Sprintf("hash-%d", ws), fmt.Sprintf("new%d@example.com", ws), w.bob)
	w.exec(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Everyone')`, ws)
	w.exec(`INSERT INTO usage_price_versions (workspace_id, version, currency, effective_from) VALUES (?, 1, 'USD', '2026-12-01')`, ws)
	w.exec(`INSERT INTO usage_prices (workspace_id, version, engine, model, input_micro) VALUES (?, 1, 'claude', 'm', 5)`, ws)
	w.exec(`INSERT INTO provider_accounts (workspace_id, name, display_name, kind, base_url, models) VALUES (?, 'main', 'Main', 'openai-compatible', 'https://models.example.test/v1', '[]')`, ws)
	w.exec(`INSERT INTO skills (workspace_id, scope, name, title, description, body) VALUES (?, 'workspace', 'skill', 'Skill', 'd', 'b')`, ws)
	w.exec(`INSERT INTO setup_checklist_dismissed (workspace_id, dismissed_by) VALUES (?, ?)`, ws, w.bob)
	w.exec(`INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (?, 'own')`, ws)
	w.exec(`INSERT INTO desks (user_id, workspace_id, layout) VALUES (?, ?, '{}')`, w.bob, ws)
	w.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash) VALUES (?, ?, 'laptop', ?)`, w.bob, ws, fmt.Sprintf("token-%d", ws))
	routine := w.scalar(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Daily', 'Do it', '{}', 'always') RETURNING id`, ws, w.bob)
	w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, ?, 'done')`, routine, fmt.Sprintf("occ-%d", ws))
	w.exec(`INSERT INTO routine_agent_calls (routine_id, run_id, at) VALUES (?, ?, '2026-12-01T00:00:00.000Z')`, routine, ws)
	w.exec(`INSERT INTO scim_users (workspace_id, user_id, issuer, external_id) VALUES (?, ?, 'https://idp.example.test', ?)`, ws, w.bob, fmt.Sprintf("ext-%d", ws))
	w.exec(`INSERT INTO usage_budgets (workspace_id, user_id, cap_micro) VALUES (?, ?, 5), (?, NULL, 9)`, ws, w.bob, ws)
	w.exec(`INSERT INTO memory_settings (workspace_id, user_id, enabled) VALUES (?, ?, 1)`, ws, w.bob)
	w.exec(`INSERT INTO memory_notes (workspace_id, user_id, text) VALUES (?, ?, 'Prefers tables')`, ws, w.bob)
	w.exec(`INSERT INTO usage_budget_alerts (workspace_id, user_id, month, threshold) VALUES (?, ?, '2026-12', 80)`, ws, w.bob)
	w.exec(`INSERT INTO usage_budget_reservations (workspace_id, user_id, amount, expires_at) VALUES (?, ?, 1, '2027-01-01T00:00:00.000Z')`, ws, w.bob)
	w.exec(`INSERT INTO usage_group_budgets (group_id, workspace_id, cap_micro) SELECT id, workspace_id, 3 FROM scim_groups WHERE workspace_id = ?`, ws)
	session := w.scalar(`INSERT INTO sessions (token_hash, public_id, user_id, expires_at) VALUES (?, ?, ?, '2027-01-01T00:00:00.000Z') RETURNING id`, fmt.Sprintf("session-%d", ws), fmt.Sprintf("public-%d", ws), w.bob)
	subscription := w.scalar(`INSERT INTO push_subscriptions (user_id, session_id, endpoint, p256dh, auth_sealed) VALUES (?, ?, ?, x'01', x'01') RETURNING id`, w.bob, session, fmt.Sprintf("https://push.example.test/%d", ws))
	w.exec(`INSERT INTO email_deliveries (notification_id, next_attempt_at, updated_at) SELECT id, '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z' FROM notifications WHERE workspace_id = ?`, ws)
	w.exec(`INSERT INTO push_deliveries (notification_id, subscription_id, next_attempt_at, updated_at) SELECT id, ?, '2026-12-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z' FROM notifications WHERE workspace_id = ?`, subscription, ws)
}

func (w *world) files(space int64) {
	w.t.Helper()
	root := access.SpaceDir(w.dir, w.workspaceOf(space), space)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.md"), []byte("hello"), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) workspaceOf(space int64) int64 {
	return w.scalar(`SELECT workspace_id FROM spaces WHERE id = ?`, space)
}

func (w *world) request(workspace int64, requestedAt, purgeAfter time.Time) int64 {
	w.t.Helper()
	created := w.text(`SELECT created_at FROM workspaces WHERE id = ?`, workspace)
	return w.scalar(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
		VALUES (?, ?, ?, ?, ?) RETURNING id`, workspace, created, w.alice, stamp(requestedAt), stamp(purgeAfter))
}

func (w *world) requestTarget() {
	w.t.Helper()
	w.deletion = w.request(w.target, w.now.Add(-48*time.Hour), w.now.Add(-time.Hour))
}

func (w *world) backupAt(t time.Time) {
	w.t.Helper()
	w.writeStatus(backup.Status{LastAttempt: t.Add(-time.Second), LastSuccess: t, At: "02:00"})
}

func (w *world) writeStatus(st backup.Status) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Join(w.dir, backup.StatusDir), 0o700); err != nil {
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

func (w *world) hold(workspace int64) int64 {
	w.t.Helper()
	return w.scalar(`INSERT INTO legal_holds (workspace_id, kind, range_from, range_to, placed_by, created_at) VALUES (?, 'audit_range', ?, NULL, ?, ?) RETURNING id`,
		workspace, "2026-01-01T00:00:00.000Z", w.alice, stamp(w.now))
}

func (w *world) release(hold int64) {
	w.t.Helper()
	w.exec(`UPDATE legal_holds SET released_at = ?, released_by = ? WHERE id = ?`, stamp(w.now.Add(time.Minute)), w.alice, hold)
}

func (w *world) state() string {
	return w.text(`SELECT state FROM workspace_deletions WHERE id = ?`, w.deletion)
}

func (w *world) blocked() string {
	return w.text(`SELECT purge_blocked FROM workspace_deletions WHERE id = ?`, w.deletion)
}

func (w *world) purge() workspacedeletion.Outcome {
	w.t.Helper()
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err != nil {
		w.t.Fatalf("purge: %v", err)
	}
	return out
}

func (w *world) untouched() {
	w.t.Helper()
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		w.t.Fatal("the workspace is gone")
	}
	for _, sp := range []int64{w.teamOne, w.teamTwo} {
		if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, sp) != 3 ||
			w.scalar(`SELECT count(*) FROM cards WHERE board_id IN (SELECT id FROM boards WHERE space_id = ?)`, sp) != 3 {
			w.t.Fatalf("space %d lost rows", sp)
		}
		if _, err := os.Stat(access.SpaceDir(w.dir, w.target, sp)); err != nil {
			w.t.Fatalf("space %d lost its files: %v", sp, err)
		}
	}
}

func (w *world) others() {
	w.t.Helper()
	for _, q := range []string{
		`SELECT count(*) FROM workspaces WHERE id = ?`,
		`SELECT count(*) FROM memberships WHERE workspace_id = ?`,
		`SELECT count(*) FROM spaces WHERE workspace_id = ?`,
		`SELECT count(*) FROM audit_events WHERE workspace_id = ?`,
	} {
		for _, ws := range []int64{w.setup, w.other} {
			if w.scalar(q, ws) == 0 {
				w.t.Fatalf("workspace %d lost rows: %s", ws, q)
			}
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM space_members WHERE space_id = ?`,
		`SELECT count(*) FROM cards WHERE board_id IN (SELECT id FROM boards WHERE space_id = ?)`,
		`SELECT count(*) FROM search_chunks WHERE doc_id IN (SELECT id FROM search_docs WHERE space_id = ?)`,
		`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?)`,
		`SELECT count(*) FROM record_history WHERE collection_id IN (SELECT id FROM record_collections WHERE space_id = ?)`,
	} {
		if w.scalar(q, w.keep) == 0 {
			w.t.Fatalf("the other workspace's space lost rows: %s", q)
		}
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.other, w.keep)); err != nil {
		w.t.Fatalf("the other workspace lost its files: %v", err)
	}
	if w.scalar(`SELECT count(*) FROM integrations WHERE workspace_id = ?`, w.other) != 1 ||
		w.scalar(`SELECT count(*) FROM integration_refs WHERE integration_id IN (SELECT id FROM integrations WHERE workspace_id = ?)`, w.other) != 1 ||
		w.scalar(`SELECT count(*) FROM app_integration_approvals WHERE integration_id IN (SELECT id FROM integrations WHERE workspace_id = ?)`, w.other) != 1 {
		w.t.Fatal("the other workspace's integration lost rows")
	}
	if w.scalar(`SELECT count(*) FROM workspace_audit_retention WHERE workspace_id = ?`, w.other) != 1 ||
		w.scalar(`SELECT count(*) FROM workspace_audit_retention_passes WHERE workspace_id = ?`, w.other) != 1 {
		w.t.Fatal("the other workspace's audit retention was removed")
	}
	if w.scalar(`SELECT count(*) FROM users WHERE id IN (?, ?, ?)`, w.alice, w.bob, w.carol) != 3 {
		w.t.Fatal("an account was removed")
	}
	if w.scalar(`SELECT count(*) FROM memberships WHERE user_id = ? AND workspace_id = ?`, w.bob, w.other) != 1 {
		w.t.Fatal("a membership of another workspace was removed")
	}
}

func (w *world) assertGone() {
	w.t.Helper()
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 0 {
		w.t.Fatal("the workspace row is left")
	}
	for _, q := range []string{
		`SELECT count(*) FROM spaces WHERE workspace_id = ?`,
		`SELECT count(*) FROM memberships WHERE workspace_id = ?`,
		`SELECT count(*) FROM audit_events WHERE workspace_id = ?`,
		`SELECT count(*) FROM legal_holds WHERE workspace_id = ?`,
		`SELECT count(*) FROM integrations WHERE workspace_id = ?`,
		`SELECT count(*) FROM scheduled_jobs WHERE workspace_id = ?`,
		`SELECT count(*) FROM workspace_audit_retention WHERE workspace_id = ?`,
		`SELECT count(*) FROM workspace_audit_retention_passes WHERE workspace_id = ?`,
	} {
		if n := w.scalar(q, w.target); n != 0 {
			w.t.Fatalf("%d rows left: %s", n, q)
		}
	}
	for _, sp := range []int64{w.teamOne, w.teamTwo} {
		if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, sp) != 0 ||
			w.scalar(`SELECT count(*) FROM record_collections WHERE space_id = ?`, sp) != 0 ||
			w.scalar(`SELECT count(*) FROM boards WHERE space_id = ?`, sp) != 0 {
			w.t.Fatalf("space %d left rows", sp)
		}
	}
	if _, err := os.Stat(filepath.Join(w.dir, "workspaces", fmt.Sprint(w.target))); !errors.Is(err, os.ErrNotExist) {
		w.t.Fatalf("the workspace's directory is left: %v", err)
	}
}

func TestNothingIsPurgedBeforeItsPurgeAfter(t *testing.T) {
	w := newWorld(t, options{})
	w.deletion = w.request(w.target, w.now.Add(-time.Hour), w.now.Add(time.Hour))
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomeNotDue {
		t.Fatalf("outcome = %v", out)
	}
	if w.state() != workspacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
	w.now = w.now.Add(2 * time.Hour)
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
}

func TestNothingIsPurgedWithoutANewerSuccessfulBackup(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	requested := w.now.Add(-48 * time.Hour)

	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedNoBackupSchedule {
		t.Fatalf("with no schedule: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.backupAt(requested.Add(-time.Hour))
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedBackupPending {
		t.Fatalf("with an older backup: %v, %q", out, w.blocked())
	}
	w.backupAt(requested)
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedBackupPending {
		t.Fatalf("with a backup at the very request time: %v, %q", out, w.blocked())
	}
	w.writeStatus(backup.Status{LastAttempt: requested.Add(-time.Hour), LastSuccess: requested.Add(time.Hour), At: "02:00"})
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedBackupPending {
		t.Fatalf("with a backup that started before the request and ended after it: %v, %q", out, w.blocked())
	}
	w.writeStatus(backup.Status{LastAttempt: w.now, LastSuccess: w.now.Add(-72 * time.Hour), At: "02:00"})
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedBackupPending {
		t.Fatalf("with a backup that started after the request and failed: %v, %q", out, w.blocked())
	}
	if w.state() != workspacedeletion.StateRequested || w.text(`SELECT purge_started_at FROM workspace_deletions WHERE id = ?`, w.deletion) != "" {
		t.Fatal("the purge started")
	}
	if w.text(`SELECT purge_checked_at FROM workspace_deletions WHERE id = ?`, w.deletion) != stamp(w.now) {
		t.Fatal("the pass was not recorded")
	}
	w.untouched()

	if err := os.WriteFile(backup.StatusPath(w.dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedBackupUnreadable {
		t.Fatalf("with an unreadable status: %v, %q", out, w.blocked())
	}
	w.untouched()

	w.backupAt(requested.Add(time.Minute))
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("with a newer backup: %v", out)
	}
	if w.state() != workspacedeletion.StatePurged {
		t.Fatalf("state %s", w.state())
	}
}

func TestNothingIsPurgedUnderALegalHold(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	hold := w.hold(w.target)
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedLegalHold {
		t.Fatalf("under a hold: %v, %q", out, w.blocked())
	}
	if w.state() != workspacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
	w.release(hold)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("after the release: %v", out)
	}
	if w.blocked() != "" {
		t.Fatalf("still blocked: %q", w.blocked())
	}
}

func TestAHoldOnAnotherWorkspaceDoesNotStopThePurge(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.hold(w.other)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	w.others()
}

func TestAHoldPlacedWhilePurgingStopsTheNextSpaceAndResumesAfterTheRelease(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	var hold int64
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released == 1 {
			hold = w.hold(w.target)
		}
	}
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked {
		t.Fatalf("outcome = %v", out)
	}
	if w.state() != workspacedeletion.StatePurging || w.blocked() != workspacedeletion.BlockedLegalHold {
		t.Fatalf("state %s, blocked %q", w.state(), w.blocked())
	}
	if released != 1 {
		t.Fatalf("%d spaces went on after the hold", released-1)
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the workspace was deleted under a hold")
	}
	if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.teamTwo) != 3 {
		t.Fatal("the second space was touched after the hold")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.target, w.teamOne)); err != nil {
		t.Fatalf("the first space's files went under a hold: %v", err)
	}
	w.release(hold)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("after the release: %v", out)
	}
	w.assertGone()
	w.others()
}

func TestACancelledRequestPurgesNothing(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	if out := w.purge(); out != workspacedeletion.OutcomeEnded {
		t.Fatalf("outcome = %v", out)
	}
	w.untouched()
	w.others()
}

func TestAPurgingRequestCannotBeCancelled(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released == 1 {
			w.hold(w.target)
		}
	}
	w.purge()
	if w.state() != workspacedeletion.StatePurging {
		t.Fatalf("state = %s", w.state())
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = w.svc.CancelTx(context.Background(), tx, w.alice, w.target)
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeWorkspaceDeletionPurging {
		t.Fatalf("cancel = %v", err)
	}
	if w.state() != workspacedeletion.StatePurging {
		t.Fatalf("state = %s", w.state())
	}
}

func TestTheSetupWorkspaceIsNeverPurgedEvenFromAHandEditedLedger(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, w.setup)
	w.exec(`UPDATE workspaces SET is_setup = 1 WHERE id = ?`, w.target)
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedSetupWorkspace {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.state() != workspacedeletion.StateRequested {
		t.Fatalf("state = %s", w.state())
	}
	w.untouched()
}

func TestEverySpaceOfTheWorkspaceGoesThroughTheSpacePurge(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	private := w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?`, w.target, w.carol)
	w.seed(private)
	w.files(private)
	released := map[int64]bool{}
	w.folders.onRelease = func(space int64) { released[space] = true }
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	for _, sp := range []int64{w.teamOne, w.teamTwo, private} {
		if !released[sp] {
			t.Fatalf("space %d did not go through the space purge", sp)
		}
	}
	if len(released) != 4 {
		t.Fatalf("%d spaces went through the space purge", len(released))
	}
	if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, private) != 0 {
		t.Fatal("a private space kept rows")
	}
	if _, err := os.Stat(access.SpaceDir(w.dir, w.target, private)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a private space kept its files: %v", err)
	}
}

func TestADeletionThatStopsBeingPurgingMidwayRemovesNothingMore(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released == 1 {
			w.exec(`UPDATE workspace_deletions SET state = 'purged', purged_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
		}
	}
	if out := w.purge(); out != workspacedeletion.OutcomeEnded {
		t.Fatalf("outcome = %v", out)
	}
	if released != 1 || w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatalf("%d spaces released, the workspace went on", released)
	}
	if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.teamTwo) != 3 {
		t.Fatal("the second space was touched")
	}
}

func TestTheSetupWorkspaceIsNotPurgedEvenIfItBecomesTheTargetMidway(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released == 1 {
			w.exec(`UPDATE workspaces SET is_setup = 0 WHERE id = ?`, w.setup)
			w.exec(`UPDATE workspaces SET is_setup = 1 WHERE id = ?`, w.target)
		}
	}
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedSetupWorkspace {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if released != 1 || w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.teamTwo) != 3 {
		t.Fatal("the purge went on")
	}
}

func TestAPurgeThatStopsResumesAndFinishes(t *testing.T) {
	w := newWorld(t, options{batch: 1, slice: time.Nanosecond})
	w.requestTarget()
	w.backupAt(w.now)
	passes := 0
	for {
		passes++
		if passes > 200 {
			t.Fatal("the purge never finished")
		}
		out := w.purge()
		if out == workspacedeletion.OutcomePurged {
			break
		}
		if out != workspacedeletion.OutcomeMore {
			t.Fatalf("outcome = %v", out)
		}
		if w.state() != workspacedeletion.StatePurging {
			t.Fatalf("state = %s", w.state())
		}
		w.others()
	}
	if passes < 3 {
		t.Fatalf("only %d passes: the slice was not used", passes)
	}
	w.assertGone()
	w.others()
}

func TestFilesThatCannotBeRemovedAreRetriedAndKeepTheWorkspace(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.kb.failures = 1
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err == nil || out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedFilesNotRemoved {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the workspace was deleted with its files in place")
	}
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.blocked() != "" {
		t.Fatalf("blocked = %q", w.blocked())
	}
	w.assertGone()
}

func TestAHoldPlacedInsideABatchStopsTheNextBatchOfEveryHeavyTable(t *testing.T) {
	for _, table := range []string{"conversations", "notifications", "audit_events", "agent_usage_daily"} {
		t.Run(table, func(t *testing.T) {
			w := newWorld(t, options{batch: 1})
			w.requestTarget()
			w.backupAt(w.now)
			w.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, turns) VALUES (?, ?, '2026-12-02', 'cli', 'claude', 'm', 1)`, w.bob, w.target)
			w.exec(fmt.Sprintf(`CREATE TRIGGER hold_inside_%[1]s AFTER DELETE ON %[1]s
				WHEN OLD.workspace_id = %[2]d AND NOT EXISTS (SELECT 1 FROM legal_holds WHERE workspace_id = %[2]d)
				BEGIN
					INSERT INTO legal_holds (workspace_id, kind, range_from, placed_by, created_at)
					VALUES (%[2]d, 'audit_range', '2026-01-01T00:00:00.000Z', %[3]d, '%[4]s');
				END`, table, w.target, w.alice, stamp(w.now)))
			before := w.scalar(fmt.Sprintf(`SELECT count(*) FROM %s WHERE workspace_id = ?`, table), w.target)
			out, err := w.purger.Purge(context.Background(), w.deletion)
			if err != nil || out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedLegalHold {
				t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
			}
			if after := w.scalar(fmt.Sprintf(`SELECT count(*) FROM %s WHERE workspace_id = ?`, table), w.target); after != before-1 {
				t.Fatalf("%d rows of %s before, %d after: the batch after the hold ran", before, table, after)
			}
			if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
				t.Fatal("the workspace was deleted under a hold")
			}
		})
	}
}

func TestATurnStillRunningOnAPairedComputerKeepsTheWorkspaceUntilItIsConfirmedEnded(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`INSERT INTO nodes (user_id, identity, credential_hash, name, os, version, address, phrase, expires_at)
		VALUES (?, 'id', x'01', 'n', 'linux', '1', 'a', 'p', 0)`, w.alice)
	node := w.scalar(`SELECT id FROM nodes`)
	w.exec(`DROP TRIGGER node_turns_admit`)
	w.exec(`DROP TRIGGER node_turns_pin`)
	w.exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		VALUES ('t1', 't1', ?, ?, ?, 1, 1, 1, 'claude', 1, 1, 100000, 'nonce-nonce-nonce-nonce')`, node, w.alice, w.target)
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err != nil || out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCleanupsPending {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the workspace was deleted under a running turn")
	}
	if w.text(`SELECT end_kind FROM node_turns WHERE execution = 't1'`) != "revoked" {
		t.Fatal("the removal of the workspace did not end the turn")
	}
	w.exec(`UPDATE node_turns SET stop_confirmed_at = ended_at WHERE execution = 't1'`)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM node_turns WHERE workspace_id = ?`, w.target) != 0 {
		t.Fatal("a turn of the workspace is left")
	}
	w.assertGone()
}

func TestAPurgeRemovesTheWorkspaceAndLeavesTheLedgerTheOtherWorkspacesAndTheAccounts(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	stray := filepath.Join(w.dir, "workspaces", fmt.Sprint(w.target), "stray", "left.bin")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	w.assertGone()
	w.others()
	if w.state() != workspacedeletion.StatePurged || w.text(`SELECT purged_at FROM workspace_deletions WHERE id = ?`, w.deletion) != stamp(w.now) {
		t.Fatal("the ledger row does not say purged")
	}
	if w.scalar(`SELECT count(*) FROM workspace_deletions WHERE id = ?`, w.deletion) != 1 {
		t.Fatal("the ledger row is gone")
	}
	if w.scalar(`SELECT count(*) FROM suspended_workspaces`) != 0 {
		t.Fatal("something is still suspended")
	}
	var details, target, created string
	var ws int64
	err := w.db.QueryRow(`SELECT workspace_id, details, target_id, target_created_at FROM audit_events WHERE action = 'workspace_purged'`).Scan(&ws, &details, &target, &created)
	if err != nil {
		t.Fatal(err)
	}
	if ws != w.setup || target != fmt.Sprint(w.target) {
		t.Fatalf("the event is in workspace %d about %s", ws, target)
	}
	var counts map[string]float64
	if err := json.Unmarshal([]byte(details), &counts); err != nil {
		t.Fatal(err)
	}
	if counts["members"] != 2 || counts["audit_events"] != 2 || counts["integrations"] != 1 || counts["conversations"] != 2 || counts["invites"] != 1 {
		t.Fatalf("details = %v", counts)
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action = 'workspace_purged'`, w.setup) != 1 {
		t.Fatal("the event is not in the setup workspace's log")
	}
}

func TestAPurgedWorkspacesConversationIDsAreNeverGivenAgain(t *testing.T) {
	w := newWorld(t, options{})
	last := w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 9100, 'the newest') RETURNING id`, w.target, w.bob)
	w.requestTarget()
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM conversations WHERE id = ?`, last) != 0 {
		t.Fatal("the purge kept the conversation")
	}
	if next := w.scalar(`SELECT id FROM next_conversation`); next != last+1 {
		t.Fatalf("the next conversation gets id %d, want %d", next, last+1)
	}
}

func TestAPurgedDeletionOrOneForAGoneWorkspaceEndsTheJobAndTouchesNothing(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatal(out)
	}
	if out := w.purge(); out != workspacedeletion.OutcomeEnded {
		t.Fatalf("a second pass = %v", out)
	}
	w.others()
	out, err := w.purger.Purge(context.Background(), 9999)
	if err != nil || out != workspacedeletion.OutcomeEnded {
		t.Fatalf("an unknown deletion = %v, %v", out, err)
	}
}

func TestTheJobPurgesADueRequestOnItsOwnAndLeavesNoJobBehind(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge' AND user_id = ? AND workspace_id = ?`, w.alice, w.setup) != 1 {
		t.Fatal("no job was armed for the operator in the setup workspace")
	}
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge'`) != 1 {
		t.Fatal("a second job was armed")
	}
	w.sched.RunDue(context.Background())
	if w.state() != workspacedeletion.StatePurged {
		t.Fatalf("state = %s", w.state())
	}
	if n := w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge'`); n != 0 {
		t.Fatalf("%d jobs left", n)
	}
	w.assertGone()
	w.others()
}

func TestTheJobSurvivesTheOperatorLeavingAWorkspaceAndIsArmedForAnotherOperator(t *testing.T) {
	w := newWorld(t, options{})
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.setup, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member') ON CONFLICT DO NOTHING`, w.target, w.alice)
	w.requestTarget()
	w.backupAt(w.now)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.target, w.alice)
	w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.setup, w.alice)
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge'`) != 1 {
		t.Fatal("leaving a workspace dropped the job")
	}
	w.exec(`DELETE FROM scheduled_jobs`)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge' AND user_id = ?`, w.bob) != 1 {
		t.Fatal("the job was not armed for the remaining operator")
	}
}

func TestACancelledOrPurgedRequestGetsNoJob(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = ? WHERE id = ?`, stamp(w.now), w.deletion)
	if err := w.purger.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM scheduled_jobs WHERE kind = 'workspace.purge'`) != 0 {
		t.Fatal("a job was armed")
	}
}

func TestAWorkspaceIdUsedAgainUnderAnotherCreationTimeIsNeverPurged(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released == 1 {
			w.exec(`UPDATE workspaces SET created_at = ? WHERE id = ?`, stamp(w.now.Add(-time.Hour)), w.target)
		}
	}
	if out := w.purge(); out != workspacedeletion.OutcomeEnded {
		t.Fatalf("outcome = %v", out)
	}
	if released != 1 || w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatalf("%d spaces released, or the workspace is gone", released)
	}
	if w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, w.teamTwo) != 3 {
		t.Fatal("the second space was touched")
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'workspace_purged'`) != 0 {
		t.Fatal("a purge was recorded")
	}
}

func TestAHoldPlacedAfterTheFilesWentKeepsTheWorkspaceRow(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	var hold int64
	w.hooks.afterFiles = func() {
		w.hooks.afterFiles = nil
		hold = w.hold(w.target)
	}
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedLegalHold {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 || w.state() != workspacedeletion.StatePurging {
		t.Fatalf("the workspace row went under a hold, state %s", w.state())
	}
	if w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'workspace_purged'`) != 0 {
		t.Fatal("a purge was recorded")
	}
	w.release(hold)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("after the release: %v", out)
	}
	w.assertGone()
}

func TestASpaceMadeAfterTheSpacesWentIsPurgedBeforeTheWorkspaceRowGoes(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	var late int64
	w.hooks.afterFiles = func() {
		w.hooks.afterFiles = nil
		late = w.shared(w.target, "Late")
		w.seed(late)
	}
	if out := w.purge(); out != workspacedeletion.OutcomeMore {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 || w.scalar(`SELECT count(*) FROM search_docs WHERE space_id = ?`, late) != 3 {
		t.Fatal("the workspace went with a space that had not been purged")
	}
	released := map[int64]bool{}
	w.folders.onRelease = func(space int64) { released[space] = true }
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if !released[late] {
		t.Fatal("the late space did not go through the space purge")
	}
	w.assertGone()
}

func TestAPassThatFailsForNoNamedReasonSaysSoAndIsRetried(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.exec(`CREATE TRIGGER refuse_workspace_delete BEFORE DELETE ON workspaces BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err == nil || out != workspacedeletion.OutcomeMore {
		t.Fatalf("outcome %v, err %v", out, err)
	}
	if w.blocked() != workspacedeletion.BlockedPurgeFailed || w.state() != workspacedeletion.StatePurging {
		t.Fatalf("state %s, blocked %q", w.state(), w.blocked())
	}
	w.exec(`DROP TRIGGER refuse_workspace_delete`)
	if out := w.purge(); out != workspacedeletion.OutcomePurged || w.blocked() != "" {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	w.assertGone()
}
