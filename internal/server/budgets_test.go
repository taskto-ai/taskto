package server

import (
	"fmt"
	"net/http"
	"testing"
)

func (s *stack) budgetsPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/budgets%s", ws, tail)
}

func (s *stack) budgetAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_budget_changed'`)
}

func (s *stack) priced(ws int64) {
	s.t.Helper()
	body := map[string]any{
		"version": 0, "currency": "USD", "effective_from": "",
		"prices": []any{map[string]any{"engine": "openai", "model": "gpt-x", "input": "1", "output": "2", "cache_read": nil, "cache_write": nil}},
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(ws, ""), body); code != http.StatusOK {
		s.t.Fatalf("prices = %d %v", code, reply)
	}
}

func (s *stack) spend(ws, user int64, model, funding string, input int64) {
	s.t.Helper()
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, strftime('%Y-%m-%d', 'now'), 'agent', 'openai', ?, ?, ?, 0, 1)`, user, ws, model, funding, input)
}

func TestOnlyAnAdminSessionSetsOrListsBudgets(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "", nil},
		{http.MethodPut, "/default", map[string]any{"amount": "5"}},
		{http.MethodDelete, "/default", nil},
		{http.MethodPut, fmt.Sprintf("/people/%d", s.bob.id), map[string]any{"amount": "5"}},
		{http.MethodDelete, fmt.Sprintf("/people/%d", s.bob.id), nil},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.budgetsPath(s.one, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.budgetsPath(s.one, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.budgetsPath(s.two, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.budgetsPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if code, reply := s.api(token, http.MethodGet, s.budgetsPath(s.one, "/me"), nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("a token reached /me: %d %v", code, reply)
	}
	s.refused("", http.MethodGet, s.budgetsPath(s.one, "/me"), nil, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.budgetsPath(s.two, "/me"), nil, http.StatusNotFound, "workspace_not_found")
	if got := s.scalar(`SELECT count(*) FROM usage_budgets`); got != 0 || s.budgetAudits() != 0 {
		t.Fatalf("a refused request left %d caps and %d audit rows", got, s.budgetAudits())
	}
}

func TestAnAdminSetsAndClearsCapsAuditedAndSeesOnlyTheirWorkspace(t *testing.T) {
	s := newStack(t)
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"amount": "5"}, http.StatusConflict, "budget_no_prices")
	s.priced(s.one)
	s.spend(s.one, s.bob.id, "gpt-x", "workspace_key", 500_000)
	s.spend(s.one, s.bob.id, "unpriced-model", "workspace_key", 9_000_000)
	s.spend(s.one, s.bob.id, "gpt-x", "personal_provider", 9_000_000)

	code, view := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"amount": "5"})
	if code != http.StatusOK || view["default"] != "5" || view["currency"] != "USD" || view["resets"] == "" {
		t.Fatalf("default = %d %v", code, view)
	}
	code, view = s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, fmt.Sprintf("/people/%d", s.bob.id)), map[string]any{"amount": "1.5"})
	if code != http.StatusOK {
		t.Fatalf("person's cap = %d %v", code, view)
	}
	var bob, carol map[string]any
	for _, p := range view["people"].([]any) {
		row := p.(map[string]any)
		switch id(row["user_id"]) {
		case s.bob.id:
			bob = row
		case s.carol.id:
			carol = row
		}
	}
	if bob["cap"] != "1.5" || bob["effective_cap"] != "1.5" || bob["spent"] != "0.5" || id(bob["priced_turns"]) != 1 || id(bob["unpriced_turns"]) != 1 {
		t.Fatalf("bob = %v", bob)
	}
	if carol["cap"] != nil || carol["effective_cap"] != "5" || carol["spent"] != "0" {
		t.Fatalf("carol = %v", carol)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_budget_changed' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); got != 2 {
		t.Fatalf("%d audit rows", got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_budget_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); holdsValue(held, "1.5") || holdsKey(held, "amount") {
		t.Fatalf("the audit row holds the amount: %s", details)
	}

	code, other := s.browser(s.alice.cookie, http.MethodGet, s.budgetsPath(s.two, ""), nil)
	if code != http.StatusOK || other["default"] != nil || other["currency"] != "USD" {
		t.Fatalf("workspace two shows workspace one's caps: %d %v", code, other)
	}
	for _, p := range other["people"].([]any) {
		row := p.(map[string]any)
		if row["cap"] != nil || row["spent"] != "0" {
			t.Fatalf("workspace two's row = %v", row)
		}
		if id(row["user_id"]) != s.alice.id {
			t.Fatalf("workspace two lists %v", row)
		}
	}

	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"amount": "-1"}, http.StatusBadRequest, "budget_cap_invalid")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"amount": "1.0000001"}, http.StatusBadRequest, "budget_cap_invalid")
	s.priced(s.two)
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.two, fmt.Sprintf("/people/%d", s.bob.id)), map[string]any{"amount": "1"}, http.StatusNotFound, "budget_member_unknown")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/people/x"), map[string]any{"amount": "1"}, http.StatusNotFound, "budget_member_unknown")
	if got := s.budgetAudits(); got != 2 {
		t.Fatalf("%d audit rows after the refusals", got)
	}

	code, view = s.browser(s.alice.cookie, http.MethodDelete, s.budgetsPath(s.one, fmt.Sprintf("/people/%d", s.bob.id)), nil)
	if code != http.StatusOK {
		t.Fatalf("clear = %d %v", code, view)
	}
	for _, p := range view["people"].([]any) {
		row := p.(map[string]any)
		if id(row["user_id"]) == s.bob.id && (row["cap"] != nil || row["effective_cap"] != "5") {
			t.Fatalf("bob after clearing = %v", row)
		}
	}
	if got := s.budgetAudits(); got != 3 {
		t.Fatalf("%d audit rows after clearing", got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, s.budgetsPath(s.one, fmt.Sprintf("/people/%d", s.bob.id)), nil); code != http.StatusOK || s.budgetAudits() != 3 {
		t.Fatalf("clearing nothing recorded %d rows", s.budgetAudits())
	}
}

func TestAMemberReadsOnlyTheirOwnCapAndSpend(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	s.spend(s.one, s.bob.id, "gpt-x", "workspace_key", 400_000)
	s.spend(s.one, s.carol.id, "gpt-x", "workspace_key", 900_000)
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, fmt.Sprintf("/people/%d", s.bob.id)), map[string]any{"amount": "1"}); code != http.StatusOK {
		t.Fatalf("set = %d %v", code, reply)
	}
	code, mine := s.browser(s.bob.cookie, http.MethodGet, s.budgetsPath(s.one, "/me"), nil)
	if code != http.StatusOK || mine["cap"] != "1" || mine["spent"] != "0.4" || mine["remaining"] != "0.6" || mine["currency"] != "USD" || id(mine["priced_turns"]) != 1 || mine["cap_source"] != "person" {
		t.Fatalf("bob = %d %v", code, mine)
	}
	for key := range mine {
		switch key {
		case "currency", "month", "resets", "cap", "spent", "remaining", "priced_turns", "unpriced_turns", "cap_source":
		default:
			t.Fatalf("the reply carries %q", key)
		}
	}
	code, theirs := s.browser(s.carol.cookie, http.MethodGet, s.budgetsPath(s.one, "/me"), nil)
	if code != http.StatusOK || theirs["cap"] != nil || theirs["remaining"] != nil || theirs["spent"] != "0.9" {
		t.Fatalf("carol = %d %v", code, theirs)
	}
}

func TestAnAdminExemptsAPersonFromTheDefaultCapAndItIsAudited(t *testing.T) {
	s := newStack(t)
	person := s.budgetsPath(s.one, fmt.Sprintf("/people/%d", s.bob.id))
	s.refused(s.alice.cookie, http.MethodPut, person, map[string]any{"unlimited": true}, http.StatusConflict, "budget_no_prices")
	s.priced(s.one)
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"amount": "5"}); code != http.StatusOK {
		t.Fatalf("default = %d %v", code, reply)
	}
	s.refused(s.bob.cookie, http.MethodPut, person, map[string]any{"unlimited": true}, http.StatusForbidden, "admin_only")
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.one, "/default"), map[string]any{"unlimited": true}, http.StatusBadRequest, "budget_cap_invalid")
	s.refused(s.alice.cookie, http.MethodPut, person, map[string]any{"unlimited": true, "amount": "1"}, http.StatusBadRequest, "budget_cap_invalid")
	s.priced(s.two)
	s.refused(s.alice.cookie, http.MethodPut, s.budgetsPath(s.two, fmt.Sprintf("/people/%d", s.bob.id)), map[string]any{"unlimited": true}, http.StatusNotFound, "budget_member_unknown")
	if got := s.budgetAudits(); got != 1 {
		t.Fatalf("%d audit rows after the refusals, want only the default's", got)
	}

	code, view := s.browser(s.alice.cookie, http.MethodPut, person, map[string]any{"unlimited": true})
	if code != http.StatusOK {
		t.Fatalf("exempt = %d %v", code, view)
	}
	find := func(view map[string]any) map[string]any {
		for _, p := range view["people"].([]any) {
			if row := p.(map[string]any); id(row["user_id"]) == s.bob.id {
				return row
			}
		}
		t.Fatal("bob isn't listed")
		return nil
	}
	if bob := find(view); bob["unlimited"] != true || bob["cap"] != nil || bob["effective_cap"] != nil {
		t.Fatalf("bob = %v", bob)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_budget_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); held["unlimited"] != true || holdsValue(held, "5") || holdsKey(held, "amount") {
		t.Fatalf("details = %s", details)
	}
	code, mine := s.browser(s.bob.cookie, http.MethodGet, s.budgetsPath(s.one, "/me"), nil)
	if code != http.StatusOK || mine["cap"] != nil || mine["remaining"] != nil {
		t.Fatalf("bob's own view = %d %v", code, mine)
	}

	code, view = s.browser(s.alice.cookie, http.MethodDelete, person, nil)
	if bob := find(view); code != http.StatusOK || bob["unlimited"] != false || bob["effective_cap"] != "5" {
		t.Fatalf("after clearing = %d %v", code, bob)
	}
}
