package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/egress"
)

const catalogue = `{"object": "list", "data": [
	{"id": "zeta/big", "name": "Zeta: Big", "context_length": 200000, "top_provider": {"max_completion_tokens": 32768}},
	{"id": "model-a", "object": "model"},
	{"id": "alpha/small", "name": "  ", "context_window": 8192.5},
	{"id": "model-a"},
	{"id": "", "name": "no id"},
	{"id": "odd/fields", "context_length": "lots"},
	{"name": "nameless"},
	"not an object"
]}`

type catalogueServer struct {
	*httptest.Server
	mu    sync.Mutex
	calls int
	body  string
}

func newCatalogueServer(t *testing.T) *catalogueServer {
	t.Helper()
	c := &catalogueServer{body: catalogue}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.calls++
		body := c.body
		c.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error": "bad key `+otherKey+`"}`)
			return
		}
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *catalogueServer) called() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func (c *catalogueServer) serve(body string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.body = body
}

var wantListed = []ListedModel{
	{ID: "alpha/small", Name: "alpha/small"},
	{ID: "model-a", Name: "model-a"},
	{ID: "odd/fields", Name: "odd/fields"},
	{ID: "zeta/big", Name: "Zeta: Big", ContextWindow: 200000, MaxTokens: 32768},
}

func TestAFakeEndpointsListFillsThePreview(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	srv := newCatalogueServer(t)
	preview := wsPath(ws, "providers/listed-models")

	rec := owner.do(http.MethodPost, preview, map[string]any{"base_url": srv.URL + "/v1/", "api_key": testKey})
	expect(t, rec, http.StatusOK)
	got := decode[ModelList](t, rec)
	if !slices.Equal(got.Models, wantListed) || got.FetchedAt != "" {
		t.Fatalf("preview = %+v, want %+v", got, wantListed)
	}

	rec = owner.do(http.MethodPost, preview, map[string]any{"base_url": srv.URL + "/v1", "api_key": otherKey})
	expect(t, rec, http.StatusBadGateway)
	if body := rec.Body.String(); !strings.Contains(body, `"code":"endpoint_key_refused"`) || strings.Contains(body, "bad key") {
		t.Fatalf("a refused key: %s", body)
	}
	expect(t, owner.do(http.MethodPost, preview, map[string]any{"base_url": "ftp://x/v1"}), http.StatusBadRequest)
	expect(t, owner.do(http.MethodPost, preview, map[string]any{"base_url": "http://llm.example.com/v1", "api_key": testKey}), http.StatusBadRequest)

	calls := srv.called()
	expect(t, member.do(http.MethodPost, preview, map[string]any{"base_url": srv.URL + "/v1", "api_key": testKey}), http.StatusForbidden)
	expect(t, (&client{e: e}).do(http.MethodPost, "/api/me/providers/listed-models", map[string]any{"base_url": srv.URL + "/v1"}), http.StatusUnauthorized)
	if srv.called() != calls {
		t.Fatal("a refused preview reached the endpoint")
	}
	rec = member.do(http.MethodPost, "/api/me/providers/listed-models", map[string]any{"base_url": srv.URL + "/v1", "api_key": testKey})
	expect(t, rec, http.StatusOK)
	if got := decode[ModelList](t, rec); len(got.Models) != len(wantListed) {
		t.Fatalf("a member's own preview = %+v", got)
	}

	var count int
	if err := e.db.QueryRow(`SELECT count(*) FROM provider_listed_models`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("a preview stored %d lists (%v)", count, err)
	}
	e.assertNoKey()
}

