package integrations

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/oauth2"
)

const (
	driveScope          = "https://www.googleapis.com/auth/drive.readonly"
	settingHostedDomain = "hosted_domain"
)

var (
	googleClientID = regexp.MustCompile(`^[0-9]{1,32}-[a-z0-9]{1,64}\.apps\.googleusercontent\.com$`)
	googleDomain   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

type googleDrive struct{ googleConsent }
type googleConsent string

const (
	gmail    googleConsent = "gmail"
	calendar googleConsent = "calendar"
)

func (p googleConsent) readScope() string {
	switch p {
	case gmail:
		return "https://www.googleapis.com/auth/gmail.readonly"
	case calendar:
		return "https://www.googleapis.com/auth/calendar.readonly"
	default:
		return driveScope
	}
}

func (p googleConsent) ID() string {
	if p == "" {
		return "google_drive"
	}
	return "google_" + string(p)
}
func (p googleConsent) Kinds() []string {
	if p == "" {
		return []string{KindFiles}
	}
	return []string{string(p)}
}
func (googleConsent) Mode(map[string]string, string) string { return ModeLive }
func (googleConsent) APIVersion() string                    { return "" }
func (p googleConsent) Hosts(map[string]string) []string {
	hosts := []string{"accounts.google.com", "oauth2.googleapis.com", driveHost}
	if p == gmail {
		hosts = append(hosts, gmailHost)
	}
	return hosts
}
func (googleConsent) Settings() []SettingSpec {
	return []SettingSpec{
		{Name: SettingClientID, Options: []string{}, Required: true, pattern: googleClientID},
		{Name: settingHostedDomain, Options: []string{}, pattern: googleDomain},
	}
}
func (googleConsent) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretClientSecret, Required: true}}
}
func (googleConsent) CheckSecret(name, value string) error {
	if name != SecretClientSecret || len(value) < 8 || len(value) > 250 || !printable(value) {
		return invalidSecret(name)
	}
	return nil
}
func (googleConsent) AuthURL(map[string]string) string {
	return "https://accounts.google.com/o/oauth2/v2/auth"
}
func (googleConsent) TokenURL(map[string]string) string { return "https://oauth2.googleapis.com/token" }
func (p googleConsent) scopes() []string                { return []string{p.readScope(), "openid", "email"} }
func (googleConsent) authOptions(settings map[string]string) []oauth2.AuthCodeOption {
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent")}
	if domain := settings[settingHostedDomain]; domain != "" {
		opts = append(opts, oauth2.SetAuthURLParam("hd", domain))
	}
	return opts
}

func (p googleConsent) grantedScopes(token *oauth2.Token) ([]string, error) {
	raw := token.Extra("scope")
	if raw == nil {
		// OAuth omits scope when the granted set equals the requested set.
		return p.scopes(), nil
	}
	value, ok := raw.(string)
	if !ok {
		return nil, errOAuthRefused
	}
	var verified []string
	for _, scope := range strings.Fields(value) {
		switch scope {
		case "https://www.googleapis.com/auth/userinfo.email":
			scope = "email"
		case p.readScope(), "openid", "email":
		default:
			return nil, errOAuthRefused
		}
		if !slices.Contains(verified, scope) {
			verified = append(verified, scope)
		}
	}
	if len(verified) != len(p.scopes()) {
		return nil, errOAuthRefused
	}
	return verified, nil
}

func (googleConsent) account(ctx context.Context, client *Client, settings map[string]string, token *oauth2.Token) (string, string, error) {
	data, err := (driveReader{client: client, token: token.AccessToken}).get(ctx, "/oauth2/v3/userinfo", nil, 16<<10)
	if err != nil {
		return "", "", errOAuthRefused
	}
	var profile struct {
		Subject  string `json:"sub"`
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
		Domain   string `json:"hd"`
	}
	if err := json.Unmarshal(data, &profile); err != nil ||
		profile.Subject == "" || utf8.RuneCountInString(profile.Subject) > 255 || strings.ContainsFunc(profile.Subject, unicode.IsControl) ||
		profile.Email == "" || utf8.RuneCountInString(profile.Email) > 320 || strings.ContainsFunc(profile.Email, unicode.IsControl) || !profile.Verified {
		return "", "", errOAuthRefused
	}
	if domain := settings[settingHostedDomain]; domain != "" && !strings.EqualFold(domain, profile.Domain) {
		return "", "", errOAuthRefused
	}
	return profile.Subject, profile.Email, nil
}
