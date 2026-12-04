package integrations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

func tok(c string) string { return strings.Repeat(c, 50) }

var (
	bothSettings = map[string]string{"whatsapp_phone_number_id": "12345", "instagram_account_id": "67890"}
	whatsappOnly = map[string]string{"whatsapp_phone_number_id": "12345"}
	instagramSet = map[string]string{"instagram_account_id": "67890"}
)

type tokenRig struct {
	*env
	owner *client
	ws    int64
	n     int
}

func newTokenRig(t *testing.T) *tokenRig {
	t.Helper()
	e := newEnv(t, hookOrigin)
	owner, ws := e.setup()
	return &tokenRig{env: e, owner: owner, ws: ws}
}

func withVersion(settings map[string]string) map[string]string {
	out := map[string]string{"graph_version": MetaGraphVersion}
	for k, v := range settings {
		out[k] = v
	}
	return out
}

func (r *tokenRig) createBody(settings, tokens map[string]string) map[string]any {
	r.n++
	secrets := map[string]string{"webhook_secret": fmt.Sprintf("%032x", r.n)}
	for k, v := range tokens {
		secrets[k] = v
	}
	return map[string]any{"provider": "meta", "name": fmt.Sprintf("meta-%d", r.n), "settings": withVersion(settings), "secrets": secrets}
}

func (r *tokenRig) tryCreate(settings, tokens map[string]string) *httptest.ResponseRecorder {
	return r.owner.do(http.MethodPost, wsPath(r.ws, "integrations"), r.createBody(settings, tokens))
}

func (r *tokenRig) connect(settings, tokens map[string]string) Integration {
	r.t.Helper()
	rec := r.tryCreate(settings, tokens)
	expect(r.t, rec, http.StatusCreated)
	return decode[Integration](r.t, rec)
}

func (r *tokenRig) patch(id int64, body map[string]any) *httptest.ResponseRecorder {
	return r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", id)), body)
}

func (r *tokenRig) state(id int64) string {
	r.t.Helper()
	var settings, updated string
	if err := r.db.QueryRow(`SELECT settings, updated_at FROM integrations WHERE id = ?`, id).Scan(&settings, &updated); err != nil {
		r.t.Fatal(err)
	}
	rows, err := r.db.Query(`SELECT name, hex(sealed) FROM integration_secrets WHERE integration_id = ? ORDER BY name`, id)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var sealed []string
	for rows.Next() {
		var name, hex string
		if err := rows.Scan(&name, &hex); err != nil {
			r.t.Fatal(err)
		}
		sealed = append(sealed, name+"="+hex)
	}
	return fmt.Sprint(settings, updated, sealed, len(r.events(r.ws, audit.IntegrationUpdated)))
}

func (r *tokenRig) held(id int64) (access, instagram string) {
	r.t.Helper()
	creds, err := r.store.credentials(context.Background(), r.ws, id)
	if err != nil {
		r.t.Fatal(err)
	}
	return creds.Extra["access_token"].Reveal(), creds.Extra[secretInstagramAccessToken].Reveal()
}

func (r *tokenRig) damage(id int64, name string) {
	r.t.Helper()
	if _, err := r.db.Exec(`UPDATE integration_secrets SET sealed = randomblob(48) WHERE integration_id = ? AND name = ?`, id, name); err != nil {
		r.t.Fatal(err)
	}
}

func (r *tokenRig) refused(id int64, body map[string]any, status int, code apierr.Code) {
	r.t.Helper()
	before := r.state(id)
	expectCode(r.t, r.patch(id, body), status, string(code))
	if after := r.state(id); after != before {
		r.t.Fatalf("a refused update changed what is stored:\n%s\n%s", before, after)
	}
}

func tokenBody(access, instagram string) map[string]any {
	secrets := map[string]string{}
	if access != "" {
		secrets["access_token"] = access
	}
	if instagram != "" {
		secrets[secretInstagramAccessToken] = instagram
	}
	return map[string]any{"secrets": secrets}
}