func TestASavedAccountKeepsItsListedModels(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	srv := newCatalogueServer(t)
	e.store.now = func() time.Time { return time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC) }

	rec := owner.do(http.MethodPost, wsPath(ws, "providers"), account("gateway", srv.URL+"/v1", ptr(testKey)))
	expect(t, rec, http.StatusCreated)
	acct := decode[Account](t, rec)
	listed := wsPath(ws, fmt.Sprintf("providers/%d/listed-models", acct.ID))

	rec = owner.do(http.MethodGet, listed, nil)
	expect(t, rec, http.StatusOK)
	got := decode[ModelList](t, rec)
	if !slices.Equal(got.Models, wantListed) || got.FetchedAt != "2026-12-06T12:00:00.000Z" {
		t.Fatalf("listed after save = %+v", got)
	}
	expect(t, member.do(http.MethodGet, listed, nil), http.StatusForbidden)

	rec = member.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(t, rec, http.StatusOK)
	choices := decode[map[string][]Choice](t, rec)["providers"]
	team := choices[len(choices)-1]
	if team.Provider != acct.Provider || len(team.Models) != 2 || ids(team.Listed) != "alpha/small,odd/fields,zeta/big" {
		t.Fatalf("the workspace's choice = %+v", team)
	}
	if big := team.Listed[2]; big.ID != "zeta/big" || big.ContextWindow != 200000 {
		t.Fatalf("a listed choice = %+v, want the endpoint's context window", big)
	}
	if ok, err := e.api.Offers(context.Background(), acct.Provider, "zeta/big", member.id, ws); err != nil || !ok {
		t.Fatalf("Offers of a listed model = %v, %v", ok, err)
	}

	raw, err := os.ReadFile(e.feed.Path())
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Providers []sidecarProvider `json:"providers"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	p := file.Providers[len(file.Providers)-1]
	if len(p.Models) != 5 || p.Models[1].ID != "model-b" || p.Models[4] != (sidecarModel{ID: "zeta/big", Name: "Zeta: Big", ContextWindow: 200000, MaxTokens: 32768}) {
		t.Fatalf("the providers file's models = %+v", p.Models)
	}

	srv.serve(`{"data": [{"id": "fresh"}]}`)
	rec = owner.do(http.MethodPost, listed, nil)
	expect(t, rec, http.StatusOK)
	if got := decode[ModelList](t, rec); ids(choicesOf(got.Models)) != "fresh" {
		t.Fatalf("refreshed = %+v", got)
	}
	srv.serve(`{"nope": true}`)
	rec = owner.do(http.MethodPost, listed, nil)
	expect(t, rec, http.StatusBadGateway)
	if !strings.Contains(rec.Body.String(), `"code":"endpoint_no_models"`) {
		t.Fatalf("a refresh of a bad answer: %s", rec.Body.String())
	}
	if got := decode[ModelList](t, owner.do(http.MethodGet, listed, nil)); ids(choicesOf(got.Models)) != "fresh" {
		t.Fatalf("a failed refresh changed the list: %+v", got)
	}

	other := newCatalogueServer(t)
	expect(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("providers/%d", acct.ID)), map[string]any{"base_url": other.URL + "/elsewhere"}), http.StatusOK)
	got = decode[ModelList](t, owner.do(http.MethodGet, listed, nil))
	if len(got.Models) != 0 || got.FetchedAt != "" {
		t.Fatalf("the old base URL's list outlived it: %+v", got)
	}
	nonnull.Require(t, got)
	e.assertNoKey()
}

func TestListedModelsStayWithTheirOwner(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	alice := e.invite(owner, ws, "alice@example.com", "member")
	srv := newCatalogueServer(t)

	rec := alice.do(http.MethodPost, "/api/me/providers", account("mine", srv.URL+"/v1", ptr(testKey)))
	expect(t, rec, http.StatusCreated)
	mine := decode[Account](t, rec)
	path := fmt.Sprintf("/api/me/providers/%d/listed-models", mine.ID)
	calls := srv.called()

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		expect(t, owner.do(method, path, nil), http.StatusNotFound)
		expect(t, owner.do(method, wsPath(ws, fmt.Sprintf("providers/%d/listed-models", mine.ID)), nil), http.StatusNotFound)
	}
	if srv.called() != calls {
		t.Fatal("another person's refresh reached the endpoint")
	}
	rec = owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	for _, c := range decode[map[string][]Choice](t, rec)["providers"] {
		if c.Provider == mine.Provider {
			t.Fatalf("alice's account is among the owner's choices: %+v", c)
		}
	}
	if ok, _ := e.api.Offers(context.Background(), mine.Provider, "zeta/big", owner.id, ws); ok {
		t.Fatal("alice's listed model is offered to the owner")
	}
	expect(t, alice.do(http.MethodPost, path, nil), http.StatusOK)
}

func TestListingFollowsTheEgressPolicy(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	rec := owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey)))
	expect(t, rec, http.StatusCreated)
	team := decode[Account](t, rec)

	e.setEgress(Egress{Workspace: egress.MustParse("public"), Personal: egress.MustParse("public")})
	calls := srv.called()
	for path, body := range map[string]any{
		wsPath(ws, "providers/listed-models"):                          map[string]any{"base_url": srv.URL + "/v1", "api_key": testKey},
		"/api/me/providers/listed-models":                              map[string]any{"base_url": srv.URL + "/v1"},
		wsPath(ws, fmt.Sprintf("providers/%d/listed-models", team.ID)): nil,
	} {
		rec := owner.do(http.MethodPost, path, body)
		expect(t, rec, http.StatusBadRequest)
		var got struct {
			Code   apierr.Code   `json:"code"`
			Params apierr.Params `json:"params"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Code != apierr.CodeEgressRefused || got.Params["host"] != "127.0.0.1" {
			t.Fatalf("%s: %s", path, rec.Body.String())
		}
	}
	if srv.called() != calls {
		t.Fatal("a refused listing reached the endpoint")
	}
}

