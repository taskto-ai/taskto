package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/serversettings"
)

func smtpConfig(t *testing.T, password string) config.Config {
	t.Helper()
	file := filepath.Join(t.TempDir(), "smtp-password")
	if err := os.WriteFile(file, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Config{SMTPHost: "smtp.example.com", SMTPFrom: "taskto@example.com", SMTPUsername: "taskto", SMTPPasswordFile: file}
}

func newMailerForTest() *mail.Service { return mail.NewService(nil, mail.Info{}) }

func TestTheSMTPEnvironmentIsRemovedOnceRead(t *testing.T) {
	var unset []string
	scrubSMTPEnv(func(n string) error { unset = append(unset, n); return nil })
	if strings.Join(unset, ",") != "TASKTO_SMTP_USERNAME,TASKTO_SMTP_PASSWORD_FILE" {
		t.Fatalf("unset = %v", unset)
	}
}

func TestThePasswordFileIsReadAndTrimmed(t *testing.T) {
	got, err := readSMTPPasswordFile(smtpConfig(t, "pw-from-file\n"))
	if err != nil || got != "pw-from-file" {
		t.Fatalf("%q, %v", got, err)
	}
	if got, err := readSMTPPasswordFile(config.Config{}); err != nil || got != "" {
		t.Fatalf("no file: %q, %v", got, err)
	}
}

func TestPasswordFileErrorsNameTheFileNeverThePassword(t *testing.T) {
	if _, err := readSMTPPasswordFile(smtpConfig(t, "\n")); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("an empty file: %v", err)
	}
	cfg := smtpConfig(t, "")
	cfg.SMTPPasswordFile = filepath.Join(t.TempDir(), "missing")
	if _, err := readSMTPPasswordFile(cfg); err == nil || !strings.Contains(err.Error(), "smtp password file") {
		t.Fatalf("a missing file: %v", err)
	}
	cfg = smtpConfig(t, "super-secret-value")
	cfg.SMTPSecurity = "none"
	_, err := newSMTP(cfg, "super-secret-value", "")
	if err == nil || strings.Contains(err.Error(), "super-secret-value") {
		t.Fatalf("err = %v", err)
	}
}

func TestThePreparerBuildsFromTheHostFileOrTheSavedPassword(t *testing.T) {
	host := smtpConfig(t, "unused")
	svc := newMailerForTest()
	install, err := mailPreparer(svc, "host-file-password", "")(serversettings.Resolved{Config: host})
	if err != nil {
		t.Fatal(err)
	}
	if svc.Configured() {
		t.Fatal("a prepared mailer is installed only by its install step")
	}
	install()
	if info := svc.Info(); !info.SignsIn || info.Host != "smtp.example.com" {
		t.Fatalf("%+v", info)
	}

	saved := config.Config{SMTPHost: "smtp.other.example", SMTPFrom: "taskto@example.com", SMTPUsername: "u", SMTPPasswordSaved: true}
	install, err = mailPreparer(svc, "", "")(serversettings.Resolved{Config: saved,
		Secrets: map[string]serversettings.Secret{savedSMTPPassword: "saved-password"}})
	if err != nil {
		t.Fatal(err)
	}
	install()
	if info := svc.Info(); !info.SignsIn || info.Host != "smtp.other.example" {
		t.Fatalf("%+v", info)
	}

	install, err = mailPreparer(svc, "", "")(serversettings.Resolved{Config: config.Config{}})
	if err != nil {
		t.Fatal(err)
	}
	install()
	if svc.Configured() {
		t.Fatal("no host means no email")
	}
}

func TestAPasswordNobodyGaveIsNotInventedForASignIn(t *testing.T) {
	saved := config.Config{SMTPHost: "smtp.other.example", SMTPFrom: "taskto@example.com", SMTPUsername: "u", SMTPPasswordSaved: true}
	if _, err := mailPreparer(newMailerForTest(), "", "")(serversettings.Resolved{Config: saved}); err == nil {
		t.Fatal("a username with no password was prepared")
	}
}

func TestHelloName(t *testing.T) {
	for in, want := range map[string]string{"https://tasks.example.com": "tasks.example.com", "": "", "http://127.0.0.1:8080": ""} {
		if got := helloName(in); got != want {
			t.Errorf("helloName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestThePasswordTheMailerSignsInWithIsExactlyTheHostFilesOrTheSavedOne(t *testing.T) {
	saved := map[string]serversettings.Secret{savedSMTPPassword: "saved-password"}
	pinned := serversettings.Resolved{Config: smtpConfig(t, "unused"), Secrets: saved}
	if got := smtpPasswordOf(pinned, "host-file-password"); got != "host-file-password" {
		t.Fatalf("under a pin: %q", got)
	}
	free := serversettings.Resolved{Config: config.Config{SMTPHost: "smtp.example.com", SMTPPasswordSaved: true}, Secrets: saved}
	if got := smtpPasswordOf(free, "host-file-password"); got != "saved-password" {
		t.Fatalf("saved: %q", got)
	}
	if got := smtpPasswordOf(serversettings.Resolved{Config: config.Config{SMTPHost: "smtp.example.com"}}, "host-file-password"); got != "" {
		t.Fatalf("nobody gave one: %q", got)
	}
}

func TestThePreparerHandsTheMailerExactlyTheHostFilesOrTheSavedPassword(t *testing.T) {
	var got []string
	real := buildSMTP
	buildSMTP = func(cfg config.Config, password, hello string) (*mail.SMTP, error) {
		got = append(got, password)
		return real(cfg, password, hello)
	}
	t.Cleanup(func() { buildSMTP = real })
	saved := map[string]serversettings.Secret{savedSMTPPassword: "saved-password"}
	pinned := serversettings.Resolved{Config: smtpConfig(t, "unused"), Secrets: saved}
	free := serversettings.Resolved{Config: config.Config{SMTPHost: "smtp.other.example", SMTPFrom: "taskto@example.com", SMTPUsername: "u", SMTPPasswordSaved: true}, Secrets: saved}
	for _, r := range []serversettings.Resolved{pinned, free} {
		if _, err := mailPreparer(newMailerForTest(), "host-file-password", "")(r); err != nil {
			t.Fatal(err)
		}
	}
	if strings.Join(got, ",") != "host-file-password,saved-password" {
		t.Fatalf("the mailer was built with %q", got)
	}
}
