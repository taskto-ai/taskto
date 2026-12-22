package nodes

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db/dbtest"
)

type fixture struct {
	t        *testing.T
	s        *Service
	h        http.Handler
	accounts *auth.Service
	raw      *sql.DB
	request  func(method, path, body string, user int, remote string, headers ...string) *httptest.ResponseRecorder
}

func newFixture(t *testing.T) *fixture { return newFixtureHooked(t, nil) }

func newFixtureHooked(t *testing.T, before func(string)) *fixture {
	t.Helper()
	s, d := setup(t)
	raw := d
	for i := 1; i <= 2; i++ {
		token := fmt.Sprintf("session%d", i)
		sum := sha256.Sum256([]byte(token))
		mustExec(t, d, `INSERT INTO sessions(token_hash,user_id,expires_at,public_id) VALUES(?,?,?,?)`, hex.EncodeToString(sum[:]), i, "2099-01-01T00:00:00Z", fmt.Sprintf("id%d", i))
	}
	extraWorkspaces(t, d)
	if before != nil {
		var path string
		if err := d.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
			t.Fatal(err)
		}
		d = hooked(t, path, before)
		s.db = d
	}
	accounts := auth.New(d, authOptions(s))
	mux := http.NewServeMux()
	accounts.Routes(mux)
	s.Routes(mux, accounts)
	h := accounts.ClientAddr(mux)
	f := &fixture{t: t, s: s, h: h, accounts: accounts, raw: raw}
	f.request = func(method, path, body string, user int, remote string, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://taskto.example"+path, strings.NewReader(body))
		r.RemoteAddr = remote
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		if user != 0 {
			r.AddCookie(&http.Cookie{Name: "__Host-taskto_session", Value: fmt.Sprintf("session%d", user), Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		}
		w := httptest.NewRecorder()
		dbtest.Apart(func() { h.ServeHTTP(w, r) })
		return w
	}
	return f
}

func (f *fixture) code(user int) string {
	f.t.Helper()
	w := f.request("POST", "/api/me/nodes/pairing", pairBody, user, "192.0.2.1:1")
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("pairing: %d %v", w.Code, w.Header())
	}
	var p NodePairing
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		f.t.Fatal(err)
	}
	return p.Code
}

