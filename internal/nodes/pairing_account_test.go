package nodes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/nodereport"
)

const accountRoute = "/node/pair/account"

func (f *fixture) ask(code string, user int, remote string, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.request("POST", accountRoute, fmt.Sprintf(`{"code":%q}`, code), user, remote, headers...)
}

func (f *fixture) email(user int) string {
	f.t.Helper()
	var email string
	if err := f.raw.QueryRow(`SELECT email FROM users WHERE id=?`, user).Scan(&email); err != nil {
		f.t.Fatal(err)
	}
	return email
}

func TestACodeSaysItsOwnAccountWhoeverAsksAndIsNotUsed(t *testing.T) {
	f := newFixture(t)
	code := f.code(2)
	want := fmt.Sprintf(`{"account":%q}`, f.email(2)) + "\n"
	for _, asker := range []int{0, 1, 2} {
		w := f.ask(code, asker, "192.0.2.2:1")
		if w.Code != 200 || w.Body.String() != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("asked by %d: %d %s %v", asker, w.Code, w.Body, w.Header())
		}
	}
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.2:1"); w.Code != 201 {
		t.Fatalf("asking used the code: %d", w.Code)
	}
}

func TestEveryBadCodeGetsTheSameAnswer(t *testing.T) {
	f := newFixture(t)
	used, expired, disabled, leaving, renewed := f.code(1), f.code(1), f.code(2), f.code(2), f.code(2)
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, used), 0, "192.0.2.9:1"); w.Code != 201 {
		t.Fatal(w.Code)
	}
	unknown := f.ask(testPairCode(), 0, "192.0.2.2:1")
	if unknown.Code != 404 {
		t.Fatalf("unknown: %d", unknown.Code)
	}
	refused := func(name, code string) {
		t.Helper()
		if w := f.ask(code, 0, "192.0.2.3:1"); w.Code != unknown.Code || w.Body.String() != unknown.Body.String() {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	refused("used", used)
	refused("malformed", "x")
	refused("lower case", strings.ToLower(expired))
	mustExec(t, f.raw, `UPDATE node_pairings SET expires_at=1 WHERE user_id=1`)
	refused("expired", expired)
	mustExec(t, f.raw, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=2`)
	refused("disabled account", disabled)
	mustExec(t, f.raw, `UPDATE users SET disabled_at=NULL WHERE id=2`)
	mustExec(t, f.raw, `UPDATE node_pairings SET identity='ffffffffffffffffffffffffffffffff' WHERE user_id=2`)
	refused("another identity", renewed)
	mustExec(t, f.raw, `UPDATE node_pairings SET identity=(SELECT cli_identity FROM users WHERE id=2) WHERE user_id=2`)
	if w := f.ask(leaving, 0, "192.0.2.4:1"); w.Code != 200 {
		t.Fatalf("the account is back: %d", w.Code)
	}
	mustExec(t, f.raw, `INSERT INTO account_deletions(user_id,requested_at,purge_at) VALUES(2,'2026-01-01T00:00:00Z','2026-02-01T00:00:00Z')`)
	refused("account being deleted", leaving)
}

func TestAskingForAnAccountIsLimitedApartFromPairing(t *testing.T) {
	f := newFixture(t)
	code := f.code(1)
	for i := range 15 {
		for _, origin := range []string{"https://other.example", "https://taskto.example", ""} {
			if w := f.ask(code, 1, "192.0.2.2:1", "Origin", origin); w.Code != 404 {
				t.Fatalf("browser request %d from %q: %d %s", i, origin, w.Code, w.Body)
			}
		}
	}
	for i := range 10 {
		if w := f.ask(testPairCode(), 0, "192.0.2.2:1"); w.Code != 404 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	for _, body := range []string{`{`, ``, fmt.Sprintf(`{"code":%q}`, code)} {
		if w := f.request("POST", accountRoute, body, 0, "192.0.2.2:1"); w.Code != 429 {
			t.Errorf("%q past the limit: %d", body, w.Code)
		}
	}
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.2:1"); w.Code != 201 {
		t.Fatalf("asking spent the count of pairing: %d", w.Code)
	}
	for _, body := range []string{`null`, `[]`, `{"code":"x","name":"y"}`, `{"code":"` + strings.Repeat("x", 5000) + `"}`} {
		if w := f.request("POST", accountRoute, body, 0, "192.0.2.5:1"); w.Code != 400 {
			t.Errorf("%.40s: %d", body, w.Code)
		}
	}
}

func TestTheComputerReadsACodesAccountFromTheRealRoute(t *testing.T) {
	f := newFixture(t)
	server := httptest.NewServer(f.h)
	defer server.Close()
	code := f.code(1)
	for _, address := range []string{server.URL, server.URL + "/"} {
		found, err := PairingCodeAccount(address, code)
		if err != nil || found != (nodereport.PairingAccount{State: nodereport.CodeValid, Account: f.email(1)}) {
			t.Fatalf("%+v %v", found, err)
		}
	}
	if found, err := PairingCodeAccount(server.URL, testPairCode()); err != nil || found != (nodereport.PairingAccount{State: nodereport.CodeRefused}) {
		t.Fatalf("a bad code: %+v %v", found, err)
	}
}

func TestTheComputerTakesOnlyTheClosedAnswerAboutACode(t *testing.T) {
	hits := 0
	second := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer second.Close()
	const good = `{"account":"a@example.com"}`
	for name, c := range map[string]struct {
		status int
		body   string
		state  string
	}{
		"good":              {200, good, nodereport.CodeValid},
		"bad code":          {404, `{}`, nodereport.CodeRefused},
		"older server":      {405, ``, nodereport.CodeUnsupported},
		"asked too often":   {429, `{}`, ""},
		"server error":      {500, good, ""},
		"created":           {201, good, ""},
		"redirect":          {307, good, ""},
		"another field":     {200, `{"account":"a@example.com","name":"A"}`, ""},
		"field twice":       {200, `{"account":"a@example.com","account":"b@example.com"}`, ""},
		"another case":      {200, `{"Account":"a@example.com"}`, ""},
		"empty":             {200, `{"account":""}`, ""},
		"null":              {200, `{"account":null}`, ""},
		"reversed text":     {200, `{"account":"a\u202e@example.com"}`, ""},
		"control character": {200, `{"account":"a\n@example.com"}`, ""},
		"a sentence":        {200, `{"account":"a@example.com (yours)"}`, ""},
		"too long":          {200, `{"account":"` + strings.Repeat("a", 321) + `"}`, ""},
		"oversize":          {200, good + strings.Repeat(" ", pairReplyLimit), ""},
		"web page":          {200, `<!doctype html>`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", second.URL)
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer server.Close()
			found, err := PairingCodeAccount(server.URL, testPairCode())
			if found.State != c.state || (err == nil) != (c.state != "") {
				t.Fatalf("%+v %v", found, err)
			}
			if err != nil && strings.Contains(err.Error(), testPairCode()) {
				t.Fatalf("the error holds the code: %v", err)
			}
		})
	}
	for _, address := range []string{"http://a.example", "https://u:p@a.example", "https://a.example/x", "file:///x", second.URL + "?x=1"} {
		if _, err := PairingCodeAccount(address, testPairCode()); err == nil {
			t.Errorf("%s was asked", address)
		}
	}
	if _, err := PairingCodeAccount(second.URL, "x"); err == nil || hits != 0 {
		t.Fatalf("a malformed code or a redirect was sent on: %v, %d requests", err, hits)
	}
}
