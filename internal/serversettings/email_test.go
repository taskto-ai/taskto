package serversettings

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/config"
)

func (w *world) production(cfg config.Config) *Service {
	w.t.Helper()
	s, err := New(w.db, w.key, cfg, Options{Now: func() time.Time { return time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

func smtpSettings(pairs ...string) []Change {
	var out []Change
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Set(pairs[i], pairs[i+1]))
	}
	return out
}

func refusedAs(t *testing.T, err error, kind Kind, reason Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != kind || e.Reason != reason {
		t.Fatalf("err = %v, want %s %s", err, kind, reason)
	}
}

func TestASavedPasswordGoesWithAUsernameAHostAndASender(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	base := smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org")

	refusedAs(t, s.Update(ctx, w.op, append(base, Set("smtp_password", "the-password"))), KindInvalid, ReasonCombination)
	refusedAs(t, s.Update(ctx, w.op, append(base, Set("smtp_username", "robot"))), KindInvalid, ReasonCombination)
	refusedAs(t, s.Update(ctx, w.op, smtpSettings("smtp_username", "robot", "smtp_password", "the-password")), KindInvalid, ReasonCombination)
	refusedAs(t, s.Update(ctx, w.op, append(smtpSettings("smtp_security", "none"), append(base, smtpSettings("smtp_username", "robot", "smtp_password", "the-password")...)...)), KindInvalid, ReasonCombination)
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("a refused request wrote %d rows and %d events", w.rows(), w.events())
	}

	if err := s.Update(ctx, w.op, append(base, smtpSettings("smtp_username", "robot", "smtp_password", "the-password")...)); err != nil {
		t.Fatal(err)
	}
	refusedAs(t, s.Update(ctx, w.op, []Change{Clear("smtp_password")}), KindInvalid, ReasonCombination)
	refusedAs(t, s.Update(ctx, w.op, []Change{Clear("smtp_host")}), KindInvalid, ReasonCombination)
	refusedAs(t, s.Update(ctx, w.op, []Change{Clear("smtp_username")}), KindInvalid, ReasonCombination)
	if err := s.Update(ctx, w.op, []Change{Clear("smtp_password"), Clear("smtp_username")}); err != nil {
		t.Fatalf("clearing the pair together: %v", err)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("smtp_host"), Clear("smtp_from")}); err != nil {
		t.Fatalf("clearing the server: %v", err)
	}
	if w.rows() != 0 {
		t.Fatalf("%d rows left", w.rows())
	}
}

func TestAHostThatNamesThePasswordFileKeepsThePasswordOffTheScreen(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	free := w.production(host(t, nil, nil))
	if err := free.Update(ctx, w.op, smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org", "smtp_username", "robot", "smtp_password", "an-older-saved-password")); err != nil {
		t.Fatal(err)
	}
	pinned := host(t, []string{"-smtp-host", "mail.example.org", "-smtp-from", "taskto@example.org", "-smtp-username", "robot", "-smtp-password-file", "/secrets/smtp"}, nil)
	s := w.production(pinned)
	err := s.Update(ctx, w.op, []Change{Set("smtp_password", "from-the-screen")})
	refusedAs(t, err, KindPinned, "")
	if got := find(t, s, "smtp_password"); got.Source != SourceHost || got.Editable || got.Value != StateSet {
		t.Fatalf("%+v", got)
	}
	got, err := s.Resolve(ctx)
	if err != nil || len(got.Secrets) != 0 || got.Config.SMTPPasswordSaved {
		t.Fatalf("a row under a pinned password was used: %+v %v", got, err)
	}
	if _, ok, _ := s.Secret(ctx, "smtp_password"); ok {
		t.Fatal("a pinned password was handed out from the database")
	}
}

func TestOnlyTheSecretsOfTheValidatedSnapshotAreHandedOut(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	first := w.production(host(t, []string{"-smtp-host", "mail.example.org", "-smtp-from", "taskto@example.org"}, nil))
	if err := first.Update(ctx, w.op, smtpSettings("smtp_username", "robot", "smtp_password", "the-password")); err != nil {
		t.Fatal(err)
	}
	if value, ok, err := first.Secret(ctx, "smtp_password"); err != nil || !ok || value != "the-password" {
		t.Fatalf("the live secret: %q %v %v", value, ok, err)
	}

	logs := captureLog(t)
	changed := w.production(host(t, []string{"-smtp-host", "mail.example.org", "-smtp-from", "taskto@example.org", "-smtp-security", "none"}, nil))
	if _, err := changed.Overlay(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := changed.Resolve(ctx)
	if err != nil || len(got.Secrets) != 0 || got.Config.SMTPUsername != "" || got.Config.SMTPPasswordSaved {
		t.Fatalf("a saved pair that no longer validates was used: %+v %v", got, err)
	}
	if value, ok, _ := changed.Secret(ctx, "smtp_password"); ok || value != "" {
		t.Fatal("the password of an ignored overlay was handed out")
	}
	if strings.Contains(logs.String(), "the-password") {
		t.Fatal("the log holds the password")
	}
}

type recorder struct {
	mu      sync.Mutex
	events  []string
	prepare func(Resolved) error
	install func(Resolved)
}

func (r *recorder) log(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, fmt.Sprintf(format, args...))
}

