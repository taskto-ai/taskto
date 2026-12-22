package serversettings

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db/dbtest"
)

const origin = "https://taskto.example.com"

type signInWorld struct {
	*world
	s   *Service
	acc *auth.Service
}

func newSignInWorld(t *testing.T) *signInWorld { return newSignInWorldWith(t, withPublicURL) }

func newSavedURLWorld(t *testing.T) *signInWorld {
	t.Helper()
	w := newSignInWorldWith(t, nil)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('public_url', ?, '2026-12-05T00:00:00Z')`, origin)
	return w
}

func newSignInWorldWith(t *testing.T, args []string) *signInWorld {
	t.Helper()
	w := newWorld(t)
	s := w.service(host(t, args, nil), "public_url")
	acc := auth.New(w.db, auth.Options{Key: w.key})
	s.accounts = acc
	return &signInWorld{world: w, s: s, acc: acc}
}

func providerConfig(id, secret string) auth.SSOProvider {
	return auth.SSOProvider{ID: id, Name: "Provider " + id, Issuer: "https://" + id + ".example.com/", ClientID: "client-" + id,
		ClientSecret: secret, Scopes: []string{"openid", "email", "profile"}, Screen: true}
}

func (w *signInWorld) link(id, subject string, user int64) {
	w.exec(`INSERT INTO user_identities (issuer, subject, user_id) VALUES (?, ?, ?)`, "https://"+id+".example.com/", subject, user)
}

func (w *signInWorld) signedIn(id, secret, subject string) auth.SignIn {
	return auth.SignIn{Method: "sso", Binding: w.acc.SignInBinding(providerConfig(id, secret), subject, origin), At: time.Now()}
}

func (w *signInWorld) put(actor int64, in auth.SSOInput, signIn auth.SignIn) error {
	return w.change2(actor, providerChange{id: in.ID, in: in}, signIn)
}

func (w *signInWorld) remove(actor int64, id string, signIn auth.SignIn) error {
	return w.change2(actor, providerChange{id: id, remove: true}, signIn)
}

func (w *signInWorld) change2(actor int64, c providerChange, signIn auth.SignIn) error {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := w.s.ChangeProvider(context.Background(), tx, actor, c, signIn); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return nil
}

func (w *signInWorld) patch(actor int64, signIn auth.SignIn, changes ...Change) error {
	w.t.Helper()
	_, err := w.proven(w.s, actor, Proof{SignIn: signIn}, changes...)
	return err
}

func (w *signInWorld) saved(name string) string {
	w.t.Helper()
	var v string
	_ = w.db.QueryRow(`SELECT COALESCE(value, '') FROM server_settings WHERE name = ?`, name).Scan(&v)
	return v
}

func (w *signInWorld) unchanged(label string, f func()) {
	w.t.Helper()
	rows, events, providers, audits := w.rows(), w.events(), w.providerRows(), w.providerEvents()
	revisions := w.count(`SELECT count(DISTINCT revision) FROM sso_providers`)
	f()
	if w.rows() != rows || w.events() != events || w.providerRows() != providers || w.providerEvents() != audits ||
		w.count(`SELECT count(DISTINCT revision) FROM sso_providers`) != revisions {
		w.t.Errorf("%s wrote something", label)
	}
}

func (w *signInWorld) twoProviders() {
	w.t.Helper()
	w.save(w.s, "a", testSecret)
	w.save(w.s, "b", testSecret)
	w.link("a", "sub-a", w.op)
	w.link("b", "sub-b", w.op)
}

func TestPasswordsGoOffOnlyForASessionWhoseProviderWillBootAgain(t *testing.T) {
	off := Set("disable_password_login", "true")
	type step func(w *signInWorld)
	saveProvider := func(w *signInWorld, in auth.SSOInput) {
		if err := w.put(w.op, in, auth.SignIn{}); err != nil {
			t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		signIn func(w *signInWorld) auth.SignIn
		before step
	}{
		"a password session":                 {func(*signInWorld) auth.SignIn { return auth.SignIn{Method: "password", At: time.Now()} }, nil},
		"no session":                         {func(*signInWorld) auth.SignIn { return auth.SignIn{} }, nil},
		"a provider session with no binding": {func(*signInWorld) auth.SignIn { return auth.SignIn{Method: "sso", At: time.Now()} }, nil},
		"a secret saved since":               {nil, func(w *signInWorld) { w.save(w.s, "a", "another-"+"secret-value") }},
		"a client saved since": {nil, func(w *signInWorld) {
			in := input("a", testSecret)
			in.ClientID = "other-client"
			saveProvider(w, in)
		}},
		"scopes saved since": {nil, func(w *signInWorld) {
			in := input("a", "")
			in.Scopes = []string{"openid", "email", "profile", "forbidden_scope"}
			saveProvider(w, in)
		}},
		"trust_email saved since": {nil, func(w *signInWorld) {
			in := input("a", "")
			in.TrustEmail = true
			saveProvider(w, in)
		}},
		"another subject linked": {nil, func(w *signInWorld) {
			w.exec(`UPDATE user_identities SET subject = 'sub-z' WHERE user_id = ? AND issuer = 'https://a.example.com/'`, w.op)
		}},
		"no identity linked": {nil, func(w *signInWorld) { w.exec(`DELETE FROM user_identities WHERE user_id = ?`, w.op) }},
		"a provider that was removed": {nil, func(w *signInWorld) {
			if err := w.remove(w.op, "a", auth.SignIn{}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSignInWorld(t)
			w.twoProviders()
			signIn := w.signedIn("a", testSecret, "sub-a")
			if tt.before != nil {
				tt.before(w)
			} else {
				signIn = tt.signIn(w)
			}
			w.unchanged(name, func() {
				refusal(t, w.patch(w.op, signIn, off), KindInvalid, ReasonProviderSignIn)
			})
			if w.saved("disable_password_login") != "" {
				t.Error("the setting was saved")
			}
		})
	}
	w3 := newSignInWorld(t)
	w3.twoProviders()
	if err := w3.patch(w3.op, w3.signedIn("a", testSecret, "sub-a"), off); err != nil {
		t.Fatal(err)
	}
	if w3.saved("disable_password_login") != "true" || w3.events() != 1 {
		t.Fatalf("saved %q, %d events", w3.saved("disable_password_login"), w3.events())
	}
}

func TestACallbackOriginAndAPublicURLEditAreHeldToTheSameRule(t *testing.T) {
	w := newSavedURLWorld(t)
	w.twoProviders()
	signIn := w.signedIn("a", testSecret, "sub-a")
	w.unchanged("an origin change with the switch", func() {
		refusal(t, w.patch(w.op, signIn, Set("disable_password_login", "true"), Set("public_url", "https://moved.example.com")), KindInvalid, ReasonProviderSignIn)
	})
	if err := w.patch(w.op, signIn, Set("disable_password_login", "true")); err != nil {
		t.Fatal(err)
	}
	w.unchanged("an origin change while off", func() {
		refusal(t, w.patch(w.op, signIn, Set("public_url", "https://moved.example.com")), KindInvalid, ReasonProviderSignIn)
		refusal(t, w.patch(w.op, auth.SignIn{Method: "password"}, Set("public_url", "https://moved.example.com")), KindInvalid, ReasonProviderSignIn)
	})
	if err := w.patch(w.op, signIn, Set("public_url", origin+"/")); err != nil {
		t.Fatalf("the same origin spelled with a slash: %v", err)
	}
}

func TestWhilePasswordsAreOffNoProviderChangeTakesTheOperatorsRouteAway(t *testing.T) {
	w := newSavedURLWorld(t)
	w.twoProviders()
	signIn := w.signedIn("a", testSecret, "sub-a")
	if err := w.patch(w.op, signIn, Set("disable_password_login", "true")); err != nil {
		t.Fatal(err)
	}
	w.unchanged("a secret change of the provider signed in with", func() {
		refusal(t, w.put(w.op, input("a", "another-"+"secret-value"), signIn), KindInvalid, ReasonProviderSignIn)
	})
	w.unchanged("its removal", func() { refusal(t, w.remove(w.op, "a", signIn), KindInvalid, ReasonProviderSignIn) })
	w.unchanged("an edit by a password session", func() {
		wider := input("b", "")
		wider.Scopes = []string{"openid", "email", "profile", "forbidden_scope"}
		refusal(t, w.put(w.op, wider, auth.SignIn{Method: "password"}), KindInvalid, ReasonProviderSignIn)
		refusal(t, w.put(w.op, wider, auth.SignIn{}), KindInvalid, ReasonProviderSignIn)
	})
	bs := input("b", "")
	bs.Name = "Renamed"
	if err := w.put(w.op, bs, signIn); err != nil {
		t.Fatalf("an unrelated provider can't be edited: %v", err)
	}
	if err := w.remove(w.op, "b", signIn); err != nil {
		t.Fatalf("an unrelated provider can't be removed: %v", err)
	}
	w.unchanged("the last provider", func() {
		refusal(t, w.remove(w.op, "a", signIn), KindInvalid, ReasonLastProvider)
	})
	if err := w.put(w.op, input("c", testSecret), signIn); err != nil {
		t.Fatalf("adding a provider beside the one signed in with: %v", err)
	}
	w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'c'`)
	w.unchanged("the last usable provider beside an unusable row", func() {
		refusal(t, w.remove(w.op, "a", signIn), KindInvalid, ReasonLastProvider)
	})
}

