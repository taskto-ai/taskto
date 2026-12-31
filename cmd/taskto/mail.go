package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/serversettings"
)

var smtpSecretEnv = []string{"TASKTO_SMTP_USERNAME", "TASKTO_SMTP_PASSWORD_FILE"}

const savedSMTPPassword = "smtp_password"

func scrubSMTPEnv(unsetenv func(string) error) {
	for _, name := range smtpSecretEnv {
		_ = unsetenv(name)
	}
}

func readSMTPPasswordFile(cfg config.Config) (string, error) {
	if cfg.SMTPPasswordFile == "" {
		return "", nil
	}
	raw, err := os.ReadFile(cfg.SMTPPasswordFile)
	if err != nil {
		return "", fmt.Errorf("smtp password file: %w", err)
	}
	password := strings.TrimRight(string(raw), "\r\n")
	if password == "" {
		return "", errors.New("the smtp password file (smtp_password_file) is empty")
	}
	return password, nil
}

func smtpSettingsOf(cfg config.Config, password, hello string) mail.SMTPConfig {
	return mail.SMTPConfig{
		Host: cfg.SMTPHost, Port: cfg.SMTPPortNumber(), Security: mail.Security(cfg.SMTPSecurityMode()),
		From: cfg.SMTPFrom, Username: cfg.SMTPUsername, Password: password,
		Egress: cfg.SMTPEgressPolicy(), Hello: hello,
	}
}

var buildSMTP = newSMTP

func newSMTP(cfg config.Config, password, hello string) (*mail.SMTP, error) {
	sender, err := mail.NewSMTP(smtpSettingsOf(cfg, password, hello))
	if err != nil {
		return nil, fmt.Errorf("smtp: %w", err)
	}
	return sender, nil
}

func smtpPasswordOf(r serversettings.Resolved, hostPassword string) string {
	if r.Config.SMTPPasswordFile != "" {
		return hostPassword
	}
	return r.Secrets[savedSMTPPassword].Reveal()
}

func mailPreparer(svc *mail.Service, hostPassword, hello string) serversettings.Prepare {
	return func(r serversettings.Resolved) (func(), error) {
		if r.Config.SMTPHost == "" {
			return func() { svc.Replace(nil, mail.Info{}) }, nil
		}
		sender, err := buildSMTP(r.Config, smtpPasswordOf(r, hostPassword), hello)
		if err != nil {
			return nil, err
		}
		return func() { svc.Replace(sender, sender.Info()) }, nil
	}
}

func startMail(ctx context.Context, settings *serversettings.Service, hostPassword string, publicURL string) (*mail.Service, error) {
	svc := mail.NewService(nil, mail.Info{}).WithBrand(settings.BrandName)
	prepare := mailPreparer(svc, hostPassword, helloName(publicURL))
	resolved, err := settings.Resolve(ctx)
	if err != nil {
		return nil, err
	}
	install, err := prepare(resolved)
	if err != nil {
		return nil, err
	}
	install()
	settings.OnApply(prepare)
	if svc.Configured() {
		info := svc.Info()
		slog.Info("outgoing email is on", "host", info.Host, "port", info.Port, "security", info.Security,
			"sign_in", info.SignsIn, "egress", resolved.Config.SMTPEgressPolicy().String())
		if resolved.Config.PublicURL == "" {
			slog.Warn("reset and invite links aren't emailed: set public_url, the server's external address, which the links are built on")
		}
	}
	return svc, nil
}

func helloName(publicURL string) string {
	if u, err := url.Parse(publicURL); err == nil && u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil {
		return u.Hostname()
	}
	return ""
}
