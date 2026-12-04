package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/managedcred"
	"taskto.ai/taskto/internal/serverkey"
)

const brokerOriginForTests = "https://broker.example.org"

var (
	credentialSecret      = strings.Repeat("q", 30) + "x1" + strings.Repeat("-", 4)
	credentialValue       = "acme-prod." + credentialSecret
	replacementCredential = "acme-prod." + strings.Repeat("w", 36)
)

type credentialStack struct {
	*stack
	store *managedcred.Store
	key   *serverkey.Key
}

func newCredentialStack(t *testing.T) *credentialStack {
	t.Helper()
	cs := &credentialStack{}
	cs.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		cs.key = key
		cs.store = managedcred.New(sqlDB, key, brokerOriginForTests)
		o.ManagedCredential = cs.store
	})
	return cs
}

func credentialPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/managed-oauth/credential", ws)
}

func (s *credentialStack) state() string {
	s.t.Helper()
	state, err := s.store.State(context.Background())
	if err != nil {
		s.t.Fatal(err)
	}
	return state
}

func (s *credentialStack) auditActions() []string {
	s.t.Helper()
	rows, err := s.db.Query(`SELECT action || ':' || coalesce(workspace_id, 0) || ':' || details || ':' || coalesce(actor_id, 0) || ':' || target_type || ':' || coalesce(target_id, 0) FROM audit_events WHERE action LIKE 'managed_oauth_credential_%' ORDER BY id`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func (s *credentialStack) sealedRow() string {
	s.t.Helper()
	var origin string
	var sealed []byte
	err := s.db.QueryRow(`SELECT broker_origin, sealed FROM managed_oauth_credential WHERE id = 1`).Scan(&origin, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return origin + "|" + string(sealed)
}

func (s *credentialStack) set(cookie string, ws int64, value string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPut, credentialPath(ws), map[string]any{"credential": value})
}

func TestTheOperatorSetsReadsAndRemovesTheCredentialAndItIsNeverReturned(t *testing.T) {
	s := newCredentialStack(t)
	if code, body := s.browser(s.alice.cookie, http.MethodGet, credentialPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[credential:not set]" {
		t.Fatalf("before: %d %v", code, body)
	}
	code, body := s.set(s.alice.cookie, s.one, credentialValue)
	if code != http.StatusOK || fmt.Sprint(body) != "map[credential:set]" || s.state() != "set" {
		t.Fatalf("set: %d %v", code, body)
	}
	got, err := s.store.Credential(context.Background())
	if err != nil || got != credentialValue {
		t.Fatalf("the stored credential isn't the one set: %v", err)
	}
	if code, body = s.set(s.alice.cookie, s.one, replacementCredential); code != http.StatusOK {
		t.Fatalf("replace: %d %v", code, body)
	}
	if got, _ = s.store.Credential(context.Background()); got != replacementCredential {
		t.Fatal("a call that begins after a replacementCredential doesn't use the new credential")
	}
	if code, body = s.browser(s.alice.cookie, http.MethodDelete, credentialPath(s.one), nil); code != http.StatusOK || fmt.Sprint(body) != "map[credential:not set]" {
		t.Fatalf("delete: %d %v", code, body)
	}
	if _, err := s.store.Credential(context.Background()); !errors.Is(err, managedcred.ErrNotSet) {
		t.Fatalf("a call that begins after a delete still has a credential: %v", err)
	}
	if code, _ = s.browser(s.alice.cookie, http.MethodDelete, credentialPath(s.one), nil); code != http.StatusOK {
		t.Fatalf("a second delete: %d", code)
	}
	want := []string{"managed_oauth_credential_set:%d:{}:%d:workspace:%d", "managed_oauth_credential_set:%d:{}:%d:workspace:%d", "managed_oauth_credential_cleared:%d:{}:%d:workspace:%d"}
	got2 := s.auditActions()
	if len(got2) != len(want) {
		t.Fatalf("audit rows %v", got2)
	}
	for i := range want {
		if got2[i] != fmt.Sprintf(want[i], s.one, s.alice.id, s.one) {
			t.Fatalf("audit row %d: %q", i, got2[i])
		}
	}
}

func TestTheCredentialIsSealedAndInNoFileOrAuditRow(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	if row := s.sealedRow(); strings.Contains(row, credentialSecret) || strings.Contains(row, "acme-prod") {
		t.Fatal("the row holds the credential in the clear")
	}
	if rows := s.auditActions(); len(rows) != 1 || strings.Contains(rows[0], "acme") {
		t.Fatalf("audit: %v", rows)
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(credentialSecret)) || bytes.Contains(raw, []byte(credentialValue)) {
			t.Errorf("%s holds the credential in the clear", entry.Name())
		}
	}
}

func TestOnlyTheOperatorMayTouchTheCredentialAndNothingChangesOtherwise(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	before, auditBefore := s.sealedRow(), s.auditActions()
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.two, s.carol.id)
	three := s.two
	token, _ := s.newToken(s.alice.cookie, s.one, "operator-token")
	for name, tc := range map[string]struct {
		cookie string
		ws     int64
		code   int
	}{
		"a member":                          {s.bob.cookie, s.one, http.StatusForbidden},
		"an outsider of the workspace":      {s.bob.cookie, s.two, http.StatusNotFound},
		"an admin of another workspace":     {s.carol.cookie, three, http.StatusForbidden},
		"that admin on the setup workspace": {s.carol.cookie, s.one, http.StatusForbidden},
		"nobody":                            {"", s.one, http.StatusUnauthorized},
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
			var body any
			if method == http.MethodPut {
				body = map[string]any{"credential": replacementCredential}
			}
			code, reply := s.browser(tc.cookie, method, credentialPath(tc.ws), body)
			if code != tc.code || strings.Contains(fmt.Sprint(reply), credentialSecret) {
				t.Errorf("%s %s: %d %v", name, method, code, reply)
			}
		}
	}
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		var body any
		if method == http.MethodPut {
			body = map[string]any{"credential": replacementCredential}
		}
		viaToken := s.request(method, credentialPath(s.one), body, bearer(token))
		withSession := s.request(method, credentialPath(s.one), body, sameOrigin(s.alice.cookie), bearer(token))
		for name, rec := range map[string]int{"a token": viaToken.Code, "a token beside the operator's session": withSession.Code} {
			if rec != http.StatusForbidden {
				t.Errorf("%s %s: %d", name, method, rec)
			}
		}
		if decode(withSession)["code"] != "token_refused" {
			t.Errorf("%s: %v", method, decode(withSession))
		}
	}
	if s.sealedRow() != before || fmt.Sprint(s.auditActions()) != fmt.Sprint(auditBefore) {
		t.Fatal("a refused request changed the credential or the audit log")
	}
}