func TestARenameThatLeavesTheSignInConfigurationAloneNeedsNoProviderSession(t *testing.T) {
	w := newSavedURLWorld(t)
	w.twoProviders()
	signIn := w.signedIn("a", testSecret, "sub-a")
	if err := w.patch(w.op, signIn, Set("disable_password_login", "true")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		renamed := input(id, "")
		renamed.Name = "Renamed " + id
		if err := w.put(w.op, renamed, auth.SignIn{Method: "password"}); err != nil {
			t.Fatalf("a name-only save of %s by a password session: %v", id, err)
		}
	}
	w.exec(`UPDATE users SET password_hash = '' WHERE id = ?`, w.op)
	renamed := input("b", "")
	renamed.Name = "Renamed again"
	if err := w.put(w.op, renamed, auth.SignIn{Method: "password"}); err != nil {
		t.Fatalf("a name-only save by an operator with no password: %v", err)
	}
}

func TestTurningPasswordsBackOnNeedsTheFreshProofAlone(t *testing.T) {
	w := newSignInWorld(t)
	w.twoProviders()
	signIn := w.signedIn("a", testSecret, "sub-a")
	if err := w.patch(w.op, signIn, Set("disable_password_login", "true")); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'a'`)
	if err := w.patch(w.op, auth.SignIn{Method: "password"}, Set("disable_password_login", "false")); err != nil {
		t.Fatalf("passwords can't be turned back on with a broken provider: %v", err)
	}
	if err := w.patch(w.op, auth.SignIn{Method: "password"}, Set("disable_password_login", "true")); err == nil {
		t.Fatal("turned off again by a password session")
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', '2026-12-05T00:00:00Z') ON CONFLICT (name) DO UPDATE SET value = 'true'`)
	if err := w.patch(w.op, auth.SignIn{Method: "password"}, Clear("disable_password_login")); err != nil {
		t.Fatalf("clearing the saved value: %v", err)
	}
}