func (f *fixture) pair(user int, remote string) PairedNode {
	f.t.Helper()
	body := fmt.Sprintf(`{"code":%q,"name":"laptop","os":"linux","version":"1"}`, f.code(user))
	w := f.request("POST", "/node/pair", body, 0, remote)
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatalf("redeem: %d %s %v", w.Code, w.Body, w.Header())
	}
	var n PairedNode
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func TestPutWorkspacesNeedsAnExplicitList(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	path := fmt.Sprintf("/api/me/nodes/%d/workspaces", n.NodeID)
	if w := f.request("PUT", path, `{"workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("pending: %d", w.Code)
	}
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1,3]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d", w.Code)
	}
	for _, body := range []string{`{}`, `null`, `{"workspaces":null}`, `{"workspaces":[1],"extra":1}`, `{"workspaces":"1"}`, `[]`} {
		if w := f.request("PUT", path, body, 1, "192.0.2.1:1"); w.Code != 400 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	for _, body := range []string{`{"workspaces":[1,1]}`, `{"workspaces":[1,4],"password":"` + testPassword + `"}`, `{"workspaces":[2,2],"password":"` + testPassword + `"}`, `{"workspaces":[0],"password":"` + testPassword + `"}`, `{"workspaces":[-1],"password":"` + testPassword + `"}`} {
		if w := f.request("PUT", path, body, 1, "192.0.2.1:1"); w.Code != 404 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1, 3}) {
		t.Fatalf("an invalid request changed the set: %v", got)
	}
	if w := f.request("PUT", path, `{"workspaces":[3]}`, 2, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("another person: %d", w.Code)
	}
	if w := f.request("PUT", path, `{"workspaces":[3,2],"password":"`+testPassword+`"}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("replace: %d", w.Code)
	}
	if w := f.request("PUT", path, `{"workspaces":[]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("clear: %d", w.Code)
	}
	if got := grants(t, f.s.db, n.NodeID); len(got) != 0 {
		t.Fatalf("grants %v", got)
	}
}

func TestLeavingAWorkspaceDropsItFromTheNode(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1,3]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatal(w.Code)
	}
	mustExec(t, f.s.db, `DELETE FROM memberships WHERE workspace_id=3 AND user_id=1`)
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1}) {
		t.Fatalf("grants %v", got)
	}
}

func TestEveryManagementMethodIsCSRFGuardedAndSessionOnly(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatal(w.Code)
	}
	node := fmt.Sprintf("/api/me/nodes/%d", n.NodeID)
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/me/nodes/pairing", pairBody},
		{"POST", node + "/confirm", `{"password":"` + testPassword + `","workspaces":[1]}`},
		{"PUT", node + "/workspaces", `{"workspaces":[]}`},
		{"DELETE", node, ""},
	} {
		name := c.method + " " + c.path
		if w := f.request(c.method, c.path, c.body, 1, "192.0.2.1:1", "Origin", "https://other.example", "Sec-Fetch-Site", "cross-site"); w.Code != 403 {
			t.Errorf("%s cross-origin: %d", name, w.Code)
		}
		if w := f.request(c.method, c.path, c.body, 0, "192.0.2.1:1"); w.Code != 401 {
			t.Errorf("%s anonymous: %d", name, w.Code)
		}
		if c.body != "" {
			if w := f.request(c.method, c.path, c.body, 1, "192.0.2.1:1", "Content-Type", "text/plain"); w.Code != 415 {
				t.Errorf("%s text/plain: %d", name, w.Code)
			}
		}
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1}) {
		t.Fatalf("a refused request changed the set: %v", got)
	}
	var removed bool
	if err := f.s.db.QueryRow(`SELECT removed_at IS NOT NULL FROM nodes WHERE id=?`, n.NodeID).Scan(&removed); err != nil || removed {
		t.Fatalf("a cross-origin DELETE removed the node: %v %v", removed, err)
	}
	if w := f.request("GET", "/api/me/nodes", "", 0, "192.0.2.1:1"); w.Code != 401 {
		t.Fatalf("anonymous list: %d", w.Code)
	}
}

func TestAListIsOneStateOfEachNodeAndNeverAnotherPersons(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1,3]}`, 1, "192.0.2.1:1"); w.Code != 204 {
			t.Error(w.Code)
		}
	}()
	for range 300 {
		w := f.request("GET", "/api/me/nodes", "", 1, "192.0.2.1:1")
		var list NodeList
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Nodes) != 1 {
			t.Fatalf("%s %v", w.Body, err)
		}
		if got := list.Nodes[0]; got.Confirmed != (len(got.Workspaces) == 2) {
			t.Fatalf("a list mixed two states: %+v", got)
		}
	}
	wg.Wait()
	if w := f.request("GET", "/api/me/nodes", "", 2, "192.0.2.1:1"); w.Code != 200 || strings.Contains(w.Body.String(), "laptop") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("another person's list: %d %s", w.Code, w.Body)
	}
}

