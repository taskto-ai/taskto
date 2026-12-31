package workspacedeletion_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/unattended"
	"taskto.ai/taskto/internal/workspacedeletion"
)

func (w *world) names(q string, args ...any) []string {
	w.t.Helper()
	rows, err := w.db.Query(q, args...)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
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

func (w *world) tables() []string {
	return w.names(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
}

func (w *world) columns(table string) []string {
	return w.names(fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, table))
}

type foreignKey struct{ child, parent, action string }

func (w *world) foreignKeys() []foreignKey {
	w.t.Helper()
	var out []foreignKey
	for _, table := range w.tables() {
		rows, err := w.db.Query(fmt.Sprintf(`SELECT "table", on_delete FROM pragma_foreign_key_list('%s')`, table))
		if err != nil {
			w.t.Fatal(err)
		}
		for rows.Next() {
			fk := foreignKey{child: table}
			if err := rows.Scan(&fk.parent, &fk.action); err != nil {
				w.t.Fatal(err)
			}
			out = append(out, fk)
		}
		if err := rows.Err(); err != nil {
			w.t.Fatal(err)
		}
		_ = rows.Close()
	}
	return out
}

func cascadeFrom(roots []string, keys []foreignKey) map[string]bool {
	reached := map[string]bool{}
	for _, r := range roots {
		reached[r] = true
	}
	for changed := true; changed; {
		changed = false
		for _, fk := range keys {
			if fk.action == "CASCADE" && reached[fk.parent] && !reached[fk.child] {
				reached[fk.child] = true
				changed = true
			}
		}
	}
	return reached
}

var ownedKeys = []string{"workspace_id", "space_id", "conversation_id", "integration_id", "app_id", "board_id", "collection_id", "scim_group_id", "routine_id"}

var removedByCode = map[string]string{
	"node_turns":          "the purge deletes a workspace's turns that have ended and been confirmed stopped, and waits for the rest",
	"node_tool_approvals": "the cascade of the turns the purge deletes",
	"unattended_turns":    "the purge deletes a workspace's turns that ended, and waits for the rest",
	"purge_anonymized":    "the space purge deletes it with the space",
}

var keptOnPurpose = map[string]string{
	"workspace_deletions": "the ledger of the deletion itself",
	"purge_held_rewrites": "an account purge's own record of a held space it rewrote, by the workspace's creation time, kept until that purge ends",
	"removals_outbox":     "a queue the server's commit hook empties into the removals log in the transaction that fills it, so the purge's own member removals are recorded there and nothing is left",
}

func TestEveryTableKeyedByTheWorkspaceIsRemovedByTheCascadeOrByTheCodeOrKeptOnPurpose(t *testing.T) {
	w := newWorld(t, options{})
	keys := w.foreignKeys()
	fromWorkspace := cascadeFrom([]string{"workspaces"}, keys)
	for _, table := range w.tables() {
		columns := w.columns(table)
		keyed := false
		for _, c := range ownedKeys {
			keyed = keyed || slices.Contains(columns, c)
		}
		if !keyed || fromWorkspace[table] {
			continue
		}
		if removedByCode[table] == "" && keptOnPurpose[table] == "" {
			t.Errorf("%s is keyed by a workspace or a space, no cascade from the workspace reaches it, and the purge neither removes it nor lists why it keeps it", table)
		}
	}
	for table := range removedByCode {
		if !slices.Contains(w.tables(), table) {
			t.Errorf("listed table %s is not in the schema", table)
		}
		if fromWorkspace[table] {
			t.Errorf("%s is listed as removed by code but the cascade reaches it", table)
		}
	}
	for table := range keptOnPurpose {
		if !slices.Contains(w.tables(), table) {
			t.Errorf("kept table %s is not in the schema", table)
		}
	}
}

func TestNoRowThatBlocksTheWorkspaceRowCanSurviveTheCascade(t *testing.T) {
	w := newWorld(t, options{})
	keys := w.foreignKeys()
	fromWorkspace := cascadeFrom([]string{"workspaces"}, keys)
	for _, fk := range keys {
		if fk.action == "CASCADE" || fk.action == "SET NULL" || !fromWorkspace[fk.parent] {
			continue
		}
		if !fromWorkspace[fk.child] {
			t.Errorf("%s refers to %s (%s), which goes with the workspace, and nothing of the workspace removes %s", fk.child, fk.parent, fk.action, fk.child)
		}
	}
}

func (w *world) countKeyedBy(table, column string, id int64) int64 {
	w.t.Helper()
	return w.scalar(fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s = ?`, table, column), id)
}

func (w *world) leftovers(workspace int64, spaces []int64) []string {
	w.t.Helper()
	var left []string
	for _, table := range w.tables() {
		columns := w.columns(table)
		if table == "workspace_deletions" || table == "removals_outbox" {
			continue
		}
		if slices.Contains(columns, "workspace_id") {
			if n := w.countKeyedBy(table, "workspace_id", workspace); n != 0 {
				left = append(left, fmt.Sprintf("%s: %d rows with workspace_id", table, n))
			}
		}
		if slices.Contains(columns, "space_id") {
			for _, sp := range spaces {
				if n := w.countKeyedBy(table, "space_id", sp); n != 0 {
					left = append(left, fmt.Sprintf("%s: %d rows of space %d", table, n, sp))
				}
			}
		}
	}
	return left
}

func TestAfterAPurgeNoTableHoldsARowOfTheWorkspaceOrItsSpacesAndNoFileIsLeft(t *testing.T) {
	w := newWorld(t, options{})
	spaces := w.allSpaces(w.target)
	seeded := 0
	for _, table := range w.tables() {
		if slices.Contains(w.columns(table), "workspace_id") && w.countKeyedBy(table, "workspace_id", w.target) > 0 {
			seeded++
		}
	}
	if seeded < 19 {
		t.Fatalf("only %d tables with a workspace_id are seeded: the walk would prove little", seeded)
	}
	w.requestTarget()
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if left := w.leftovers(w.target, spaces); len(left) != 0 {
		t.Fatalf("rows of the purged workspace are left:\n%s", strings.Join(left, "\n"))
	}
	marker := string(filepath.Separator) + "workspaces" + string(filepath.Separator) + fmt.Sprint(w.target)
	err := filepath.WalkDir(w.dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(path+string(filepath.Separator), marker+string(filepath.Separator)) {
			t.Errorf("a file of the purged workspace is left: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w.others()
	if w.countKeyedBy("conversations", "workspace_id", w.other) != 2 || w.countKeyedBy("notifications", "workspace_id", w.other) != 2 ||
		w.countKeyedBy("agent_usage_daily", "workspace_id", w.other) != 1 || w.countKeyedBy("provider_accounts", "workspace_id", w.other) != 1 ||
		w.countKeyedBy("usage_prices", "workspace_id", w.other) != 1 || w.countKeyedBy("scim_groups", "workspace_id", w.other) != 1 {
		t.Fatal("the other workspace lost rows")
	}
}

func TestTheRuntimesConversationsOfTheWorkspaceAreCleanedAndOnlyThose(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if got := w.agent.purgedIDs(); !slices.Equal(got, []int64{101, 102}) {
		t.Fatalf("the runtime purged conversations %v, want 101 and 102 and none of the other workspace's", got)
	}
	if n := w.scalar(`SELECT count(*) FROM purge_cleanups WHERE kind = 'agent_conversation'`); n != 0 {
		t.Fatalf("%d cleanups are left", n)
	}
}

func TestAnAgentRuntimeThatIsDownDelaysItsCleanupAndNotThePurge(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.agent.down = errors.New("the sidecar is off")
	providers := filepath.Join(w.dir, "agent", "providers.json")
	if err := os.MkdirAll(filepath.Dir(providers), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(providers, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if n := w.scalar(`SELECT count(*) FROM purge_cleanups WHERE kind = 'agent_conversation'`); n != 2 {
		t.Fatalf("%d agent cleanups are waiting, want 2", n)
	}
	if _, err := os.Stat(providers); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the runtime's providers file was not rebuilt after the workspace's accounts went: %v", err)
	}
	w.agent.down = nil
	if err := w.cleanups.RunCleanups(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.agent.purgedIDs(); !slices.Equal(got, []int64{101, 102}) {
		t.Fatalf("purged %v after the runtime came back", got)
	}
	if n := w.scalar(`SELECT count(*) FROM purge_cleanups`); n != 0 {
		t.Fatalf("%d cleanups are left", n)
	}
}

func TestWhatWritersAddWhileTheWorkspaceIsSuspendedGoesWithItAndNoAccountDoes(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	dave := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dave@example.com', 'Dave', 'x') RETURNING id`)
	released := 0
	w.folders.onRelease = func(int64) {
		released++
		if released != 1 {
			return
		}
		w.exec(`INSERT INTO memberships (workspace_id, user_id, role, source) VALUES (?, ?, 'member', 'scim')`, w.target, dave)
		w.exec(`INSERT INTO invites (workspace_id, token_hash, email, role, created_by, expires_at) VALUES (?, 'late', 'late@example.com', 'member', ?, '2027-01-01T00:00:00.000Z')`, w.target, w.bob)
		w.exec(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Late group')`, w.target)
		w.exec(`INSERT INTO audit_events (workspace_id, actor_id, action) VALUES (?, ?, 'invite_created')`, w.target, w.bob)
		w.exec(`INSERT INTO notifications (user_id, workspace_id, kind) VALUES (?, ?, 'card_assigned')`, dave, w.target)
		w.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 777, 'late')`, w.target, dave)
	}
	spaces := w.allSpaces(w.target)
	if out := w.purge(); out != workspacedeletion.OutcomeMore {
		t.Fatalf("outcome = %v, a space made by a writer must be purged before the workspace row goes", out)
	}
	spaces = append(spaces, w.allSpaces(w.target)...)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if left := w.leftovers(w.target, spaces); len(left) != 0 {
		t.Fatalf("what the writers added is left:\n%s", strings.Join(left, "\n"))
	}
	if w.scalar(`SELECT count(*) FROM users WHERE id = ?`, dave) != 1 {
		t.Fatal("the account of a member added by a writer was removed")
	}
	if got := w.agent.purgedIDs(); !slices.Contains(got, 777) {
		t.Fatalf("the late conversation was not cleaned in the runtime: %v", got)
	}
}

func TestACountOfWhatEveryPassRemovedIsInTheAuditEvent(t *testing.T) {
	w := newWorld(t, options{batch: 1, slice: time.Nanosecond})
	w.requestTarget()
	w.backupAt(w.now)
	for range 200 {
		if w.purge() == workspacedeletion.OutcomePurged {
			break
		}
	}
	if w.state() != workspacedeletion.StatePurged {
		t.Fatalf("state = %s", w.state())
	}
	if details := w.text(`SELECT details FROM audit_events WHERE action = 'workspace_purged'`); !strings.Contains(details, `"conversations":2`) || !strings.Contains(details, `"audit_events":2`) {
		t.Fatalf("details = %s", details)
	}
}

func TestACloudFileReadListIsRemovedInBatchesOfItsOwnBeforeItsConversations(t *testing.T) {
	w := newWorld(t, options{batch: 1, slice: time.Nanosecond})
	reads := w.scalar(`SELECT count(*) FROM conversation_file_reads WHERE conversation_id IN (SELECT id FROM conversations WHERE workspace_id = ?)`, w.target)
	if reads == 0 {
		t.Fatal("the target has no read to remove: the test proves nothing")
	}
	w.requestTarget()
	w.backupAt(w.now)
	for range 200 {
		if w.purge() == workspacedeletion.OutcomePurged {
			break
		}
	}
	if w.state() != workspacedeletion.StatePurged {
		t.Fatalf("state = %s", w.state())
	}
	if got := w.scalar(`SELECT coalesce(json_extract(purge_removed, '$.conversation_file_reads'), 0) FROM workspace_deletions WHERE workspace_id = ?`, w.target); got != reads {
		t.Fatalf("%d reads removed by their own batches, want %d: the rest went in a conversation's cascade", got, reads)
	}
}

func (w *world) cascadeOnly() []string {
	w.t.Helper()
	keys := w.foreignKeys()
	roots := append([]string{"spaces"}, workspacedeletion.BatchedTables()...)
	handled := cascadeFrom(roots, keys)
	var out []string
	for table := range cascadeFrom([]string{"workspaces"}, keys) {
		if !handled[table] && table != "workspaces" {
			out = append(out, table)
		}
	}
	slices.Sort(out)
	return out
}

var cascadeOnlyOnPurpose = []string{
	"adoption_settings", "agent_policies", "agent_policy_group_models", "chat_preferences", "cli_accounts", "cli_expiry", "cli_member_modes", "cli_shared_accounts",
	"cli_switch_queue", "cli_workspace_modes", "conversation_child_aborts", "desks", "dictation_settings", "directory_connections",
	"dismissed_releases", "gallery_reviews", "gallery_votes", "home_built_ins", "integration_connection_tokens",
	"integration_connections", "integration_cursors", "integration_mailbox_refusals", "integration_mailbox_stalls", "integration_secrets", "integrations",
	"invites", "legal_hold_releases", "legal_holds", "memberships", "memory_settings", "node_workspaces", "notification_email_prefs",
	"notification_email_settings", "organization_workspaces", "personal_keys", "provider_accounts", "provider_listed_models",
	"routines", "scim_group_members", "scim_group_roles", "scim_groups", "scim_role_grants", "scim_role_holds", "scim_tokens",
	"search_settings", "setup_checklist_dismissed", "setup_checklist_skipped", "space_deletions", "speech_settings",
	"starter_pack_applications", "starter_pack_items", "usage_invoices", "usage_price_versions", "usage_prices", "workspace_audit_retention", "workspace_audit_retention_passes",
	"workspace_key_users", "workspace_keys",
}

func TestOnlyTablesOfTheSizeOfAConfigurationAreLeftForTheFinalCascade(t *testing.T) {
	w := newWorld(t, options{})
	got := w.cascadeOnly()
	for _, table := range got {
		if !slices.Contains(cascadeOnlyOnPurpose, table) {
			t.Errorf("%s is removed only by the workspace row's cascade: batch it in the purge if it can grow with use, or list it as small", table)
		}
	}
	for _, table := range cascadeOnlyOnPurpose {
		if !slices.Contains(got, table) {
			t.Errorf("%s is listed as left to the cascade but it is not", table)
		}
	}
}

func TestEveryBatchedTableIsEmptyForTheWorkspaceBeforeItsRowIsDeleted(t *testing.T) {
	w := newWorld(t, options{})
	w.unattendedTurn(w.target, "t1", "ended")
	w.unattendedTurn(w.other, "t2", "ended")
	w.requestTarget()
	w.backupAt(w.now)
	type check struct{ table, from, where string }
	checks := []check{
		{"conversation_file_reads", "conversation_file_reads", "conversation_id IN (SELECT id FROM conversations WHERE workspace_id = ?1)"},
		{"conversations", "conversations", "workspace_id = ?1"},
		{"email_deliveries", "email_deliveries", "notification_id IN (SELECT id FROM notifications WHERE workspace_id = ?1)"},
		{"push_deliveries", "push_deliveries", "notification_id IN (SELECT id FROM notifications WHERE workspace_id = ?1)"},
		{"notifications", "notifications", "workspace_id = ?1"},
		{"agent_usage_daily", "agent_usage_daily", "workspace_id = ?1"},
		{"agent_activity_daily", "agent_activity_daily", "workspace_id = ?1"},
		{"routine_runs", "routine_runs", "routine_id IN (SELECT id FROM routines WHERE workspace_id = ?1)"},
		{"routine_agent_calls", "routine_agent_calls", "routine_id IN (SELECT id FROM routines WHERE workspace_id = ?1)"},
		{"unattended_turns", "unattended_turns", "workspace_id = ?1"},
		{"scim_users", "scim_users", "workspace_id = ?1"},
		{"access_tokens", "access_tokens", "workspace_id = ?1"},
		{"usage_budget_reservations", "usage_budget_reservations", "workspace_id = ?1"},
		{"usage_budget_alerts", "usage_budget_alerts", "workspace_id = ?1"},
		{"usage_budgets", "usage_budgets", "workspace_id = ?1"},
		{"usage_group_budgets", "usage_group_budgets", "workspace_id = ?1"},
		{"memory_notes", "memory_notes", "workspace_id = ?1"},
		{"integration_events", "integration_events", "integration_id IN (SELECT id FROM integrations WHERE workspace_id = ?1)"},
		{"integration_messages", "integration_messages", "integration_id IN (SELECT id FROM integrations WHERE workspace_id = ?1)"},
		{"audit_events", "audit_events", "workspace_id = ?1"},
	}
	queries := map[string]string{}
	for _, c := range checks {
		queries[c.table] = "SELECT count(*) FROM " + c.from + " WHERE " + c.where
	}
	for _, table := range workspacedeletion.BatchedTables() {
		if queries[table] == "" {
			t.Fatalf("batched table %s has no check here", table)
		}
	}
	if len(queries) != len(workspacedeletion.BatchedTables()) {
		t.Fatalf("%d checks for %d batched tables", len(queries), len(workspacedeletion.BatchedTables()))
	}
	before := map[string]int64{}
	for table, q := range queries {
		before[table] = w.scalar(q, w.other)
		if table != "integration_events" && table != "integration_messages" && table != "audit_events" && w.scalar(q, w.target) == 0 {
			t.Fatalf("%s has no row to remove: the test proves nothing", table)
		}
	}
	checked := false
	w.hooks.afterFiles = func() {
		w.hooks.afterFiles = nil
		checked = true
		for table, q := range queries {
			if n := w.scalar(q, w.target); n != 0 {
				t.Errorf("%d rows of %s are left for the final delete", n, table)
			}
			if w.scalar(q, w.other) != before[table] {
				t.Errorf("%s of the other workspace changed", table)
			}
		}
	}
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if !checked {
		t.Fatal("the check never ran")
	}
}

func (w *world) childAbort(workspace int64) {
	w.t.Helper()
	w.exec(`INSERT INTO conversation_child_aborts (child_id, owner_id, workspace_id, agent_id, submission, generation, folder) VALUES (1, ?, ?, 1, 1, 1, 'f')`, w.bob, workspace)
}

func TestAChildTurnStillToBeAbortedKeepsTheWorkspaceUntilItIsAborted(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.childAbort(w.target)
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err != nil || out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCleanupsPending {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 || w.scalar(`SELECT count(*) FROM conversation_child_aborts WHERE workspace_id = ?`, w.target) != 1 {
		t.Fatal("the workspace or the abort went before the child was stopped")
	}
	if _, err := os.Stat(filepath.Join(w.dir, "workspaces", fmt.Sprint(w.target))); errors.Is(err, os.ErrNotExist) {
		t.Fatal("the workspace's files went before the child was stopped")
	}
	w.exec(`DELETE FROM conversation_child_aborts WHERE workspace_id = ?`, w.target)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	w.assertGone()
}

func (w *world) unattendedTurn(workspace int64, turn, state string) {
	w.t.Helper()
	w.exec(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, state, created_at, ended_at)
		VALUES ('errand', ?, ?, ?, ?, ?, 'claude', 'default', 'claude.1', 1, ?, 1, CASE WHEN ? = 'ended' THEN 2 END)`, turn, turn, w.bob, workspace, 900+workspace, state, state)
}

func TestAnUnattendedTurnNotConfirmedStoppedKeepsTheWorkspace(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.unattendedTurn(w.target, "t1", "started")
	w.unattendedTurn(w.target, "t2", "ended")
	w.unattendedTurn(w.other, "t3", "started")
	out, err := w.purger.Purge(context.Background(), w.deletion)
	if err != nil || out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCleanupsPending {
		t.Fatalf("outcome %v, err %v, blocked %q", out, err, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 {
		t.Fatal("the workspace went while a turn may still run")
	}
	w.exec(`UPDATE unattended_turns SET state = 'ended', ended_at = 2 WHERE turn = 't1'`)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM unattended_turns WHERE workspace_id = ?`, w.target) != 0 || w.scalar(`SELECT count(*) FROM unattended_turns`) != 1 {
		t.Fatal("the purge kept its own records or took another workspace's")
	}
}

func TestAnAbortOfAnotherWorkspaceDoesNotKeepThePurge(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.childAbort(w.other)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM conversation_child_aborts WHERE workspace_id = ?`, w.other) != 1 {
		t.Fatal("the other workspace's abort went")
	}
}

func TestAConversationMadeAfterItsBatchIsCleanedBeforeTheWorkspaceRowGoes(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.hooks.afterFiles = func() {
		w.hooks.afterFiles = nil
		w.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 777, 'late')`, w.target, w.bob)
	}
	if out := w.purge(); out != workspacedeletion.OutcomeMore {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 || w.scalar(`SELECT count(*) FROM conversations WHERE agent_id = 777`) != 1 {
		t.Fatal("the workspace went with a conversation the batch had not cleaned")
	}
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if got := w.agent.purgedIDs(); !slices.Contains(got, 777) {
		t.Fatalf("the late conversation was not cleaned in the runtime: %v", got)
	}
	w.assertGone()
}

func TestAComputerThatWasUnpairedNoLongerKeepsThePurge(t *testing.T) {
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
	w.exec(`UPDATE nodes SET removed_at = ? WHERE id = ?`, w.now.UnixMilli(), node)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("after the computer was unpaired: %v", out)
	}
	if w.scalar(`SELECT count(*) FROM node_turns WHERE workspace_id = ?`, w.target) != 0 {
		t.Fatal("a turn of the workspace is left")
	}
	w.assertGone()
}

func (w *world) declareGone() {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if n, err := unattended.DeclareGone(context.Background(), tx, func(string) unattended.Kind { return nil }, w.now); err != nil || n != 1 {
		w.t.Fatalf("declared %d, err %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func TestAPurgeNamesTheTurnsOfAWorkerThatCantConfirm(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.unattendedTurn(w.target, "t1", "started")
	w.hooks.workerAway = true
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCLIWorkerAway {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	if w.scalar(`SELECT count(*) FROM workspaces WHERE id = ?`, w.target) != 1 || w.scalar(`SELECT count(*) FROM unattended_turns WHERE state = 'started'`) != 1 {
		t.Fatal("the purge settled the turn or went on by itself")
	}
	w.hooks.workerAway = false
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCleanupsPending {
		t.Fatalf("with a worker that answers: outcome %v, blocked %q", out, w.blocked())
	}
	w.declareGone()
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
	if w.scalar(`SELECT count(*) FROM unattended_gone_stops`) != 1 {
		t.Fatal("the stop owed to a worker that comes back went with the workspace")
	}
}

type noComputers struct{}

func (noComputers) Node(context.Context, int64, int64, int64) (clifiles.Worker, cliowner.Account, error) {
	return nil, cliowner.Account{}, clifiles.ErrNodeGone
}

func TestAWorkspaceWithFoldersOfARemovedWorkerIsPurgedAfterTheDeclaration(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.folders.real = clifiles.New(clifiles.Options{DB: w.db, Spaces: access.New(w.db, nil), Knowledge: w.kb, Nodes: noComputers{}})
	w.exec(`INSERT INTO cli_file_copies (conversation_id, space_id, generation, folder, base_commit, ready)
		SELECT c.id, s.id, s.generation, s.name, '', 1 FROM conversations c JOIN spaces s ON s.workspace_id = c.workspace_id AND s.kind = 'shared'`)
	kept := w.scalar(`SELECT count(*) FROM cli_file_copies WHERE space_id = ?`, w.keep)
	w.unattendedTurn(w.target, "t1", "started")
	w.hooks.workerAway = true
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCLIWorkerAway {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	w.declareGone()
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v, blocked %q", out, w.blocked())
	}
	if n := w.scalar(`SELECT count(*) FROM cli_file_copies`); n != kept || kept == 0 {
		t.Fatalf("%d copies are left, want the other workspace's %d", n, kept)
	}
}

func TestAWorkerThatIsAwayHoldsBackOnlyAPurgeWithItsTurns(t *testing.T) {
	w := newWorld(t, options{})
	w.requestTarget()
	w.backupAt(w.now)
	w.hooks.workerAway = true
	w.unattendedTurn(w.other, "t1", "started")
	w.childAbort(w.target)
	if out := w.purge(); out != workspacedeletion.OutcomeBlocked || w.blocked() != workspacedeletion.BlockedCleanupsPending {
		t.Fatalf("outcome %v, blocked %q", out, w.blocked())
	}
	w.exec(`DELETE FROM conversation_child_aborts`)
	if out := w.purge(); out != workspacedeletion.OutcomePurged {
		t.Fatalf("outcome = %v", out)
	}
}