func TestAPasswordlessOperatorAlwaysKeepsARouteWhateverThePasswordSwitchSays(t *testing.T) {
	w := newSavedURLWorld(t)
	w.twoProviders()
	w.exec(`UPDATE users SET password_hash = '' WHERE id = ?`, w.op)
	signIn := w.signedIn("a", testSecret, "sub-a")
	w.unchanged("the operator's own provider", func() {
		refusal(t, w.put(w.op, input("a", "another-"+"secret-value"), signIn), KindInvalid, ReasonProviderSignIn)
		refusal(t, w.remove(w.op, "a", signIn), KindInvalid, ReasonProviderSignIn)
		refusal(t, w.patch(w.op, signIn, Set("public_url", "https://moved.example.com")), KindInvalid, ReasonProviderSignIn)
		refusal(t, w.remove(w.op, "b", auth.SignIn{Method: "password"}), KindInvalid, ReasonProviderSignIn)
	})
	if err := w.put(w.op, input("b", ""), signIn); err != nil {
		t.Fatalf("an unrelated provider: %v", err)
	}
	if err := w.remove(w.op, "b", signIn); err != nil {
		t.Fatal(err)
	}
	other := newSignInWorld(t)
	other.twoProviders()
	if err := other.put(other.op, input("a", "another-"+"secret-value"), auth.SignIn{}); err != nil {
		t.Fatalf("a password operator with passwords on is held to the rule: %v", err)
	}
}

