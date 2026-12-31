package server

import (
	"database/sql"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/cliaccounts"
)

func TestSavingThePolicyOwesTheStopsOfTheTurnsItRefuses(t *testing.T) {
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) { o.CLIAccounts = cliaccounts.New(sqlDB, cliaccounts.Off, nil) })
	for item, ws := range map[string]int64{"mine": s.one, "theirs": s.two} {
		s.exec(`INSERT INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, launches, state, created_at)
			VALUES ('gone', ?, ?, ?, ?, 1, 'claude', 'default', 'claude.1', 1, 1, 'started', 1)`, item, item, s.alice.id, ws)
	}
	body := agentPolicyBody(0, func(b map[string]any) { b["denied_classes"] = []string{"external"} })
	if code, got := s.browser(s.alice.cookie, http.MethodPut, s.agentPolicyPath(s.one), body); code != http.StatusOK {
		t.Fatalf("save = %d %v", code, got)
	}
	if n := s.scalar(`SELECT count(*) FROM unattended_turns WHERE item = 'mine' AND stop_reason <> ''`); n != 1 {
		t.Fatal("the policy was saved without the stop")
	}
	if n := s.scalar(`SELECT count(*) FROM unattended_turns WHERE item = 'theirs' AND stop_reason <> ''`); n != 0 {
		t.Fatal("another workspace's turn was stopped")
	}
}