func TestADirectChangeByANonOperatorChangesNothing(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	before, auditBefore := s.sealedRow(), s.auditActions()
	ctx := context.Background()
	if err := s.store.Set(ctx, s.bob.id, replacementCredential); !errors.Is(err, managedcred.ErrNotOperator) {
		t.Fatalf("set by a member: %v", err)
	}
	if err := s.store.Clear(ctx, s.bob.id); !errors.Is(err, managedcred.ErrNotOperator) {
		t.Fatalf("clear by a member: %v", err)
	}
	s.demote(s.alice.id)
	if err := s.store.Set(ctx, s.alice.id, replacementCredential); !errors.Is(err, managedcred.ErrNotOperator) {
		t.Fatalf("set by an operator who lost the role: %v", err)
	}
	if s.sealedRow() != before || fmt.Sprint(s.auditActions()) != fmt.Sprint(auditBefore) {
		t.Fatal("a refused change was written")
	}
}

func TestTheAuditEventGoesToTheSetupWorkspaceWhicheverWorkspaceTheURLNames(t *testing.T) {
	s := newCredentialStack(t)
	if code, body := s.set(s.alice.cookie, s.two, credentialValue); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, credentialPath(s.two), nil); code != http.StatusOK {
		t.Fatal(code)
	}
	for _, row := range s.auditActions() {
		if !strings.Contains(row, fmt.Sprintf(":%d:{}:%d:workspace:%d", s.one, s.alice.id, s.one)) {
			t.Fatalf("an event isn't in the setup workspace with empty details: %q", row)
		}
	}
	if len(s.auditActions()) != 2 {
		t.Fatalf("%v", s.auditActions())
	}
}

