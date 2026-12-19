package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) pricesPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/usage-prices%s", ws, tail)
}

func priceBody(version int, input string) map[string]any {
	return map[string]any{
		"version": version, "currency": "USD", "effective_from": "",
		"prices": []any{map[string]any{"engine": "openai", "model": "gpt-x", "input": input, "output": nil, "cache_read": nil, "cache_write": nil}},
	}
}

func (s *stack) priceAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_prices_changed'`)
}

func TestOnlyAnAdminSessionReachesTheUsagePriceRoutes(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	tails := map[string]string{http.MethodGet: "", http.MethodPut: ""}
	for name, cookie := range map[string]string{"bob, a member": s.bob.cookie, "carol, a member": s.carol.cookie} {
		for method := range tails {
			s.refused(cookie, method, s.pricesPath(s.one, ""), priceBody(0, "1"), http.StatusForbidden, "admin_only")
		}
		s.refused(cookie, http.MethodGet, s.pricesPath(s.one, "/estimate"), nil, http.StatusForbidden, "admin_only")
		if got := s.priceAudits(); got != 0 {
			t.Fatalf("%s: %d audit rows for a refused request", name, got)
		}
	}
	s.refused("", http.MethodGet, s.pricesPath(s.one, ""), nil, http.StatusUnauthorized, "not_logged_in")
	s.refused(s.bob.cookie, http.MethodGet, s.pricesPath(s.two, ""), nil, http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodPut, s.pricesPath(s.two, ""), priceBody(0, "1"), http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodGet, s.pricesPath(s.two, "/estimate"), nil, http.StatusNotFound, "workspace_not_found")
	for _, c := range []struct {
		method, tail string
		body         any
	}{{http.MethodGet, "", nil}, {http.MethodPut, "", priceBody(0, "1")}, {http.MethodGet, "/estimate", nil}} {
		if code, reply := s.api(token, c.method, s.pricesPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM usage_price_versions`); got != 0 || s.priceAudits() != 0 {
		t.Fatalf("a refused request left %d versions and %d audit rows", got, s.priceAudits())
	}
}

func TestAnAdminKeepsEachWorkspacesPricesApartAndEveryChangeIsAudited(t *testing.T) {
	s := newStack(t)
	code, made := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(0, "0.075"))
	if code != http.StatusOK || id(made["version"]) != 1 || made["currency"] != "USD" {
		t.Fatalf("first version = %d %v", code, made)
	}
	if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_prices_changed' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); got != 1 {
		t.Fatalf("%d audit rows", got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_prices_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"gpt-x", "openai", "0.075"} {
		if strings.Contains(details, word) {
			t.Fatalf("the audit row holds %q: %s", word, details)
		}
	}

	code, other := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.two, ""), nil)
	if code != http.StatusOK || id(other["version"]) != 0 || len(other["prices"].([]any)) != 0 {
		t.Fatalf("workspace two shows workspace one's table: %d %v", code, other)
	}
	s.refused(s.alice.cookie, http.MethodGet, s.pricesPath(s.two, "?version=1"), nil, http.StatusNotFound, "usage_prices_not_found")
	if code, got := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, "?version=1"), nil); code != http.StatusOK || id(got["version"]) != 1 {
		t.Fatalf("read version 1 = %d %v", code, got)
	}
	s.refused(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, "?version=x"), nil, http.StatusBadRequest, "bad_request")

	s.refused(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(0, "9"), http.StatusConflict, "usage_prices_changed")
	s.refused(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(1, "oops"), http.StatusBadRequest, "usage_prices_price")
	if got := s.priceAudits(); got != 1 {
		t.Fatalf("%d audit rows after two refusals", got)
	}
	if code, second := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(1, "0.1")); code != http.StatusOK || id(second["version"]) != 2 {
		t.Fatalf("second version = %d %v", code, second)
	}
	if got := s.priceAudits(); got != 2 {
		t.Fatalf("%d audit rows after two changes", got)
	}
}

func TestTheEstimateCarriesNoConversationContent(t *testing.T) {
	s := newStack(t)
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, turns)
		VALUES (?, ?, strftime('%Y-%m-%d', 'now'), 'agent', 'openai', 'gpt-x', 'workspace_key', 2000000, 0, 3)`, s.bob.id, s.one)
	if code, _ := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(0, "1.5")); code != http.StatusOK {
		t.Fatal("setting the prices failed")
	}
	code, got := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, "/estimate"), nil)
	people, _ := got["people"].([]any)
	if code != http.StatusOK || len(people) != 1 || got["estimated_cost"] != "3" || got["currency"] != "USD" {
		t.Fatalf("estimate = %d %v", code, got)
	}
	row := people[0].(map[string]any)
	if id(row["user_id"]) != s.bob.id || row["name"] != "Bob" || row["member"] != true || row["estimated_cost"] != "3" {
		t.Fatalf("row = %v", row)
	}
	for key := range row {
		switch key {
		case "user_id", "name", "member", "month", "estimated_cost", "priced_rows", "priced_turns", "unpriced_rows", "unpriced_turns":
		default:
			t.Fatalf("the person's row carries %q", key)
		}
	}
	s.refused(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, "/estimate?from=2026-12&to=2026-01"), nil, http.StatusBadRequest, "usage_range_invalid")
	if code, other := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.two, "/estimate"), nil); code != http.StatusOK || len(other["people"].([]any)) != 0 {
		t.Fatalf("workspace two's estimate shows another workspace's people: %d %v", code, other)
	}
}

