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

type googleDrive struct{}

func (googleDrive) ID() string                            { return "google_drive" }
func (googleDrive) Kinds() []string                       { return []string{KindFiles} }
func (googleDrive) Mode(map[string]string, string) string { return ModeLive }
func (googleDrive) APIVersion() string                    { return "" }
func (googleDrive) Hosts(map[string]string) []string {
	return []string{"accounts.google.com", "oauth2.googleapis.com", driveHost}
}
func (googleDrive) Settings() []SettingSpec {
	return []SettingSpec{
		{Name: SettingClientID, Options: []string{}, Required: true, pattern: googleClientID},
		{Name: settingHostedDomain, Options: []string{}, pattern: googleDomain},
	}
}
func (googleDrive) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretClientSecret, Required: true}}
}
func (googleDrive) CheckSecret(name, value string) error {
	if name != SecretClientSecret || len(value) < 8 || len(value) > 250 || !printable(value) {
		return invalidSecret(name)
	}
	return nil
}
func (googleDrive) AuthURL() string  { return "https://accounts.google.com/o/oauth2/v2/auth" }
func (googleDrive) TokenURL() string { return "https://oauth2.googleapis.com/token" }
func (googleDrive) scopes() []string { return []string{driveScope, "openid", "email"} }
func (googleDrive) authOptions(settings map[string]string) []oauth2.AuthCodeOption {
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"), oauth2.SetAuthURLParam("include_granted_scopes", "true")}
	if domain := settings[settingHostedDomain]; domain != "" {
		opts = append(opts, oauth2.SetAuthURLParam("hd", domain))
	}
	return opts
}

func (googleDrive) account(ctx context.Context, client *Client, settings map[string]string, token *oauth2.Token) (string, string, error) {
	if raw := token.Extra("scope"); raw != nil {
		granted, ok := raw.(string)
		if !ok || !slices.Contains(strings.Fields(granted), driveScope) {
			return "", "", errOAuthRefused
		}
	}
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