func TestAFailedAuditWriteRollsBackTheChange(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	before := s.sealedRow()
	s.exec(`CREATE TRIGGER audit_refuses BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'managed_oauth_credential_%' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if code, _ := s.set(s.alice.cookie, s.one, replacementCredential); code != http.StatusInternalServerError {
		t.Fatalf("set: %d", code)
	}
	if s.sealedRow() != before {
		t.Fatal("a set whose audit write failed was kept")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, credentialPath(s.one), nil); code != http.StatusInternalServerError {
		t.Fatalf("delete: %d", code)
	}
	if s.sealedRow() != before || s.state() != "set" {
		t.Fatal("a delete whose audit write failed was kept")
	}
}

func TestABadPutKeepsTheOldCredentialAndEchoesNothing(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	before, auditBefore := s.sealedRow(), s.auditActions()
	sentinel := "SUBMITTED-" + strings.Repeat("z", 40)
	var lastCode any
	post := func(contentType, body string) int {
		rec := s.request(http.MethodPut, credentialPath(s.one), nil, sameOrigin(s.alice.cookie), func(r *http.Request) {
			r.Body = nopCloser{strings.NewReader(body)}
			r.ContentLength = int64(len(body))
			if contentType != "" {
				r.Header.Set("Content-Type", contentType)
			}
		})
		lastCode = decode(rec)["code"]
		if strings.Contains(rec.Body.String(), sentinel) {
			t.Errorf("the reply repeats the submitted value: %s", rec.Body)
		}
		return rec.Code
	}
	cases := map[string]string{
		"not json":            `{`,
		"unknown field":       `{"credential":"` + replacementCredential + `","more":1}`,
		"second value":        `{"credential":"` + replacementCredential + `"} {}`,
		"no dot":              `{"credential":"` + sentinel + `"}`,
		"short secret":        `{"credential":"acme.` + sentinel[:20] + `"}`,
		"capital id":          `{"credential":"Acme.` + sentinel + `"}`,
		"padded":              `{"credential":" ` + replacementCredential + `"}`,
		"newline":             `{"credential":"` + replacementCredential + `\n"}`,
		"over the body size":  `{"credential":"acme.` + strings.Repeat("a", 2000) + sentinel + `"}`,
		"a number":            `{"credential":5}`,
		"empty":               `{"credential":""}`,
		"duplicate then null": `{"credential":"` + replacementCredential + `","credential":null}`,
		"null then duplicate": `{"credential":null,"credential":"` + replacementCredential + `"}`,
		"two strings":         `{"credential":"` + replacementCredential + `","credential":"` + replacementCredential + `"}`,
		"only null":           `{"credential":null}`,
	}
	for name, body := range cases {
		if code := post("application/json", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	oversize := post("application/json", cases["over the body size"])
	if oversize != http.StatusBadRequest || lastCode != "invalid_json" {
		t.Errorf("oversize: %d %v", oversize, lastCode)
	}
	if code := post("text/plain", `{"credential":"`+replacementCredential+`"}`); code == http.StatusOK {
		t.Error("a body that isn't JSON by its type was accepted")
	}
	if s.sealedRow() != before || fmt.Sprint(s.auditActions()) != fmt.Sprint(auditBefore) {
		t.Fatal("a refused PUT changed the credential or the audit log")
	}
}

type nopCloser struct{ *strings.Reader }

func (nopCloser) Close() error { return nil }

func TestACrossSiteChangeIsRefusedByTheSessionGuard(t *testing.T) {
	s := newCredentialStack(t)
	s.set(s.alice.cookie, s.one, credentialValue)
	before, auditBefore := s.sealedRow(), s.auditActions()
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		var body any
		if method == http.MethodPut {
			body = map[string]any{"credential": replacementCredential}
		}
		rec := s.request(method, credentialPath(s.one), body, func(r *http.Request) {
			r.Header.Set("Sec-Fetch-Site", "cross-site")
			r.Header.Set("Cookie", "taskto_session="+s.alice.cookie)
		})
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", method, rec.Code)
		}
	}
	if s.sealedRow() != before || fmt.Sprint(s.auditActions()) != fmt.Sprint(auditBefore) {
		t.Fatal("a cross-site request changed the credential or the audit log")
	}
}

func TestTheCredentialRoutesDoNotExistWithoutABroker(t *testing.T) {
	s := newStack(t)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if code, _ := s.browser(s.alice.cookie, method, credentialPath(s.one), map[string]any{"credential": credentialValue}); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d", method, code)
		}
	}
}

func TestACredentialIsOnlyReadForTheBrokerItWasSetFor(t *testing.T) {
	s := newCredentialStack(t)
	ctx := context.Background()
	s.set(s.alice.cookie, s.one, credentialValue)
	other := managedcred.New(s.db, s.key, "https://other.example.org")
	if state, err := other.State(ctx); err != nil || state != "not set" {
		t.Fatalf("another broker: %q %v", state, err)
	}
	if _, err := other.Credential(ctx); !errors.Is(err, managedcred.ErrNotSet) {
		t.Fatalf("another broker got the credential: %v", err)
	}
	s.exec(`UPDATE managed_oauth_credential SET broker_origin = ?`, "https://other.example.org")
	if _, err := other.Credential(ctx); !errors.Is(err, managedcred.ErrNotSet) {
		t.Fatalf("a row whose origin was changed under its ciphertext was opened: %v", err)
	}
	s.exec(`UPDATE managed_oauth_credential SET broker_origin = ?`, brokerOriginForTests)
	if _, err := s.store.Credential(ctx); err != nil {
		t.Fatalf("restoring the origin: %v", err)
	}
	s.exec(`UPDATE managed_oauth_credential SET sealed = x'00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff'`)
	if state, _ := s.store.State(ctx); state != "not set" {
		t.Fatalf("a corrupt row reads as %q", state)
	}
	s.set(s.alice.cookie, s.one, credentialValue)
	otherKey, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := managedcred.New(s.db, otherKey, brokerOriginForTests).Credential(ctx); !errors.Is(err, managedcred.ErrNotSet) {
		t.Fatalf("a replaced server key opened the row: %v", err)
	}
}
