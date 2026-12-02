package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
)

const testFilesProvider = "files_test"

type filesTestProvider struct {
	id      string
	authURL string
}

func (p filesTestProvider) ID() string       { return p.id }
func (filesTestProvider) Kinds() []string    { return []string{KindFiles} }
func (filesTestProvider) APIVersion() string { return "" }
func (filesTestProvider) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretClientSecret, Required: true}}
}

func (filesTestProvider) Settings() []SettingSpec {
	return []SettingSpec{
		{Name: SettingClientID, Options: []string{}, Required: true},
		{Name: "region", Options: []string{"eu", "us"}},
	}
}

func (filesTestProvider) CheckSecret(name, value string) error {
	if name == SecretClientSecret && len(value) >= 16 && printable(value) {
		return nil
	}
	return invalidSecret(name)
}

func (filesTestProvider) Mode(map[string]string, string) string { return ModeLive }

func (filesTestProvider) Hosts(settings map[string]string) []string {
	if settings["region"] == "us" {
		return []string{"login.us.files.test"}
	}
	return []string{"login.eu.files.test"}
}

func (p filesTestProvider) AuthURL(map[string]string) string {
	if p.authURL != "" {
		return p.authURL
	}
	return "https://login.eu.files.test/authorize"
}

func (filesTestProvider) TokenURL(map[string]string) string {
	return "https://login.eu.files.test/token"
}

func useProviders(t *testing.T, providers ...Provider) {
	t.Helper()
	before := registry
	registry = append(slices.Clone(registry), providers...)
	t.Cleanup(func() { registry = before })
}

func useFilesProvider(t *testing.T) { useProviders(t, filesTestProvider{id: testFilesProvider}) }

var (
	oauthClientSecret = "client-" + strings.Repeat("Fake", 8)
	oauthOtherSecret  = "client-" + strings.Repeat("Rota", 8)
	oauthClientID     = "1234-" + strings.Repeat("abcd", 4) + ".apps.files.test"
)

func oauthBody(name string) map[string]any {
	return map[string]any{
		"provider": testFilesProvider, "name": name, "display_name": "Drive " + name,
		"settings": map[string]string{SettingClientID: oauthClientID},
		"secrets":  map[string]string{SecretClientSecret: oauthClientSecret},
	}
}

func (e *env) oauthLimits(id int64) (ceiling int64, currencies string) {
	e.t.Helper()
	if err := e.db.QueryRow(`SELECT max_amount_minor, currencies FROM integrations WHERE id = ?`, id).Scan(&ceiling, &currencies); err != nil {
		e.t.Fatal(err)
	}
	return ceiling, currencies
}

func keysOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestAnAdminRegistersTheWorkspacesOAuthClient(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "https://tasks.example.com/")
	owner, ws := e.setup()

	rec := owner.do(http.MethodPost, wsPath(ws, "integrations"), oauthBody("drive"))
	expect(t, rec, http.StatusCreated)
	in := decode[Integration](t, rec)
	if in.Provider != testFilesProvider || in.Kind != KindFiles || in.Mode != ModeLive || in.Settings[SettingClientID] != oauthClientID ||
		len(in.Secrets) != 1 || in.Secrets[SecretClientSecret] != "set" || in.WebhookURL != nil || in.Disabled {
		t.Fatalf("created = %+v", in)
	}
	one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"create": rec, "get": owner.do(http.MethodGet, one, nil),
	} {
		keys := keysOf(t, rec)
		for _, absent := range []string{"max_amount_minor", "currencies"} {
			if _, there := keys[absent]; there {
				t.Errorf("%s of an integration that moves no money has %s", name, absent)
			}
		}
	}
	list := owner.do(http.MethodGet, wsPath(ws, "integrations"), nil)
	expect(t, list, http.StatusOK)
	if body := list.Body.String(); strings.Contains(body, "max_amount_minor") || strings.Contains(body, "XXX") {
		t.Fatalf("the list shows limits of an integration that moves no money: %s", body)
	}

	ceiling, currencies := e.oauthLimits(in.ID)
	if ceiling != noMoneyCeiling || currencies != `["`+noMoneyCurrency+`"]` {
		t.Fatalf("stored limits = %d %s", ceiling, currencies)
	}

	rec = owner.do(http.MethodPatch, one, map[string]any{
		"settings": map[string]string{SettingClientID: oauthClientID, "region": "eu"},
		"secrets":  map[string]string{SecretClientSecret: oauthOtherSecret},
	})
	expect(t, rec, http.StatusOK)
	if got := decode[Integration](t, rec); got.Secrets[SecretClientSecret] != "set" || got.Settings["region"] != "eu" {
		t.Fatalf("updated = %+v", got)
	}
	creds, err := e.store.credentials(context.Background(), ws, in.ID)
	if err != nil || creds.ClientSecret.Reveal() != oauthOtherSecret {
		t.Fatalf("the replaced client secret = %v", err)
	}
	check := decode[CheckResult](t, owner.do(http.MethodPost, one+"/check", nil))
	if !check.OK {
		t.Fatalf("check = %+v", check)
	}
	expect(t, owner.do(http.MethodPatch, one, map[string]any{"disabled": true}), http.StatusOK)
	expect(t, owner.do(http.MethodDelete, one, nil), http.StatusNoContent)
	if n := e.count(`SELECT count(*) FROM integration_secrets`); n != 0 {
		t.Fatalf("%d secrets survive the removal", n)
	}
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestTheRegistryListsAnOAuthProviderByWhatItNeeds(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	reg := decode[Registry](t, owner.do(http.MethodGet, wsPath(ws, "integration-providers"), nil))
	i := slices.IndexFunc(reg.Providers, func(p ProviderInfo) bool { return p.ID == testFilesProvider })
	if i < 0 {
		t.Fatalf("providers = %+v", reg.Providers)
	}
	p := reg.Providers[i]
	if !slices.Equal(p.Kinds, []string{KindFiles}) || len(p.Secrets) != 1 || p.Secrets[0] != (SecretSpec{Name: SecretClientSecret, Required: true}) ||
		len(p.Settings) != 2 || p.Settings[0].Name != SettingClientID || !p.Settings[0].Required {
		t.Fatalf("provider = %+v", p)
	}
}

func TestAnIntegrationThatMovesNoMoneyTakesNoLimits(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	for _, extra := range []map[string]any{
		{"max_amount_minor": 500},
		{"currencies": []string{"EUR"}},
		{"max_amount_minor": 500, "currencies": []string{"EUR"}},
	} {
		body := oauthBody("drive")
		for k, v := range extra {
			body[k] = v
		}
		expectCode(t, owner.do(http.MethodPost, wsPath(ws, "integrations"), body), http.StatusBadRequest, "integration_limit_invalid")
	}
	if n := e.count(`SELECT count(*) FROM integrations`); n != 0 {
		t.Fatalf("%d integrations after refused creates", n)
	}
	in := e.create(owner, ws, oauthBody("drive"))
	one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	for name, body := range map[string]map[string]any{
		"a ceiling":  {"max_amount_minor": 500},
		"currencies": {"currencies": []string{"EUR"}},
	} {
		expectCode(t, owner.do(http.MethodPatch, one, body), http.StatusBadRequest, "integration_limit_invalid")
		if ceiling, currencies := e.oauthLimits(in.ID); ceiling != noMoneyCeiling || currencies != `["XXX"]` {
			t.Fatalf("%s changed the stored limits to %d %s", name, ceiling, currencies)
		}
	}
	expect(t, owner.do(http.MethodPost, wsPath(ws, "integrations"), stripeBody("shop")), http.StatusCreated)
}