func (r *recorder) hook() Prepare {
	return func(res Resolved) (func(), error) {
		r.log("prepare host=%s", res.Config.SMTPHost)
		if r.prepare != nil {
			if err := r.prepare(res); err != nil {
				return nil, err
			}
		}
		return func() {
			if r.install != nil {
				r.install(res)
			}
			r.log("install host=%s", res.Config.SMTPHost)
		}, nil
	}
}

func (r *recorder) got() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.events, ",")
}

func TestAChangeIsPreparedBeforeTheCommitAndInstalledAfterIt(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	rec := &recorder{}
	rec.prepare = func(Resolved) error {
		if w.rows() != 0 {
			t.Error("the rows were visible while the change was still being prepared")
		}
		return nil
	}
	s.OnApply(rec.hook())
	if err := s.Update(ctx, w.op, smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org")); err != nil {
		t.Fatal(err)
	}
	if got := rec.got(); got != "prepare host=mail.example.org,install host=mail.example.org" {
		t.Fatalf("events: %s", got)
	}
	if w.rows() != 2 {
		t.Fatalf("%d rows", w.rows())
	}
}

func TestAPreparationThatFailsRefusesTheWriteAndALaterTryWorks(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	rec := &recorder{}
	failing := true
	rec.prepare = func(Resolved) error {
		if failing {
			return errors.New("the mailer can't be made")
		}
		return nil
	}
	s.OnApply(rec.hook())
	change := smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org")
	if err := s.Update(ctx, w.op, change); err == nil {
		t.Fatal("a change whose mailer can't be prepared was saved")
	}
	if w.rows() != 0 || w.events() != 0 || strings.Contains(rec.got(), "install") {
		t.Fatalf("rows %d, events %d, %s", w.rows(), w.events(), rec.got())
	}
	failing = false
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(rec.got(), "install host=mail.example.org") || w.rows() != 2 {
		t.Fatalf("%s, %d rows", rec.got(), w.rows())
	}
}

func TestNothingIsInstalledWhenTheCommitFails(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	rec := &recorder{}
	ctx, cancel := context.WithCancel(context.Background())
	rec.prepare = func(Resolved) error { cancel(); return nil }
	s.OnApply(rec.hook())
	err := s.Update(ctx, w.op, smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org"))
	if err == nil {
		t.Fatal("a cancelled request committed")
	}
	if strings.Contains(rec.got(), "install") || w.rows() != 0 {
		t.Fatalf("%s, %d rows", rec.got(), w.rows())
	}
}

func TestARequestThatChangesNothingStillRepairsAStaleInstall(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	change := smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org")
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	s.OnApply(rec.hook())
	if err := s.Update(ctx, w.op, change); err != nil {
		t.Fatal(err)
	}
	if got := rec.got(); got != "prepare host=mail.example.org,install host=mail.example.org" {
		t.Fatalf("a resent request: %s", got)
	}
	if w.events() != 2 {
		t.Fatalf("%d audit events: the resent request recorded again", w.events())
	}
}

func TestTwoChangesAreInstalledInTheOrderTheyCommit(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	rec := &recorder{}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	rec.install = func(res Resolved) {
		if res.Config.SMTPHost == "first.example.org" {
			once.Do(func() { close(entered) })
			<-release
		}
	}
	s.OnApply(rec.hook())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = s.Update(ctx, w.op, smtpSettings("smtp_host", "first.example.org", "smtp_from", "taskto@example.org"))
	}()
	<-entered
	second := make(chan error, 1)
	go func() { second <- s.Update(ctx, w.op, smtpSettings("smtp_host", "second.example.org")) }()
	time.Sleep(50 * time.Millisecond)
	if strings.Contains(rec.got(), "second") {
		t.Fatalf("the second change was prepared while the first was still being installed: %s", rec.got())
	}
	close(release)
	wg.Wait()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	want := "prepare host=first.example.org,install host=first.example.org,prepare host=second.example.org,install host=second.example.org"
	if got := rec.got(); got != want {
		t.Fatalf("events: %s", got)
	}
}