func TestAnExpiredPendingNodeIsNotListedBeforeAnySweep(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	if w := f.request("GET", "/api/me/nodes", "", 1, "192.0.2.1:1"); !strings.Contains(w.Body.String(), "laptop") {
		t.Fatal(w.Body)
	}
	base := f.s.now()
	f.s.now = func() time.Time { return base.Add(11 * time.Minute) }
	w := f.request("GET", "/api/me/nodes", "", 1, "192.0.2.1:1")
	if strings.Contains(w.Body.String(), "laptop") {
		t.Fatalf("an expired pending node is listed: %s", w.Body)
	}
	if w = f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[]}`, 1, "192.0.2.1:1"); w.Code != 404 {
		t.Fatalf("confirm after expiry: %d", w.Code)
	}
}

func TestPairBucketIsOnePerClientNetworkWhateverTheCallerSends(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 10; i++ {
		body := fmt.Sprintf(`{"code":"AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-%04d","name":"x"}`, i)
		w := f.request("POST", "/node/pair", body, 0, fmt.Sprintf("[2001:db8:0:1::%x]:%d", i+1, 1000+i),
			"X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1), "Forwarded", fmt.Sprintf("for=198.51.100.%d", i+1))
		if w.Code != 404 {
			t.Fatalf("refusal %d: %d", i, w.Code)
		}
	}
	for _, body := range []string{`{`, `{"code":"AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA","name":"x"}`, ``} {
		if w := f.request("POST", "/node/pair", body, 0, "[2001:db8:0:1::ffff]:9", "X-Forwarded-For", "203.0.113.200"); w.Code != 429 {
			t.Errorf("%q after the bucket is full: %d", body, w.Code)
		}
	}
	if w := f.request("POST", "/node/pair", `{"code":"x","name":"x"}`, 0, "[2001:db8:0:2::1]:9"); w.Code != 404 {
		t.Fatalf("another /64: %d", w.Code)
	}
	if w := f.request("POST", "/node/pair", `{"code":"x","name":"x"}`, 0, "198.51.100.77:9"); w.Code != 404 {
		t.Fatalf("another address: %d", w.Code)
	}
}

func TestAPaddedRedemptionIsRefusedAndTheCodeStaysUsable(t *testing.T) {
	f := newFixture(t)
	code := f.code(1)
	big := fmt.Sprintf(`{"code":%q,"name":"laptop","os":%q}`, code, strings.Repeat("x", 5000))
	if w := f.request("POST", "/node/pair", big, 0, "192.0.2.2:1"); w.Code != 400 {
		t.Fatalf("padded: %d", w.Code)
	}
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.2:1"); w.Code != 201 {
		t.Fatalf("the code was spent by the refused request: %d", w.Code)
	}
}

func TestAPairRequestFromABrowserIsRefusedBeforeItSpendsTheBucket(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 15; i++ {
		w := f.request("POST", "/node/pair", `{"code":"x","name":"x"}`, 0, "192.0.2.2:1", "Origin", "https://other.example")
		if w.Code != 404 {
			t.Fatalf("browser request %d: %d", i, w.Code)
		}
	}
	code := f.code(1)
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.2:1"); w.Code != 201 {
		t.Fatalf("a native request from the same address: %d", w.Code)
	}
}

func TestABodyThatIsNotAnObjectIsRefusedEverywhere(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	confirm := fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID)
	for _, body := range []string{`null`, ` null`, `[]`, `"x"`, `1`, `true`} {
		if w := f.request("POST", confirm, body, 1, "192.0.2.1:1"); w.Code != 400 {
			t.Errorf("confirm %s: %d", body, w.Code)
		}
	}
	var confirmedAt sql.NullInt64
	if err := f.s.db.QueryRow(`SELECT confirmed_at FROM nodes WHERE id=?`, n.NodeID).Scan(&confirmedAt); err != nil || confirmedAt.Valid {
		t.Fatalf("a body that is not an object confirmed the node: %v %v", confirmedAt, err)
	}
	code := f.code(1)
	for _, body := range []string{`null`, `[]`, `"x"`} {
		if w := f.request("POST", "/node/pair", body, 0, "192.0.2.3:1"); w.Code != 400 {
			t.Errorf("pair %s: %d", body, w.Code)
		}
	}
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.3:1"); w.Code != 201 {
		t.Fatalf("a refused body spent the code: %d", w.Code)
	}
}

func TestAnEmptyOriginHeaderIsStillABrowserRequest(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 15; i++ {
		if w := f.request("POST", "/node/pair", `{"code":"x","name":"x"}`, 0, "192.0.2.50:1", "Origin", ""); w.Code != 404 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	if w := f.request("POST", "/node/pair", `{"code":"x","name":"x"}`, 0, "192.0.2.50:1"); w.Code != 404 {
		t.Fatalf("a refused browser request spent the bucket: %d", w.Code)
	}
}

func TestAnObjectPaddedPastTheCapIsRefusedOnEveryRoute(t *testing.T) {
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	const reauthLimit = 16 << 10
	padded := func(object string) string { return object + strings.Repeat(" ", reauthLimit+1-len(object)) }
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), padded(`{"password":"`+testPassword+`","workspaces":[1]}`), 1, "192.0.2.1:1"); w.Code != 400 {
		t.Fatalf("confirm: %d", w.Code)
	}
	var confirmedAt sql.NullInt64
	if err := f.s.db.QueryRow(`SELECT confirmed_at FROM nodes WHERE id=?`, n.NodeID).Scan(&confirmedAt); err != nil || confirmedAt.Valid {
		t.Fatalf("an oversized body confirmed the node: %v %v", confirmedAt, err)
	}
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d", w.Code)
	}
	if w := f.request("PUT", fmt.Sprintf("/api/me/nodes/%d/workspaces", n.NodeID), padded(`{"workspaces":[]}`), 1, "192.0.2.1:1"); w.Code != 400 {
		t.Fatalf("put: %d", w.Code)
	}
	if got := grants(t, f.s.db, n.NodeID); !slices.Equal(got, []int64{1}) {
		t.Fatalf("an oversized body changed the grants: %v", got)
	}
	code := f.code(1)
	if w := f.request("POST", "/node/pair", padded(fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code)), 0, "192.0.2.3:1"); w.Code != 400 {
		t.Fatalf("pair: %d", w.Code)
	}
	if w := f.request("POST", "/node/pair", fmt.Sprintf(`{"code":%q,"name":"laptop"}`, code), 0, "192.0.2.3:1"); w.Code != 201 {
		t.Fatalf("an oversized body spent the code: %d", w.Code)
	}
}