func TestAnInstagramTokenIsAcceptedOnlyWhereTheIntegrationHasBothChannels(t *testing.T) {
	r := newTokenRig(t)
	for name, settings := range map[string]map[string]string{"whatsapp only": whatsappOnly, "instagram only": instagramSet} {
		expectCode(t, r.tryCreate(settings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")}), http.StatusBadRequest, string(apierr.CodeIntegrationSecretInvalid))
		in := r.connect(settings, map[string]string{"access_token": tok("w")})
		r.refused(in.ID, tokenBody("", tok("i")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
		if in.Secrets[secretInstagramAccessToken] != "not set" {
			t.Errorf("%s: %v", name, in.Secrets)
		}
	}
	both := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	if both.Secrets["access_token"] != "set" || both.Secrets[secretInstagramAccessToken] != "set" {
		t.Fatalf("secrets %v", both.Secrets)
	}
	if access, instagram := r.held(both.ID); access != tok("w") || instagram != tok("i") {
		t.Fatal("the tokens aren't kept in their own names")
	}
	plain := r.connect(bothSettings, map[string]string{"access_token": tok("w")})
	if plain.Secrets[secretInstagramAccessToken] != "not set" {
		t.Fatalf("secrets %v", plain.Secrets)
	}
}

func TestAnInstagramTokenCanBeGivenInTheRequestThatAddsTheInstagramAccount(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(whatsappOnly, map[string]string{"access_token": tok("w")})
	body := tokenBody("", tok("i"))
	body["settings"] = withVersion(bothSettings)
	expect(t, r.patch(in.ID, body), http.StatusOK)
	if access, instagram := r.held(in.ID); access != tok("w") || instagram != tok("i") {
		t.Fatal("tokens not kept")
	}
	late := r.connect(instagramSet, map[string]string{"access_token": tok("p")})
	body = tokenBody(tok("q"), tok("i"))
	body["settings"] = withVersion(bothSettings)
	expect(t, r.patch(late.ID, body), http.StatusOK)
	if access, instagram := r.held(late.ID); access != tok("q") || instagram != tok("i") {
		t.Fatal("the upgrade didn't keep the Instagram token")
	}
}

func TestTheTwoTokensAreNeverTheSameValue(t *testing.T) {
	r := newTokenRig(t)
	expectCode(t, r.tryCreate(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("w")}), http.StatusBadRequest, string(apierr.CodeIntegrationSecretInvalid))
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	r.refused(in.ID, tokenBody("", tok("w")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	r.refused(in.ID, tokenBody(tok("i"), ""), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	r.refused(in.ID, tokenBody(tok("n"), tok("n")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	expect(t, r.patch(in.ID, tokenBody(tok("n"), tok("m"))), http.StatusOK)
	if access, instagram := r.held(in.ID); access != tok("n") || instagram != tok("m") {
		t.Fatal("distinct tokens weren't kept")
	}
}

func TestTheTokensOfTwoChannelsCannotBeExchangedInOneUpdate(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	r.refused(in.ID, tokenBody(tok("i"), tok("w")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	r.refused(in.ID, tokenBody(tok("i"), tok("n")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	r.refused(in.ID, tokenBody(tok("n"), tok("w")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)

	only := r.connect(whatsappOnly, map[string]string{"access_token": tok("w")})
	body := tokenBody(tok("x"), tok("w"))
	body["settings"] = withVersion(bothSettings)
	r.refused(only.ID, body, http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)

	upgrade := r.connect(instagramSet, map[string]string{"access_token": tok("p")})
	body = tokenBody(tok("p"), tok("q"))
	body["settings"] = withVersion(bothSettings)
	r.refused(upgrade.ID, body, http.StatusBadRequest, apierr.CodeIntegrationSecretRequired)
	body = tokenBody(tok("q"), tok("r"))
	body["settings"] = withVersion(bothSettings)
	expect(t, r.patch(upgrade.ID, body), http.StatusOK)
	if access, instagram := r.held(upgrade.ID); access != tok("q") || instagram != tok("r") {
		t.Fatal("tokens not kept")
	}
	events := r.events(r.ws, audit.IntegrationUpdated)
	if len(events) == 0 || fmt.Sprint(events[0].Details["fields"]) != "[settings provider_secret]" && fmt.Sprint(events[0].Details["fields"]) != "[provider_secret settings]" {
		t.Fatalf("audit %+v", events)
	}
}

func TestACounterpartThatCannotBeReadRefusesTheWriteUnlessTheRequestReplacesIt(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	r.damage(in.ID, secretInstagramAccessToken)
	r.refused(in.ID, tokenBody(tok("n"), ""), http.StatusConflict, apierr.CodeIntegrationSecretUnreadable)
	expect(t, r.patch(in.ID, tokenBody(tok("n"), tok("m"))), http.StatusOK)
	if access, instagram := r.held(in.ID); access != tok("n") || instagram != tok("m") {
		t.Fatal("both tokens should have been replaced")
	}
	r.damage(in.ID, "access_token")
	r.refused(in.ID, tokenBody("", tok("o")), http.StatusConflict, apierr.CodeIntegrationSecretUnreadable)
	r.damage(in.ID, "access_token")
	r.damage(in.ID, secretInstagramAccessToken)
	expect(t, r.patch(in.ID, tokenBody(tok("s"), tok("t"))), http.StatusOK)
}

func TestAnUnreadableSecretOfAnotherNameDoesNotHideADuplicateToken(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	r.damage(in.ID, "webhook_secret")
	r.refused(in.ID, tokenBody("", tok("w")), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
	r.refused(in.ID, tokenBody(tok("i"), ""), http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid)
}

func TestTheInstagramTokenIsSealedToItsRowAndNameAndNeverShown(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	other := r.connect(bothSettings, map[string]string{"access_token": tok("x"), secretInstagramAccessToken: tok("j")})
	var sealed []byte
	if err := r.db.QueryRow(`SELECT sealed FROM integration_secrets WHERE integration_id = ? AND name = ?`, in.ID, secretInstagramAccessToken).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	publicID := func(id int64) string {
		var p string
		if err := r.db.QueryRow(`SELECT public_id FROM integrations WHERE id = ?`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	own := sealRef{workspace: r.ws, id: in.ID, publicID: publicID(in.ID)}
	if plain, err := r.key.Open(sealed, own.ad(secretInstagramAccessToken)); err != nil || string(plain) != tok("i") {
		t.Fatalf("own binding: %v", err)
	}
	if _, err := r.key.Open(sealed, own.ad("access_token")); err == nil {
		t.Fatal("the sealed Instagram token opens as the access token")
	}
	if _, err := r.key.Open(sealed, sealRef{workspace: r.ws, id: other.ID, publicID: publicID(other.ID)}.ad(secretInstagramAccessToken)); err == nil {
		t.Fatal("the sealed Instagram token opens for another integration")
	}
	rec := r.patch(in.ID, tokenBody("", tok("m")))
	expect(t, rec, http.StatusOK)
	for _, body := range []string{rec.Body.String(), r.owner.do(http.MethodGet, wsPath(r.ws, "integrations"), nil).Body.String(), r.owner.do(http.MethodGet, wsPath(r.ws, fmt.Sprintf("integrations/%d", in.ID)), nil).Body.String()} {
		if strings.Contains(body, tok("m")) || strings.Contains(body, tok("i")) || !strings.Contains(body, `"instagram_access_token":"set"`) {
			t.Fatalf("a response shows the token or not its state: %s", body)
		}
	}
	events := r.events(r.ws, audit.IntegrationUpdated)
	if len(events) != 1 || fmt.Sprint(events[0].Details["fields"]) != "[provider_secret]" {
		t.Fatalf("audit %+v", events)
	}
	var leaked int
	if err := r.db.QueryRow(`SELECT count(*) FROM audit_events WHERE details LIKE ? OR details LIKE ?`, "%"+tok("m")+"%", "%instagram_access_token%").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("the token or its name reached the audit log: %d %v", leaked, err)
	}
	if strings.Contains(r.logs.String(), tok("m")) {
		t.Fatal("the token reached the log")
	}
}

func TestAFailedAuditWriteLeavesTheTokenUpdateUndone(t *testing.T) {
	r := newTokenRig(t)
	in := r.connect(bothSettings, map[string]string{"access_token": tok("w"), secretInstagramAccessToken: tok("i")})
	before := r.state(in.ID)
	if _, err := r.db.Exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	expectCode(t, r.patch(in.ID, tokenBody(tok("n"), tok("m"))), http.StatusInternalServerError, string(apierr.CodeInternal))
	if after := r.state(in.ID); after != before {
		t.Fatalf("the failed update left changes:\n%s\n%s", before, after)
	}
	if _, err := r.db.Exec(`DROP TRIGGER refuse_audit`); err != nil {
		t.Fatal(err)
	}
	expect(t, r.patch(in.ID, tokenBody(tok("n"), tok("m"))), http.StatusOK)
	if access, instagram := r.held(in.ID); access != tok("n") || instagram != tok("m") {
		t.Fatal("the retry didn't store the tokens")
	}
}
