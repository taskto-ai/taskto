package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func (s *stack) invoicesPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/usage-invoices%s", ws, tail)
}

func (s *stack) invoiceAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'usage_invoice_changed'`)
}

func TestOnlyAnAdminSessionReadsOrWritesInvoices(t *testing.T) {
	s := newStack(t)
	s.priced(s.one)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "", nil},
		{http.MethodPut, "/2026-12/openai", map[string]any{"amount": "5"}},
		{http.MethodDelete, "/2026-12/openai", nil},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.invoicesPath(s.one, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.invoicesPath(s.one, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.invoicesPath(s.two, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.invoicesPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if got := s.scalar(`SELECT count(*) FROM usage_invoices`); got != 0 || s.invoiceAudits() != 0 {
		t.Fatalf("a refused request left %d invoices and %d audit rows", got, s.invoiceAudits())
	}
}

func TestAnAdminRecordsComparesAndRemovesAnInvoiceAndNoOtherReplyShowsIt(t *testing.T) {
	s := newStack(t)
	s.refused(s.alice.cookie, http.MethodPut, s.invoicesPath(s.one, "/2026-12/openai"), map[string]any{"amount": "5"}, http.StatusConflict, "usage_invoice_no_prices")
	s.priced(s.one)
	s.priced(s.two)
	month := s.scalarText(`SELECT strftime('%Y-%m', 'now')`)
	s.spend(s.one, s.bob.id, "gpt-x", "workspace_key", 3_000_000)
	s.spend(s.one, s.bob.id, "gpt-x", "personal_provider", 40_000_000)
	if err := s.cap(s.one, s.bob.id, "1"); err != nil {
		t.Fatal(err)
	}
	estimateBefore := fmt.Sprint(s.mustGet(s.alice.cookie, s.pricesPath(s.one, "/estimate")))
	mineBefore := fmt.Sprint(s.mustGet(s.bob.cookie, s.budgetsPath(s.one, "/me")))
	overviewBefore := fmt.Sprint(s.mustGet(s.alice.cookie, s.budgetsPath(s.one, "")))

	path := s.invoicesPath(s.one, "/"+month+"/openai")
	code, row := s.browser(s.alice.cookie, http.MethodPut, path, map[string]any{"amount": "4.25"})
	invoice, _ := row["invoice"].(map[string]any)
	if code != http.StatusOK || row["estimated_cost"] != "3" || row["difference"] != "1.25" || invoice["amount"] != "4.25" || invoice["currency"] != "USD" || row["lower_bound"] != false {
		t.Fatalf("put = %d %v", code, row)
	}
	for _, bad := range []any{map[string]any{"amount": 4.25}, map[string]any{"amount": "1e2"}, map[string]any{"amount": "1.0000001"}, map[string]any{}} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPut, path, bad); code != http.StatusBadRequest {
			t.Errorf("%v = %d", bad, code)
		}
	}
	s.refused(s.alice.cookie, http.MethodPut, s.invoicesPath(s.one, "/2999-01/openai"), map[string]any{"amount": "1"}, http.StatusBadRequest, "usage_invoice_month")
	s.refused(s.alice.cookie, http.MethodGet, s.invoicesPath(s.one, "?from=2999-01"), nil, http.StatusBadRequest, "usage_invoice_range")

	rec := s.request(http.MethodGet, s.invoicesPath(s.one, "?from="+month+"&to="+month), nil, sameOrigin(s.alice.cookie))
	report := decode(rec)
	rows, _ := report["rows"].([]any)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || report["currency"] != "USD" || len(rows) != 1 {
		t.Fatalf("report = %d %v", rec.Code, report)
	}
	if got := rows[0].(map[string]any); got["engine"] != "openai" || got["difference"] != "1.25" || id(got["priced_turns"]) != 1 {
		t.Fatalf("row = %v", got)
	}

	_, other := s.browser(s.alice.cookie, http.MethodGet, s.invoicesPath(s.two, "?from="+month+"&to="+month), nil)
	if len(other["rows"].([]any)) != 0 {
		t.Fatalf("workspace two sees workspace one's invoice: %v", other)
	}
	s.refused(s.alice.cookie, http.MethodDelete, s.invoicesPath(s.two, "/"+month+"/openai"), nil, http.StatusNotFound, "usage_invoice_not_found")
	if got := s.scalar(`SELECT count(*) FROM usage_invoices WHERE workspace_id = ?`, s.one); got != 1 {
		t.Fatalf("a delete through workspace two left %d invoices in workspace one", got)
	}

	for name, now := range map[string]map[string]any{
		"the estimate":  s.mustGet(s.alice.cookie, s.pricesPath(s.one, "/estimate")),
		"a member":      s.mustGet(s.bob.cookie, s.budgetsPath(s.one, "/me")),
		"the overview":  s.mustGet(s.alice.cookie, s.budgetsPath(s.one, "")),
		"the price tab": s.mustGet(s.alice.cookie, s.pricesPath(s.one, "")),
	} {
		if holdsValue(now, "4.25") || holdsKey(now, "invoice") {
			t.Errorf("%s shows the invoice: %v", name, now)
		}
	}
	if got := fmt.Sprint(s.mustGet(s.alice.cookie, s.pricesPath(s.one, "/estimate"))); got != estimateBefore {
		t.Errorf("the estimate changed:\n%s\n%s", estimateBefore, got)
	}
	if got := fmt.Sprint(s.mustGet(s.bob.cookie, s.budgetsPath(s.one, "/me"))); got != mineBefore {
		t.Errorf("a member's view changed:\n%s\n%s", mineBefore, got)
	}
	if got := fmt.Sprint(s.mustGet(s.alice.cookie, s.budgetsPath(s.one, ""))); got != overviewBefore {
		t.Errorf("the overview changed:\n%s\n%s", overviewBefore, got)
	}

	rec = s.request(http.MethodDelete, path, nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body)
	}
	s.refused(s.alice.cookie, http.MethodDelete, path, nil, http.StatusNotFound, "usage_invoice_not_found")
	if got := s.invoiceAudits(); got != 2 {
		t.Fatalf("%d audit rows, want a save and a delete", got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'usage_invoice_changed' ORDER BY id LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if held := decodedDetails(t, details); holdsValue(held, "4.25") || holdsValue(held, "openai") || holdsKey(held, "amount") || holdsKey(held, "engine") {
		t.Fatalf("the audit row holds the amount or the engine: %s", details)
	}
}

func holdsValue(v any, want string) bool {
	switch x := v.(type) {
	case string:
		return x == want
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64) == want
	case map[string]any:
		for _, item := range x {
			if holdsValue(item, want) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if holdsValue(item, want) {
				return true
			}
		}
	}
	return false
}

func holdsKey(v any, fragment string) bool {
	switch x := v.(type) {
	case map[string]any:
		for key, item := range x {
			if strings.Contains(key, fragment) || holdsKey(item, fragment) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if holdsKey(item, fragment) {
				return true
			}
		}
	}
	return false
}

func decodedDetails(t *testing.T, details string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(details), &out); err != nil {
		t.Fatalf("details are not an object: %s", details)
	}
	return out
}

func (s *stack) mustGet(cookie, path string) map[string]any {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodGet, path, nil)
	if code != http.StatusOK {
		s.t.Fatalf("GET %s = %d %v", path, code, body)
	}
	return body
}

func (s *stack) scalarText(q string, args ...any) string {
	s.t.Helper()
	var v string
	if err := s.db.QueryRow(q, args...).Scan(&v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func (s *stack) cap(ws, user int64, amount string) error {
	s.t.Helper()
	code, reply := s.browser(s.alice.cookie, http.MethodPut, s.budgetsPath(ws, fmt.Sprintf("/people/%d", user)), map[string]any{"amount": amount})
	if code != http.StatusOK {
		return fmt.Errorf("cap = %d %v", code, reply)
	}
	return nil
}