func TestAProviderRepairedUnderASavedSwitchNeedsTheRouteToo(t *testing.T) {
	w := newSignInWorld(t)
	w.save(w.s, "a", testSecret)
	w.link("a", "sub-a", w.op)
	w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'a'`)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', '2026-12-05T00:00:00Z')`)
	if got := find(t, w.s, "disable_password_login"); got.SavedIgnored == false && got.Value == "true" {
		t.Fatalf("a switch with no usable provider applies: %+v", got)
	}
	repair := input("a", testSecret)
	w.unchanged("a repair by a password session", func() {
		refusal(t, w.put(w.op, repair, auth.SignIn{Method: "password"}), KindInvalid, ReasonProviderSignIn)
	})
	if err := w.put(w.op, repair, w.signedIn("a", testSecret, "sub-a")); err != nil {
		t.Fatalf("a repair by the session of the repaired provider: %v", err)
	}
}

func TestAHostThatNamesTheProvidersOwnsThePasswordSwitchToo(t *testing.T) {
	for name, args := range map[string][]string{
		"a file":     {"-sso-providers", "/etc/taskto/sso.json"},
		"empty path": {"-sso-providers="},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.service(host(t, append(slices.Clone(withPublicURL), args...), nil))
			refusal(t, s.Update(context.Background(), w.op, []Change{Set("disable_password_login", "true")}), KindPinned, "")
			_, err := w.proven(s, w.op, Proof{}, Set("disable_password_login", "true"))
			refusal(t, err, KindPinned, "")
			_, err = w.proven(s, w.op, Proof{}, Clear("disable_password_login"))
			refusal(t, err, KindPinned, "")
			w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', '2026-12-05T00:00:00Z')`)
			cfg, err := s.Overlay(context.Background())
			if err != nil || cfg.DisablePasswordLogin {
				t.Fatalf("a saved switch applies under the host's providers: %v %v", cfg.DisablePasswordLogin, err)
			}
			if got := find(t, s, "disable_password_login"); got.Editable || got.Source != SourceHost || got.Value != "false" {
				t.Fatalf("%+v", got)
			}
		})
	}
	w := newWorld(t)
	s := w.service(host(t, append([]string{"-sso-providers", "/etc/taskto/sso.json", "-disable-password-login"}, withPublicURL...), nil))
	_, err := w.proven(s, w.op, Proof{}, Clear("disable_password_login"))
	refusal(t, err, KindPinned, "")
}

func TestThePasswordSwitchNamesWhatPinsItWhetherTheSwitchOrTheProviders(t *testing.T) {
	for name, tt := range map[string]struct {
		args     []string
		vars     map[string]string
		flag     string
		variable string
		source   string
	}{
		"its own flag":            {[]string{"-sso-providers", "/etc/taskto/sso.json", "-disable-password-login"}, nil, "disable-password-login", "TASKTO_DISABLE_PASSWORD_LOGIN", "flag"},
		"its own variable":        {[]string{"-sso-providers", "/etc/taskto/sso.json"}, map[string]string{"TASKTO_DISABLE_PASSWORD_LOGIN": "true"}, "disable-password-login", "TASKTO_DISABLE_PASSWORD_LOGIN", "env"},
		"the providers' flag":     {[]string{"-sso-providers", "/etc/taskto/sso.json"}, nil, "sso-providers", "TASKTO_SSO_PROVIDERS", "flag"},
		"the providers' empty":    {[]string{"-sso-providers="}, nil, "sso-providers", "TASKTO_SSO_PROVIDERS", "flag"},
		"the providers' variable": {nil, map[string]string{"TASKTO_SSO_PROVIDERS": "/etc/taskto/sso.json"}, "sso-providers", "TASKTO_SSO_PROVIDERS", "env"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			env := map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com"}
			maps.Copy(env, tt.vars)
			s := w.service(host(t, tt.args, env))
			got := find(t, s, "disable_password_login")
			if got.Source != SourceHost || got.HostSource != tt.source || got.Flag != tt.flag || got.Env != tt.variable || got.Editable {
				t.Fatalf("%+v", got)
			}
		})
	}
	w := newWorld(t)
	s := w.service(host(t, withPublicURL, nil))
	if got := find(t, s, "disable_password_login"); got.Source == SourceHost || got.Flag != "disable-password-login" || got.Env != "TASKTO_DISABLE_PASSWORD_LOGIN" {
		t.Fatalf("an unpinned switch: %+v", got)
	}
}