func TestListingIsRateLimited(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	body := map[string]any{"base_url": srv.URL + "/v1", "api_key": testKey}
	for range listingsPerWindow {
		expect(t, owner.do(http.MethodPost, "/api/me/providers/listed-models", body), http.StatusOK)
	}
	rec := owner.do(http.MethodPost, wsPath(ws, "providers/listed-models"), body)
	expect(t, rec, http.StatusTooManyRequests)
	if !strings.Contains(rec.Body.String(), `"code":"provider_models_rate_limited"`) || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %s", rec.Body.String())
	}
}

func TestStaleListsAreRefreshedAtMostDaily(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	e.store.now = func() time.Time { return now }
	expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))), http.StatusCreated)
	expect(t, owner.do(http.MethodPost, "/api/me/providers", account("down", "http://127.0.0.1:1/v1", nil)), http.StatusCreated)
	calls, reloads := srv.called(), e.reloadCount()

	refresh := func(at time.Time) {
		t.Helper()
		now = at
		if err := e.api.RefreshStale(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refresh(now.Add(time.Hour))
	if srv.called() != calls || e.reloadCount() != reloads {
		t.Fatal("a list fetched an hour ago, or an endpoint tried an hour ago, was fetched again")
	}
	srv.serve(`{"data": [{"id": "next-day"}]}`)
	refresh(now.Add(listedMaxAge + time.Minute))
	if srv.called() != calls+1 || e.reloadCount() != reloads+1 {
		t.Fatalf("after a day: %d calls, %d reloads", srv.called()-calls, e.reloadCount()-reloads)
	}
	rec := owner.do(http.MethodGet, wsPath(ws, "models"), nil)
	choices := decode[map[string][]Choice](t, rec)["providers"]
	if got := ids(choices[len(choices)-2].Listed); got != "next-day" {
		t.Fatalf("listed after the daily refresh = %q", got)
	}
}

func (e *env) assertNoKey() {
	e.t.Helper()
	e.mu.Lock()
	bodies := e.bodies.String()
	e.mu.Unlock()
	for _, text := range []string{bodies, e.logs.String()} {
		if strings.Contains(text, testKey) || strings.Contains(text, otherKey) {
			e.t.Fatal("a key reached a response or the log")
		}
	}
}

func ids(models []ModelChoice) string {
	out := make([]string, len(models))
	for i, m := range models {
		out[i] = m.ID
	}
	return strings.Join(out, ",")
}

func choicesOf(models []ListedModel) []ModelChoice {
	out := make([]ModelChoice, len(models))
	for i, m := range models {
		out[i] = ModelChoice{ID: m.ID, Name: m.Name}
	}
	return out
}

func TestTheTestSeesModelsBeyondTheListsCap(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	data := make([]string, maxListed+1)
	for i := range data {
		data[i] = fmt.Sprintf(`{"id": "m%04d"}`, i)
	}
	srv.serve(`{"data": [` + strings.Join(data, ",") + `]}`)
	body := account("big", srv.URL+"/v1", ptr(testKey))
	body["models"] = []map[string]any{{"id": fmt.Sprintf("m%04d", maxListed)}}
	rec := owner.do(http.MethodPost, wsPath(ws, "providers"), body)
	expect(t, rec, http.StatusCreated)
	id := decode[Account](t, rec).ID

	rec = owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("providers/%d/test", id)), nil)
	if got := decode[Check](t, rec); !got.OK || got.Missing != nil {
		t.Fatalf("the test of a model past the cap = %+v", got)
	}
	if got := decode[ModelList](t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("providers/%d/listed-models", id)), nil)); len(got.Models) != maxListed {
		t.Fatalf("kept %d models, want %d", len(got.Models), maxListed)
	}
}

