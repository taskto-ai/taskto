package vault

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/integrations"
)

const fakeReference = "op://example-vault/example-item/password"

func accountCanary() string { return "ops_" + strings.Repeat("synthetic", 3) }

func TestProviderFailureNeverFallsBackToLocalKey(t *testing.T) {
	s := testConnector(t)
	account := accountCanary()
	const remoteKey = "synthetic-remote-canary"
	calls := 0
	working := false
	revoke := false
	s.read = func(ctx context.Context, token, ref integrations.Secret) integrations.Secret {
		calls++
		if token.Reveal() != account || ref.Reveal() != fakeReference {
			t.Fatal("unexpected provider input")
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded lookup")
		}
		if !working {
			return ""
		}
		if revoke {
			runSQL(t, s.db, "DELETE FROM workspace_key_users WHERE key_id<>1")
		}
		return remoteKey
	}
	user := "synthetic-session-cookie"
	sum := sha256.Sum256([]byte(user))
	runSQL(t, s.db, "INSERT INTO sessions(token_hash,user_id,expires_at,public_id) VALUES(?,2,'2099-01-01T00:00:00Z','test')", hex.EncodeToString(sum[:]))
	accounts := auth.New(s.db, auth.Options{InsecureCookies: true, Key: s.key})
	mux := http.NewServeMux()
	Routes(mux, accounts, s.db, s.key, s)
	sent := map[string]any{"name": "SCHEDULE", "source": "onepassword", "endpoint": "https://example.org/endpoint", "tool": "schedule", "header": "x-api-key", "users": []int64{1}, "value": account, "reference": fakeReference}
	request := func(method string, status int) string {
		t.Helper()
		data, err := json.Marshal(sent)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), method, "/api/workspaces/1/shared-keys", bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.AddCookie(&http.Cookie{Name: "taskto_session", Value: user, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s status %d want %d", method, w.Code, status)
		}
		for _, needle := range []string{remoteKey, account, fakeReference} {
			if strings.Contains(w.Body.String(), needle) {
				t.Fatal("provider inputs or output in HTTP response")
			}
		}
		return w.Body.String()
	}
	normalMux := mux
	for _, mode := range []string{"local", "local-unsafe", "off", ""} {
		isolated := NewConnectors(s.db, s.key, egress.MustParse("public"), mode)
		if isolated.read != nil {
			t.Fatalf("provider enabled in mode %q", mode)
		}
		mux = http.NewServeMux()
		Routes(mux, accounts, s.db, s.key, isolated)
		request("POST", 503)
	}
	mux = normalMux
	runSQL(t, s.db, "UPDATE sessions SET user_id=1 WHERE public_id='test'")
	request("POST", 403)
	runSQL(t, s.db, "UPDATE sessions SET user_id=2 WHERE public_id='test'")
	if calls != 0 {
		t.Fatal("refused probe reached provider")
	}
	request("POST", 503)
	if calls != 1 || strings.Contains(request("GET", 200), "SCHEDULE") {
		t.Fatal("failed probe created a key")
	}
	sent["source"] = "local"
	request("POST", 400)
	delete(sent, "reference")
	request("POST", 400)
	sent["reference"] = fakeReference
	sent["source"] = "onepassword"
	working = true
	request("POST", 204)
	if !strings.Contains(request("GET", 200), "onepassword") || calls != 2 {
		t.Fatal("missing provider entry or GET probed service")
	}
	var sealed []byte
	if err := s.db.QueryRow("SELECT sealed FROM workspace_keys WHERE source='onepassword'").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{account, fakeReference, remoteKey} {
		if bytes.Contains(sealed, []byte(v)) {
			t.Fatal("unsealed provider data")
		}
	}
	audittest.NoSecrets(t, s.db, map[string]string{"account": account, "ref": fakeReference, "field": remoteKey})
	actions := s.List(t.Context(), 1, 1, 1)
	if len(actions) != 2 {
		t.Fatal("missing granted actions")
	}
	working = false
	outbound := 0
	local := true
	s.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		outbound++
		if local {
			if r.Header.Get("Authorization") != "Bearer "+canary {
				t.Fatal("wrong local binding")
			}
		} else if r.Header.Get("X-API-Key") != remoteKey || r.Header.Get("Authorization") != "" {
			t.Fatal("provider token or wrong value sent")
		}
		return ack(outbound), nil
	})
	live := func() bool { return true }
	disabled := NewConnectors(s.db, s.key, egress.MustParse("public"), "local")
	disabled.client = s.client
	if (Action{service: disabled, owner: actions[1].owner, id: actions[1].id, version: actions[1].version}).Run(t.Context(), nil, live) || outbound != 0 {
		t.Fatal("existing provider binding usable after switching to local mode")
	}
	if actions[1].Run(t.Context(), nil, live) || calls != 3 || outbound != 0 {
		t.Fatal("provider failure sent a request or used cached value")
	}
	if !actions[0].Run(t.Context(), nil, live) || calls != 3 || outbound != 3 {
		t.Fatal("local connector affected by outage")
	}
	local = false
	outbound = 0
	working = true
	if !actions[1].Run(t.Context(), nil, live) || calls != 4 || outbound != 3 {
		t.Fatal("healthy provider did not resolve at use")
	}
	revoke = true
	if actions[1].Run(t.Context(), nil, live) || calls != 5 || outbound != 3 {
		t.Fatal("connector ran after grant revoked during provider lookup")
	}
	if actions[1].Run(t.Context(), nil, live) || calls != 5 {
		t.Fatal("revoked tool consulted provider")
	}
}

func TestProviderRefusesInvalidInputsAndOutput(t *testing.T) {
	account := integrations.Secret(accountCanary())
	for _, ref := range []string{"wrong", "op://v/i", "op://v/i/f?attribute=value", "op://v/i/f}\n{{op://other/v/item", "op://v/i/../field"} {
		if validReference(account.Reveal(), ref) {
			t.Fatal("invalid reference accepted")
		}
	}
	for _, value := range []integrations.Secret{"", account, "a\nb", integrations.Secret(strings.Repeat("z", 17<<10))} {
		result := resolve(t.Context(), func(context.Context, integrations.Secret, integrations.Secret) integrations.Secret { return value }, account, fakeReference)
		if result != "" {
			t.Fatal("unsafe provider reply")
		}
	}
}

func TestSyntheticProviderProcess(t *testing.T) {
	if os.Getenv("TASKTO_FAKE_PROVIDER") == "1" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil || string(data) != "{{ "+fakeReference+" }}" || os.Getenv("OP_SERVICE_ACCOUNT_TOKEN") != accountCanary() || os.Getenv("TASKTO_UNRELATED") != "" || os.Getenv("OP_CACHE") != "false" {
			os.Exit(1)
		}
		fmt.Fprint(os.Stderr, "untrusted diagnostic")
		fmt.Fprintln(os.Stdout, canary)
		os.Exit(0)
	}
	t.Setenv("TASKTO_UNRELATED", "sentinel")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestSyntheticProviderProcess$")
	prepareProvider(cmd, t.TempDir(), integrations.Secret(accountCanary()), fakeReference)
	cmd.Env = append(cmd.Env, "TASKTO_FAKE_PROVIDER=1")
	if got := readProvider(cmd, fakeReference); got.Reveal() != canary {
		t.Fatal("isolated synthetic provider failed")
	}
}