func TestAnOAuthClientsSettingsAndSecretsAreChecked(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	post := func(mutate func(map[string]any)) *httptest.ResponseRecorder {
		body := oauthBody("drive")
		mutate(body)
		return owner.do(http.MethodPost, wsPath(ws, "integrations"), body)
	}
	for name, tc := range map[string]struct {
		mutate func(map[string]any)
		code   string
	}{
		"no client id":    {func(b map[string]any) { b["settings"] = map[string]string{} }, "integration_setting_invalid"},
		"a url as id":     {func(b map[string]any) { b["settings"] = map[string]string{SettingClientID: "https://evil.example/x"} }, "integration_setting_invalid"},
		"a host and port": {func(b map[string]any) { b["settings"] = map[string]string{SettingClientID: "evil.example:443"} }, "integration_setting_invalid"},
		"an at sign":      {func(b map[string]any) { b["settings"] = map[string]string{SettingClientID: "a@evil.example"} }, "integration_setting_invalid"},
		"a space":         {func(b map[string]any) { b["settings"] = map[string]string{SettingClientID: "two words"} }, "integration_setting_invalid"},
		"too long":        {func(b map[string]any) { b["settings"] = map[string]string{SettingClientID: strings.Repeat("a", 129)} }, "integration_setting_invalid"},
		"an unknown setting": {func(b map[string]any) {
			b["settings"] = map[string]string{SettingClientID: oauthClientID, "auth_url": "https://evil.example"}
		}, "integration_setting_invalid"},
		"an unknown region": {func(b map[string]any) {
			b["settings"] = map[string]string{SettingClientID: oauthClientID, "region": "mars"}
		}, "integration_setting_invalid"},
		"no client secret": {func(b map[string]any) { b["secrets"] = map[string]string{} }, "integration_secret_required"},
		"a short secret":   {func(b map[string]any) { b["secrets"] = map[string]string{SecretClientSecret: "short"} }, "integration_secret_invalid"},
		"an api key": {func(b map[string]any) {
			b["secrets"] = map[string]string{SecretClientSecret: oauthClientSecret, "api_key": stripeTestKey}
		}, "bad_request"},
		"a webhook secret": {func(b map[string]any) {
			b["secrets"] = map[string]string{SecretClientSecret: oauthClientSecret, "webhook_secret": stripeHook}
		}, "bad_request"},
		"a secret of no name": {func(b map[string]any) {
			b["secrets"] = map[string]string{SecretClientSecret: oauthClientSecret, "Odd Name": "x"}
		}, "bad_request"},
	} {
		t.Run(name, func(t *testing.T) { expectCode(t, post(tc.mutate), http.StatusBadRequest, tc.code) })
	}
	if n := e.count(`SELECT count(*) FROM integrations`); n != 0 {
		t.Fatalf("%d integrations after refused creates", n)
	}
	if got := e.events(ws, audit.IntegrationCreated); len(got) != 0 {
		t.Fatalf("refused creates recorded %+v", got)
	}
	expect(t, post(func(b map[string]any) {
		b["settings"] = map[string]string{SettingClientID: "a-b_c.d.E-1"}
	}), http.StatusCreated)
	for _, value := range []string{"a/b", "a:b", "a b", "a@b", "", strings.Repeat("a", 129)} {
		if clientIDRe.MatchString(value) {
			t.Errorf("a client id %q is accepted: a URL or host could be smuggled in", value)
		}
	}
}