func TestTheSnapshotACommitInstallsHoldsTheSecretAndNeverPrintsIt(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	canary := "canary-" + "smtp-pass-1"
	var seen Resolved
	logs := captureLog(t)
	s.OnApply(func(r Resolved) (func(), error) { seen = r; return nil, nil })
	err := s.Update(ctx, w.op, smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org", "smtp_username", "robot", "smtp_password", canary))
	if err != nil {
		t.Fatal(err)
	}
	if seen.Secrets["smtp_password"].Reveal() != canary || !seen.Config.SMTPPasswordSaved {
		t.Fatalf("the consumer didn't get the password: %+v", seen.Config)
	}
	for _, shown := range []string{fmt.Sprint(seen), fmt.Sprintf("%+v", seen.Secrets), fmt.Sprintf("%#v", seen.Secrets), fmt.Sprintf("%q", seen.Secrets)} {
		if strings.Contains(shown, canary) {
			t.Fatalf("the secret printed itself: %s", shown)
		}
	}
	list, _ := s.Settings(ctx)
	var body bytes.Buffer
	fmt.Fprintf(&body, "%+v %s", list, logs.String())
	var stored, plain any
	if err := w.db.QueryRow(`SELECT sealed, value FROM server_settings WHERE name = 'smtp_password'`).Scan(&stored, &plain); err != nil || plain != nil || bytes.Contains(stored.([]byte), []byte(canary)) {
		t.Fatalf("stored %v %v (%v)", stored, plain, err)
	}
	if strings.Contains(body.String(), canary) {
		t.Fatal("the list or the log holds the password")
	}
	audittest.NoSecrets(t, w.db, map[string]string{"smtp password": canary})
}

func TestPublicURLMustBeAnHTTPSOriginWithAHost(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	for _, bad := range []string{"http://taskto.example.com", "https://:443", "https://taskto.example.com/app", "https://user@taskto.example.com", "taskto.example.com", "https://taskto.example.com?x=1", "ftp://taskto.example.com", "https://taskto.example.com:65536", "https://taskto.example.com:0"} {
		refusedAs(t, s.Update(ctx, w.op, []Change{Set("public_url", bad)}), KindInvalid, ReasonRejected)
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("%d rows, %d events", w.rows(), w.events())
	}
	if err := s.Update(ctx, w.op, []Change{Set("public_url", "https://taskto.example.com/")}); err != nil {
		t.Fatal(err)
	}
	got := find(t, s, "public_url")
	if got.Value != "https://taskto.example.com" || !got.PendingRestart || got.Source != SourceScreen {
		t.Fatalf("%+v", got)
	}
	restarted := w.production(host(t, nil, nil))
	cfg, err := restarted.Overlay(ctx)
	if err != nil || cfg.PublicURL != "https://taskto.example.com" {
		t.Fatalf("after a restart: %q %v", cfg.PublicURL, err)
	}
	if find(t, restarted, "public_url").PendingRestart {
		t.Fatal("still waiting for a restart")
	}
}

func TestALocalHTTPAddressIsAcceptedOnlyWithInsecureCookies(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	secure := w.production(host(t, nil, nil))
	refusedAs(t, secure.Update(ctx, w.op, []Change{Set("public_url", "http://localhost:8080")}), KindInvalid, ReasonRejected)
	local := w.production(host(t, []string{"-insecure-cookies"}, nil))
	if err := local.Update(ctx, w.op, []Change{Set("public_url", "http://localhost:8080")}); err != nil {
		t.Fatal(err)
	}
}

func TestSavedEmailSettingsThatBecomeEffectiveAgainAreHandedToTheConsumer(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	local := w.production(host(t, []string{"-insecure-cookies"}, nil))
	if err := local.Update(ctx, w.op, smtpSettings("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org", "public_url", "http://localhost:8080")); err != nil {
		t.Fatal(err)
	}
	secure := w.production(host(t, nil, nil))
	cfg, err := secure.Overlay(ctx)
	if err != nil || cfg.SMTPHost != "" {
		t.Fatalf("an overlay that doesn't validate was used: %q %v", cfg.SMTPHost, err)
	}
	rec := &recorder{}
	secure.OnApply(rec.hook())
	if err := secure.Update(ctx, w.op, []Change{Set("public_url", "https://taskto.example.org")}); err != nil {
		t.Fatal(err)
	}
	if got := rec.got(); got != "prepare host=mail.example.org,install host=mail.example.org" {
		t.Fatalf("the saved email settings weren't picked up again: %s", got)
	}
}