func TestASavedSwitchSurvivesAnUnrelatedBadValueOnlyWhileAProviderIsUsable(t *testing.T) {
	for name, usable := range map[string]bool{"usable provider": true, "no usable provider": false} {
		t.Run(name, func(t *testing.T) {
			w := newSignInWorld(t)
			w.save(w.s, "a", testSecret)
			if !usable {
				w.exec(`UPDATE sso_providers SET issuer = 'https://changed.example.com/' WHERE id = 'a'`)
			}
			w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('disable_password_login', 'true', '2026-12-05T00:00:00Z')`)
			w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_port', '25', '2026-12-05T00:00:00Z')`)
			cfg, err := w.service(host(t, withPublicURL, nil), "public_url", "smtp_port").Overlay(context.Background())
			if err != nil || cfg.DisablePasswordLogin != usable {
				t.Fatalf("passwords off = %v, want %v (%v)", cfg.DisablePasswordLogin, usable, err)
			}
		})
	}
}

func TestTheListSaysHowManyMembersOnlyHaveAPassword(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	count := func() int {
		t.Helper()
		list, err := w.s.Providers(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return list.PasswordOnlyMembers
	}
	if count() != 0 {
		t.Fatal("members counted with no provider")
	}
	w.save(w.s, "a", testSecret)
	if count() != 3 {
		t.Fatalf("count = %d, want the three people with a password", count())
	}
	w.link("a", "sub-m", w.member)
	other := w.exec(`INSERT INTO workspaces (name) VALUES ('Third')`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, other, w.admin)
	if got := count(); got != 2 {
		t.Fatalf("count = %d, want 2: a person in two workspaces counts once and a linked one not at all", got)
	}
	w.exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.admin)
	w.exec(`UPDATE users SET password_hash = '' WHERE id = ?`, w.op)
	if got := count(); got != 0 {
		t.Fatalf("count = %d: a disabled person or one with no password counts", got)
	}
	w.exec(`UPDATE users SET disabled_at = NULL, password_hash = 'x'`)
	pinned := w.service(host(t, append([]string{"-sso-providers="}, withPublicURL...), nil))
	list, err := pinned.Providers(ctx)
	if err != nil || list.PasswordOnlyMembers != 0 || list.PinnedBy == "" || len(list.Providers) != 1 {
		t.Fatalf("under a pin with saved rows shown but inactive: %+v %v", list, err)
	}
	none := w.service(host(t, nil, nil))
	if list, _ := none.Providers(ctx); list.PasswordOnlyMembers != 0 {
		t.Fatalf("with no public URL: %d", list.PasswordOnlyMembers)
	}
}

func TestTheProviderListIsReadWhileAnotherWriteIsOpen(t *testing.T) {
	w := newSignInWorld(t)
	w.save(w.s, "a", testSecret)
	var tx *sql.Tx
	var err error
	dbtest.Apart(func() {
		if tx, err = w.db.Begin(); err == nil {
			_, err = tx.Exec(`INSERT INTO user_identities (issuer, subject, user_id) VALUES ('https://a.example.com/', 'sub-open', ?)`, w.member)
		}
	})
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	list, err := w.s.Providers(ctx)
	if err != nil || len(list.Providers) != 1 || list.PasswordOnlyMembers != 3 {
		t.Fatalf("the list waits for the open write or reads it: %+v %v", list, err)
	}
}

func TestAnUnusableRowsIssuerDoesNotCountAsAWayToSignIn(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	w.save(w.s, "a", testSecret)
	w.save(w.s, "b", testSecret)
	w.exec(`UPDATE sso_providers SET issuer = 'https://c.example.com/' WHERE id = 'b'`)
	w.link("c", "sub-c", w.member)
	list, err := w.s.Providers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if list.PasswordOnlyMembers != 3 {
		t.Fatalf("count = %d: a person linked only at the issuer of a row that can't start is counted as having a way in", list.PasswordOnlyMembers)
	}
	w.link("a", "sub-a", w.member)
	if list, err = w.s.Providers(ctx); err != nil || list.PasswordOnlyMembers != 2 {
		t.Fatalf("count = %d, want 2 once the person is linked at a provider that starts (%v)", list.PasswordOnlyMembers, err)
	}
}