func TestAnOAuthClientSecretIsSealedBoundAndNeverReturned(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "https://tasks.example.com")
	owner, ws := e.setup()
	a := e.create(owner, ws, oauthBody("a"))
	b := e.create(owner, ws, oauthBody("b"))
	oneA := wsPath(ws, fmt.Sprintf("integrations/%d", a.ID))
	owner.do(http.MethodGet, wsPath(ws, "integrations"), nil)
	owner.do(http.MethodGet, oneA, nil)
	owner.do(http.MethodPost, oneA+"/check", nil)
	badSecret := "bad-" + strings.Repeat("x", 6)
	owner.do(http.MethodPatch, oneA, map[string]any{"secrets": map[string]string{SecretClientSecret: badSecret}})
	expect(t, owner.do(http.MethodPatch, oneA, map[string]any{"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}}), http.StatusOK)

	var sealed []byte
	rows, err := e.db.Query(`SELECT sealed FROM integration_secrets`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		if err := rows.Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{oauthClientSecret, oauthOtherSecret} {
			if bytes.Contains(sealed, []byte(s)) {
				t.Errorf("the database holds a client secret in clear")
			}
		}
	}
	_ = rows.Close()
	secrets := map[string]string{"first secret": oauthClientSecret, "second secret": oauthOtherSecret, "rejected secret": badSecret}
	e.mu.Lock()
	bodies := e.bodies.String()
	e.mu.Unlock()
	for name, text := range map[string]string{"a response": bodies, "the log": e.logs.String()} {
		for what, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("%s contains the %s", name, what)
			}
		}
	}
	audittest.NoSecrets(t, e.db, secrets)
	creds, err := e.store.credentials(context.Background(), ws, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for how, text := range map[string]string{
		"%v": fmt.Sprintf("%v", creds), "%+v": fmt.Sprintf("%+v", creds), "%#v": fmt.Sprintf("%#v", creds), "%s": fmt.Sprintf("%s", creds.ClientSecret),
	} {
		out.WriteString(text)
		for what, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("formatting credentials with %s shows the %s", how, what)
			}
		}
	}
	if raw, _ := json.Marshal(creds.ClientSecret); bytes.Contains(raw, []byte(oauthOtherSecret)) {
		t.Error("the client secret marshals in clear")
	}

	if _, err := e.db.Exec(`UPDATE integration_secrets SET sealed = (SELECT sealed FROM integration_secrets WHERE integration_id = ? AND name = ?)
		WHERE integration_id = ? AND name = ?`, a.ID, SecretClientSecret, b.ID, SecretClientSecret); err != nil {
		t.Fatal(err)
	}
	var bad unreadableError
	if _, err := e.store.credentials(context.Background(), ws, b.ID); !errors.As(err, &bad) || bad.secret != SecretClientSecret {
		t.Fatalf("a sealed client secret copied to another integration opened: %v", err)
	}
	got := decode[CheckResult](t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("integrations/%d/check", b.ID)), nil))
	if got.OK || got.Code != "integration_secret_unreadable" || got.Params["secret"] != SecretClientSecret {
		t.Fatalf("check = %+v", got)
	}
	if _, err := e.db.Exec(`DELETE FROM integration_secrets WHERE integration_id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	got = decode[CheckResult](t, owner.do(http.MethodPost, oneA+"/check", nil))
	if got.OK || got.Code != "integration_secret_required" {
		t.Fatalf("check without its secret = %+v", got)
	}
}

func TestOnlyAnAdminOfTheWorkspaceReachesItsOAuthClient(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	in := e.create(owner, ws, oauthBody("drive"))
	_, ws2 := e.otherWorkspace(owner)
	admin2 := e.invite(owner, ws2, "admin2@example.com", "admin")
	one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	rec := owner.do(http.MethodPost, wsPath(ws, "tokens"), map[string]any{"name": "t"})
	expect(t, rec, http.StatusCreated)
	token := &client{e: e, bearer: decode[auth.TokenCreated](t, rec).Secret}

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, wsPath(ws, "integrations"), nil},
		{http.MethodPost, wsPath(ws, "integrations"), oauthBody("another")},
		{http.MethodGet, one, nil},
		{http.MethodPatch, one, map[string]any{"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}}},
		{http.MethodDelete, one, nil},
		{http.MethodPost, one + "/check", nil},
	}
	for _, r := range routes {
		label := r.method + " " + r.path
		expectCode(t, member.do(r.method, r.path, r.body), http.StatusForbidden, "admin_only")
		if rec := token.do(r.method, r.path, r.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s with an access token = %d, want 403", label, rec.Code)
		}
		if rec := (&client{e: e}).do(r.method, r.path, r.body); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d, want 401", label, rec.Code)
		}
		if rec := admin2.do(r.method, r.path, r.body); rec.Code != http.StatusNotFound {
			t.Errorf("%s as another workspace's admin = %d, want 404", label, rec.Code)
		}
	}
	other := wsPath(ws2, fmt.Sprintf("integrations/%d", in.ID))
	for _, method := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
		var body any
		if method == http.MethodPatch {
			body = map[string]any{"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}}
		}
		expectCode(t, admin2.do(method, other, body), http.StatusNotFound, "integration_not_found")
	}
	creds, err := e.store.credentials(context.Background(), ws, in.ID)
	if err != nil || creds.ClientSecret.Reveal() != oauthClientSecret {
		t.Fatalf("a refused request changed the client secret: %v", err)
	}
	if list := decode[struct {
		Integrations []Integration `json:"integrations"`
	}](t, admin2.do(http.MethodGet, wsPath(ws2, "integrations"), nil)).Integrations; len(list) != 0 {
		t.Fatalf("the other workspace's list = %+v", list)
	}
	for _, action := range []string{audit.IntegrationUpdated, audit.IntegrationRemoved} {
		if got := e.events(ws, action); len(got) != 0 {
			t.Fatalf("refused requests recorded %s: %+v", action, got)
		}
	}
	if got := e.events(ws, audit.IntegrationCreated); len(got) != 1 {
		t.Fatalf("refused creates recorded events: %+v", got)
	}
}

func TestAnOAuthClientHasNoWebhookRoute(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "https://tasks.example.com")
	owner, ws := e.setup()
	in := e.create(owner, ws, oauthBody("drive"))
	var publicID string
	if err := e.db.QueryRow(`SELECT public_id FROM integrations WHERE id = ?`, in.ID).Scan(&publicID); err != nil {
		t.Fatal(err)
	}
	for _, header := range []string{"Stripe-Signature", "X-Square-Hmacsha256-Signature"} {
		r := httptest.NewRequest(http.MethodPost, HookPrefix+publicID, strings.NewReader(`{}`))
		r.Header.Set(header, "t=1,v1=00")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Errorf("a delivery with %s to an OAuth client = %d, want 404", header, rec.Code)
		}
	}
	if n := e.count(`SELECT count(*) FROM integration_events`); n != 0 {
		t.Fatalf("%d events stored for an OAuth client", n)
	}
	if got := decode[Integration](t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), nil)); got.WebhookURL != nil || got.WebhookURLChanged {
		t.Fatalf("an OAuth client has a webhook address: %+v", got)
	}
}

func TestOAuthClientChangesAreAudited(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, oauthBody("drive"))
	one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))

	created := e.events(ws, audit.IntegrationCreated)
	if len(created) != 1 {
		t.Fatalf("created = %+v", created)
	}
	c := created[0]
	if *c.ActorID != owner.id || *c.TargetID != in.ID || c.TargetType != audit.TargetIntegration ||
		c.Details["provider"] != testFilesProvider || c.Details["kind"] != KindFiles || c.Details["mode"] != ModeLive ||
		c.Details["client_secret_set"] != true || len(c.Details) != 4 {
		t.Fatalf("created = %+v", c)
	}

	expect(t, owner.do(http.MethodPatch, one, map[string]any{
		"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}, "settings": map[string]string{SettingClientID: "other-client-id"},
	}), http.StatusOK)
	updated := e.events(ws, audit.IntegrationUpdated)
	if len(updated) != 1 {
		t.Fatalf("updated = %+v", updated)
	}
	u := updated[0]
	if fmt.Sprint(u.Details["fields"]) != "[client_secret settings]" || u.Details["client_secret_changed"] != true ||
		u.Details["provider"] != testFilesProvider || u.Details["connections_removed"] != float64(0) || len(u.Details) != 5 {
		t.Fatalf("updated = %+v", u)
	}
	expect(t, owner.do(http.MethodPatch, one, map[string]any{"display_name": "Drive a"}), http.StatusOK)
	expect(t, owner.do(http.MethodPatch, one, map[string]any{"display_name": "Drive a"}), http.StatusOK)
	if got := len(e.events(ws, audit.IntegrationUpdated)); got != 2 {
		t.Fatalf("updates recorded = %d, want 2", got)
	}

	expect(t, owner.do(http.MethodDelete, one, nil), http.StatusNoContent)
	removed := e.events(ws, audit.IntegrationRemoved)
	if len(removed) != 1 || removed[0].Details["kind"] != KindFiles || removed[0].Details["provider"] != testFilesProvider {
		t.Fatalf("removed = %+v", removed)
	}
	audittest.NoSecrets(t, e.db, map[string]string{"client secret": oauthClientSecret, "new client secret": oauthOtherSecret})
}

func TestAnOAuthProvidersEndpointsStayOnItsOwnHosts(t *testing.T) {
	useProviders(t,
		filesTestProvider{id: testFilesProvider},
		filesTestProvider{id: "files_drift", authURL: "https://login.elsewhere.test/authorize"},
		filesTestProvider{id: "files_http", authURL: "http://login.eu.files.test/authorize"},
		filesTestProvider{id: "files_port", authURL: "https://login.eu.files.test:8443/authorize"},
		filesTestProvider{id: "files_user", authURL: "https://user@login.eu.files.test/authorize"},
	)
	e := newEnv(t, "")
	owner, ws := e.setup()
	for _, id := range []string{"files_drift", "files_http", "files_port", "files_user"} {
		body := oauthBody("drive")
		body["provider"] = id
		expectCode(t, owner.do(http.MethodPost, wsPath(ws, "integrations"), body), http.StatusBadRequest, "integration_provider_unknown")
	}
	if n := e.count(`SELECT count(*) FROM integrations`); n != 0 {
		t.Fatalf("%d integrations of a provider whose endpoints leave its hosts", n)
	}
	in := e.create(owner, ws, oauthBody("drive"))
	one := wsPath(ws, fmt.Sprintf("integrations/%d", in.ID))
	expectCode(t, owner.do(http.MethodPatch, one, map[string]any{
		"settings": map[string]string{SettingClientID: oauthClientID, "region": "us"},
	}), http.StatusBadRequest, "integration_provider_unknown")
	if got := decode[Integration](t, owner.do(http.MethodGet, one, nil)); got.Settings["region"] != "" {
		t.Fatalf("a region whose hosts don't own the endpoints was saved: %+v", got.Settings)
	}
}

func optionVariants(specs []SettingSpec) []map[string]string {
	variants := []map[string]string{{}}
	for _, spec := range specs {
		if len(spec.Options) == 0 {
			continue
		}
		var next []map[string]string
		for _, v := range variants {
			for _, option := range spec.Options {
				m := map[string]string{spec.Name: option}
				for k, x := range v {
					m[k] = x
				}
				next = append(next, m)
			}
		}
		variants = next
	}
	return variants
}

func TestEveryRegisteredOAuthProviderKeepsItsEndpointsOnItsHosts(t *testing.T) {
	for _, p := range Providers() {
		o, ok := p.(OAuthProvider)
		if !ok {
			continue
		}
		for _, settings := range optionVariants(p.Settings()) {
			if !oauthEndpointsOwned(o, settings) {
				t.Errorf("provider %s with %v has an endpoint off its hosts %v", p.ID(), settings, p.Hosts(settings))
			}
		}
	}
}

func TestTheSecretNameColumnOnlyChecksTheShapeOfAName(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, oauthBody("drive"))
	insert := func(name string) error {
		_, err := e.db.Exec(`INSERT INTO integration_secrets (integration_id, name, sealed) VALUES (?, ?, x'00')`, in.ID, name)
		return err
	}
	for _, ok := range []string{"client_secret", "api_key", "refresh_token", strings.Repeat("a", 40)} {
		if ok == SecretClientSecret {
			continue
		}
		if err := insert(ok); err != nil {
			t.Errorf("the name %q was refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "1abc", "Abc", "a-b", "a b", "a'b", strings.Repeat("a", 41)} {
		if err := insert(bad); err == nil {
			t.Errorf("the name %q was accepted", bad)
		}
	}
}

func TestTheAuditLogTakesOnlyShapedProviderIdsAndClosedKinds(t *testing.T) {
	e := newEnv(t, "")
	_, ws := e.setup()
	record := func(provider, kind string) error {
		return audit.Record(context.Background(), e.db, audit.Event{Workspace: ws, Action: audit.IntegrationRemoved,
			TargetType: audit.TargetIntegration, Details: audit.Details{"provider": provider, "kind": kind}})
	}
	if err := record(testFilesProvider, KindFiles); err != nil {
		t.Fatalf("a files provider can't be recorded: %v", err)
	}
	for _, bad := range []struct{ provider, kind string }{
		{"Files Test", KindFiles}, {"files/test", KindFiles}, {"", KindFiles}, {"x", KindFiles}, {strings.Repeat("a", 33), KindFiles},
		{"alice@example.com", KindFiles}, {testFilesProvider, "mail"}, {testFilesProvider, ""},
	} {
		if err := record(bad.provider, bad.kind); err == nil {
			t.Errorf("the audit log took provider %q and kind %q", bad.provider, bad.kind)
		}
	}
}

func TestAStoredSecretTheProviderDoesNotDeclareIsNotShown(t *testing.T) {
	useFilesProvider(t)
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, oauthBody("drive"))
	if _, err := e.db.Exec(`INSERT INTO integration_secrets (integration_id, name, sealed) VALUES (?, 'api_key', x'00'), (?, 'refresh_token', x'00')`,
		in.ID, in.ID); err != nil {
		t.Fatal(err)
	}
	got := decode[Integration](t, owner.do(http.MethodGet, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), nil))
	if len(got.Secrets) != 1 || got.Secrets[SecretClientSecret] != "set" {
		t.Fatalf("secrets = %v", got.Secrets)
	}
}
