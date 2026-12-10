package integrations

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	netmail "net/mail"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/mail"
	"taskto.ai/taskto/internal/msgsend"
)

const (
	emailProvider    = "email_imap"
	maxEmailReplyLen = 4096
	maxReplySubject  = 200
)

type emailReceipt struct {
	providerID string
	replyTo    string
	channel    string
	subject    string
}

func readEmailReceipt(ctx context.Context, tx *sql.Tx, req msgsend.Request) (emailReceipt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT provider_message_id, reply_to, channel, COALESCE(subject, '') FROM app_message_receipts
		WHERE app_id = ? AND integration_id = ? AND row_id = ? LIMIT 2`, req.AppID, req.IntegrationID, req.RecordID)
	if err != nil {
		return emailReceipt{}, err
	}
	defer rows.Close()
	var r emailReceipt
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return emailReceipt{}, err
		}
		return emailReceipt{}, sql.ErrNoRows
	}
	if err := rows.Scan(&r.providerID, &r.replyTo, &r.channel, &r.subject); err != nil {
		return emailReceipt{}, err
	}
	if rows.Next() {
		return emailReceipt{}, errors.New("more than one receipt")
	}
	return r, rows.Err()
}

func (s *Service) sendEmail(ctx context.Context, creds Credentials, receipt emailReceipt, req msgsend.Request) (msgsend.Sent, error) {
	to, ok := emailRecipient(receipt, req)
	if !ok || !validReplyText(req.Text) {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	cfg, ok := s.smtpConfig(creds)
	if !ok {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageSendUnavailable)
	}
	unavailable := false
	cfg.BeforeData = func(ctx context.Context) error {
		err := s.store.read(ctx, func(tx *sql.Tx) error {
			usable, err := s.store.usableIn(ctx, tx, req.WorkspaceID, req.IntegrationID, req.SpaceID)
			if err == nil && !usable {
				err = errNotFound
			}
			if err != nil {
				return err
			}
			now, err := s.store.openCredentials(ctx, tx, req.WorkspaceID, req.IntegrationID)
			if err == nil && !sameSending(creds, now) {
				err = errNotFound
			}
			return err
		})
		unavailable = err != nil
		return err
	}
	sender, err := mail.NewSMTP(cfg)
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageSendUnavailable)
	}
	id, err := mail.NewMessageID(cfg.From)
	if err != nil {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	message := mail.Message{To: []string{to}, Subject: replySubject(receipt.subject), Text: req.Text, MessageID: id}
	if mail.ValidMessageID(receipt.providerID) {
		message.InReplyTo, message.References = receipt.providerID, []string{receipt.providerID}
	}
	data, err := sender.Deliver(ctx, message)
	if unavailable {
		return msgsend.Sent{}, metaRefusal(apierr.CodeIntegrationUnavailable)
	}
	if err != nil {
		return msgsend.Sent{}, emailFailure(err)
	}
	s.copyToSent(ctx, creds, data)
	return msgsend.Sent{ProviderID: id}, nil
}

func emailRecipient(receipt emailReceipt, req msgsend.Request) (string, bool) {
	if req.Channel != inbound.ChannelEmail || receipt.channel != inbound.ChannelEmail || receipt.replyTo != req.To || len(req.To) > inbound.MaxFromAddress {
		return "", false
	}
	a, err := netmail.ParseAddress(req.To)
	if err != nil || a.Address != req.To || a.Name != "" || !mail.PlainAddress(req.To) {
		return "", false
	}
	return req.To, true
}

func validReplyText(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= maxEmailReplyLen
}

func outgoingComplete(settings map[string]string, passwordSet bool) bool {
	if settings[settingSMTPHost] == "" || settings[settingFromAddress] == "" || settings["username"] == "" || !passwordSet {
		return false
	}
	_, ok := smtpSecurity[settings[settingSMTPPort]]
	return ok
}

var smtpSecurity = map[string]mail.Security{"465": mail.TLS, "587": mail.STARTTLS}

func (s *Service) smtpConfig(creds Credentials) (mail.SMTPConfig, bool) {
	password := creds.Extra["password"]
	if !outgoingComplete(creds.Settings, password != "") {
		return mail.SMTPConfig{}, false
	}
	port := creds.Settings[settingSMTPPort]
	number, err := strconv.Atoi(port)
	if err != nil {
		return mail.SMTPConfig{}, false
	}
	cfg := mail.SMTPConfig{Host: creds.Settings[settingSMTPHost], Port: number, Security: smtpSecurity[port], From: creds.Settings[settingFromAddress],
		Username: creds.Settings["username"], Password: password.Reveal(), Egress: s.egress, Hello: s.helloName()}
	if s.adjustSMTP != nil {
		s.adjustSMTP(&cfg)
	}
	return cfg, true
}

func sameSending(a, b Credentials) bool {
	return a.Provider == b.Provider && maps.Equal(a.Settings, b.Settings) && maps.Equal(a.Extra, b.Extra)
}

func (s *Service) helloName() string {
	if u, err := url.Parse(s.publicURL); err == nil && u.Hostname() != "" {
		if name, err := mail.NormalizeHost(u.Hostname()); err == nil && name != "" {
			return name
		}
	}
	return "localhost"
}

func replySubject(original string) string {
	original = strings.Join(strings.Fields(original), " ")
	subject := original
	if len(original) < 3 || !strings.EqualFold(original[:3], "re:") {
		subject = strings.TrimSpace("Re: " + original)
	}
	if len(subject) > maxReplySubject {
		subject = subject[:maxReplySubject]
		for !utf8.ValidString(subject) {
			subject = subject[:len(subject)-1]
		}
	}
	return subject
}

func emailFailure(err error) error {
	var se *mail.SendError
	if !errors.As(err, &se) {
		return metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	if se.AfterData {
		return &msgsend.Error{Code: apierr.CodeIntegrationOutcomeUnknown}
	}
	switch se.Stage {
	case mail.StageAuth:
		return metaRefusal(apierr.CodeIntegrationCredentialsRefused)
	case mail.StageRejected:
		return metaRefusal(apierr.CodeIntegrationMessageRefused)
	}
	return metaRefusal(apierr.CodeIntegrationUnreachable)
}

func (s *Service) smtpCheck(ctx context.Context, creds Credentials) imapCheckResult {
	cfg, ok := s.smtpConfig(creds)
	if !ok {
		return imapCheckUnreachable
	}
	sender, err := mail.NewSMTP(cfg)
	if err != nil {
		return imapCheckUnreachable
	}
	err = sender.Check(ctx)
	var se *mail.SendError
	switch {
	case err == nil:
		return imapCheckOK
	case errors.Is(err, egress.ErrRefused):
		return imapCheckEgressRefused
	case errors.As(err, &se) && se.Stage == mail.StageAuth:
		return imapCheckCredentialsRefused
	}
	return imapCheckUnreachable
}
