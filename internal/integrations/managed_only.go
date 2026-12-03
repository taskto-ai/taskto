package integrations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

func managedOnlySettings(p Provider, brokerOn bool, settings map[string]string, clientSecretGiven bool) bool {
	if !brokerOn || p.ID() != "google_drive" || clientSecretGiven {
		return false
	}
	_, id := settings[SettingClientID]
	_, domain := settings[settingHostedDomain]
	return !id && !domain
}

func (s *Service) managedOnly(rec record) bool {
	return s.managedBroker != nil && rec.Provider == "google_drive" && rec.Settings[SettingClientID] == "" &&
		rec.Settings[settingHostedDomain] == "" && rec.Secrets[SecretClientSecret] != secretSet
}

func checkClientPair(p Provider, secretHeld bool, settings map[string]string) *apierr.Error {
	if !declaresSecret(p, SecretClientSecret) {
		return nil
	}
	hasID := settings[SettingClientID] != ""
	switch {
	case hasID && !secretHeld:
		return apierr.New(http.StatusBadRequest, apierr.CodeIntegrationSecretRequired,
			SecretClientSecret+" is required", apierr.Params{"secret": SecretClientSecret})
	case !hasID && secretHeld:
		return apierr.New(http.StatusBadRequest, apierr.CodeIntegrationSettingInvalid,
			"setting client_id is missing or not valid", apierr.Params{"setting": SettingClientID})
	}
	return nil
}

const (
	accountLabelMax  = 320
	accountLookupMax = 4 << 10
	accountTimeout   = 10 * time.Second
)

func (s *Service) driveAccountLabel(ctx context.Context, accessToken string) string {
	ctx, cancel := context.WithTimeout(ctx, accountTimeout)
	defer cancel()
	reader := driveReader{client: s.Client(googleDrive{}, nil, s.clientOpts...), token: accessToken}
	data, err := reader.get(ctx, "/drive/v3/about", url.Values{"fields": {"user(emailAddress)"}}, accountLookupMax)
	if err != nil {
		return ""
	}
	var about struct {
		User struct {
			Email string `json:"emailAddress"`
		} `json:"user"`
	}
	if json.Unmarshal(data, &about) != nil {
		return ""
	}
	return accountLabel(about.User.Email)
}

func accountLabel(email string) string {
	if email == "" || utf8.RuneCountInString(email) > accountLabelMax || !utf8.ValidString(email) ||
		strings.ContainsFunc(email, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return ""
	}
	if parsed, err := mail.ParseAddress(email); err != nil || parsed.Address != email {
		return ""
	}
	return email
}