func TestASaveWithoutAListOfPricesIsRefusedAndAnEmptyListClearsTheTable(t *testing.T) {
	s := newStack(t)
	if code, _ := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), priceBody(0, "1")); code != http.StatusOK {
		t.Fatal("the first save failed")
	}
	omitted := map[string]any{"version": 1, "currency": "USD", "effective_from": ""}
	null := map[string]any{"version": 1, "currency": "USD", "effective_from": "", "prices": nil}
	s.refused(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), omitted, http.StatusBadRequest, "bad_request")
	s.refused(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), null, http.StatusBadRequest, "bad_request")
	if got := s.scalar(`SELECT count(*) FROM usage_price_versions`); got != 1 || s.priceAudits() != 1 {
		t.Fatalf("a refused save left %d versions and %d audit rows", got, s.priceAudits())
	}
	empty := map[string]any{"version": 1, "currency": "USD", "effective_from": "", "prices": []any{}}
	code, cleared := s.browser(s.alice.cookie, http.MethodPut, s.pricesPath(s.one, ""), empty)
	if code != http.StatusOK || id(cleared["version"]) != 2 || len(cleared["prices"].([]any)) != 0 {
		t.Fatalf("an empty list = %d %v", code, cleared)
	}
}

func TestTheShippedDefaultsPriceUsageAndTheReplySaysWhichRowsUsedThem(t *testing.T) {
	s := newStack(t)
	s.exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns)
		VALUES (?, ?, strftime('%Y-%m-%d', 'now'), 'cli', 'claude', 'claude-opus-5-5', '', 1000000, 1000000, 0, 0, 2)`, s.bob.id, s.one)
	code, table := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, ""), nil)
	defaults, _ := table["defaults"].(map[string]any)
	if code != http.StatusOK || id(table["version"]) != 0 || defaults["currency"] != "USD" || defaults["checked"] == "" || len(defaults["prices"].([]any)) == 0 || len(table["prices"].([]any)) != 0 {
		t.Fatalf("defaults are offered beside an empty table: %d %v", code, table)
	}
	code, got := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.one, "/estimate"), nil)
	priced, _ := got["priced"].([]any)
	if code != http.StatusOK || got["estimated_cost"] != "24" || id(got["default_rows"]) != 1 || len(priced) != 1 {
		t.Fatalf("estimate = %d %v", code, got)
	}
	if row := priced[0].(map[string]any); row["price_source"] != "default" || row["engine"] != "claude" || row["model"] != "claude-opus-5-5" {
		t.Fatalf("priced row = %v", row)
	}
	if code, other := s.browser(s.alice.cookie, http.MethodGet, s.pricesPath(s.two, "/estimate"), nil); code != http.StatusOK || len(other["priced"].([]any)) != 0 {
		t.Fatalf("workspace two's estimate shows another workspace's usage: %d %v", code, other)
	}
}