func TestTheMemberCountIsReadFromTheSameMomentAsTheProviders(t *testing.T) {
	ctx := context.Background()
	w := newSignInWorld(t)
	w.save(w.s, "a", testSecret)
	before, err := w.s.Providers(ctx)
	if err != nil || before.PasswordOnlyMembers != 3 {
		t.Fatalf("%+v %v", before, err)
	}
	done := make(chan error, 1)
	w.s.beforeCount = func() {
		w.s.beforeCount = nil
		go func() {
			var err error
			for _, q := range []string{
				`DELETE FROM sso_providers WHERE id = 'a'`,
				`INSERT INTO user_identities (issuer, subject, user_id) VALUES ('https://a.example.com/', 'sub-late', ` + strconv.FormatInt(w.member, 10) + `)`,
			} {
				if _, err = w.db.Exec(q); err != nil {
					break
				}
			}
			done <- err
		}()
		select {
		case err := <-done:
			done <- err
		case <-time.After(300 * time.Millisecond):
		}
	}
	during, err := w.s.Providers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if during.PasswordOnlyMembers != before.PasswordOnlyMembers {
		t.Fatalf("the count of %d was taken from another moment than the providers (before the change: %d)", during.PasswordOnlyMembers, before.PasswordOnlyMembers)
	}
}

func TestAnUnprovenWriteOfThePublicURLIsRefusedOnceProvidersExist(t *testing.T) {
	w := newSavedURLWorld(t)
	w.save(w.s, "a", testSecret)
	_, err := w.s.Apply(context.Background(), w.op, []Change{Set("public_url", "https://moved.example.com")})
	refusal(t, err, KindProof, "")
	if w.rows() != 1 || w.events() != 0 {
		t.Fatal("wrote")
	}
}

func TestThePasswordSwitchIsNotWrittenWithoutProof(t *testing.T) {
	w := newSignInWorld(t)
	w.twoProviders()
	for _, c := range []Change{Set("disable_password_login", "true"), Clear("disable_password_login")} {
		refusal(t, w.s.Update(context.Background(), w.op, []Change{c}), KindProof, "")
	}
	if w.rows() != 0 {
		t.Fatal("wrote")
	}
}

func TestTheCountFollowsTheHostsProvidersWhenTheHostNamesThem(t *testing.T) {
	w := newWorld(t)
	file := auth.SSOProvider{ID: "host", Name: "Host", Issuer: "https://host.example.com/", ClientID: "c", ClientSecret: "s", Scopes: []string{"openid"}}
	s := w.service(host(t, append([]string{"-sso-providers", "/etc/taskto/sso.json"}, withPublicURL...), nil))
	s.accounts = auth.New(w.db, auth.Options{Key: w.key, SSO: []auth.SSOProvider{file}})
	count := func() int {
		t.Helper()
		list, err := s.Providers(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return list.PasswordOnlyMembers
	}
	if got := count(); got != 3 {
		t.Fatalf("count = %d, want 3", got)
	}
	w.exec(`INSERT INTO user_identities (issuer, subject, user_id) VALUES ('https://host.example.com/', 'sub-m', ?)`, w.member)
	if got := count(); got != 2 {
		t.Fatalf("count = %d, want 2", got)
	}
}

func TestAProviderChangeCantDropTheSwitchBecauseAnotherSavedValueIsBad(t *testing.T) {
	w := newSignInWorld(t)
	w.s = w.service(host(t, withPublicURL, nil), "public_url", "smtp_port")
	w.s.accounts = w.acc
	w.twoProviders()
	signIn := w.signedIn("a", testSecret, "sub-a")
	if err := w.patch(w.op, signIn, Set("disable_password_login", "true")); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM sso_providers WHERE id = 'b'`)
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_port', '25', '2026-12-05T00:00:00Z')`)
	w.unchanged("the last provider with an unrelated bad value saved", func() {
		refusal(t, w.remove(w.op, "a", signIn), KindInvalid, ReasonLastProvider)
		refusal(t, w.remove(w.op, "a", auth.SignIn{}), KindInvalid, ReasonLastProvider)
	})
}