func TestAListFetchedWithAnOldKeyIsNotKept(t *testing.T) {
	e := newEnv(t)
	admin, ws := e.setup()
	srv := newCatalogueServer(t)
	rec := admin.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey)))
	expect(t, rec, http.StatusCreated)
	id := decode[Account](t, rec).ID
	ctx := context.Background()
	before, _, err := e.store.endpoint(ctx, owner{workspace: ws}, id)
	if err != nil {
		t.Fatal(err)
	}
	expect(t, admin.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("providers/%d", id)), map[string]any{"api_key": testKey}), http.StatusOK)
	if _, err := e.store.saveListed(ctx, before, []ListedModel{{ID: "stale", Name: "stale"}}); err == nil {
		t.Fatal("a list fetched with the key the account had before was kept")
	}
	if got, _ := e.store.listed(ctx, id); len(got.Models) != len(wantListed) {
		t.Fatalf("the list is now %+v", got)
	}
}

func TestAFailedListingIsNotRetriedWithinTheDayAfterARestart(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	srv.serve(`not json`)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	e.store.now = func() time.Time { return now }
	expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))), http.StatusCreated)
	calls := srv.called()

	restarted := New(e.store, e.feed)
	now = now.Add(time.Hour)
	if err := restarted.RefreshStale(context.Background()); err != nil {
		t.Fatal(err)
	}
	if srv.called() != calls {
		t.Fatal("a restarted server asked a failing endpoint again within the day")
	}
	if got, _ := e.store.listed(context.Background(), 1); got.FetchedAt != "" || len(got.Models) != 0 {
		t.Fatalf("a failed listing left %+v", got)
	}
}

func TestASweepRetriesAProvidersFileItCouldNotWrite(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	e.store.now = func() time.Time { return now }
	expect(t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", srv.URL+"/v1", ptr(testKey))), http.StatusCreated)

	dir := e.feed.dir
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.feed.dir = filepath.Join(blocker, "agent")
	now = now.Add(listedMaxAge + time.Minute)
	if err := e.api.RefreshStale(context.Background()); err == nil {
		t.Fatal("a sweep that couldn't write the providers file said nothing")
	}
	e.feed.dir = dir
	reloads, calls := e.reloadCount(), srv.called()
	if err := e.api.RefreshStale(context.Background()); err != nil {
		t.Fatal(err)
	}
	if e.reloadCount() != reloads+1 || srv.called() != calls {
		t.Fatalf("the next sweep: %d reloads, %d calls; want the file written again without asking the endpoint", e.reloadCount()-reloads, srv.called()-calls)
	}
}

func TestAFailedListingLogsItsCodeAndNoKey(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	srv := newCatalogueServer(t)

	rec := owner.do(http.MethodPost, wsPath(ws, "providers"), account("refused", srv.URL+"/v1", ptr(otherKey)))
	expect(t, rec, http.StatusCreated)
	acct := decode[Account](t, rec)
	listed := wsPath(ws, fmt.Sprintf("providers/%d/listed-models", acct.ID))
	expect(t, owner.do(http.MethodPost, listed, nil), http.StatusBadGateway)
	expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("providers/%d/test", acct.ID)), nil), http.StatusOK)

	e.setEgress(Egress{Workspace: egress.MustParse("public"), Personal: egress.MustParse("public")})
	expect(t, owner.do(http.MethodPost, listed, nil), http.StatusBadRequest)

	log := e.logs.String()
	for _, want := range []string{"code=endpoint_key_refused", "code=egress_refused", "provider=" + acct.Provider} {
		if !strings.Contains(log, want) {
			t.Fatalf("the log has no %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "listing a saved account's models") {
		t.Fatalf("a failed listing on save logged its error's text:\n%s", log)
	}
	e.assertNoKey()
}
