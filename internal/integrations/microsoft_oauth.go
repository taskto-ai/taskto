package integrations

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/oauth2"
)

const microsoftTenant = "tenant"
const microsoftDownloadHostsSetting = "download_hosts"
const microsoftLibrariesSetting = "sharepoint_libraries"

var microsoftGUID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
var microsoftTenantPattern = regexp.MustCompile(`(?i)^(?:organizations|common|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)

type microsoftOAuth struct{}

func (microsoftOAuth) ID() string                            { return "microsoft_files" }
func (microsoftOAuth) Kinds() []string                       { return []string{KindFiles} }
func (microsoftOAuth) Mode(map[string]string, string) string { return ModeLive }
func (microsoftOAuth) APIVersion() string                    { return "" }
func (microsoftOAuth) Hosts(map[string]string) []string {
	return []string{"login.microsoftonline.com", graphHost}
}
func (microsoftOAuth) Settings() []SettingSpec {
	return []SettingSpec{{Name: SettingClientID, Required: true, Options: []string{}, pattern: microsoftGUID}, {Name: microsoftTenant, Options: []string{}, pattern: microsoftTenantPattern}, {Name: microsoftDownloadHostsSetting, Required: true, Options: []string{}, pattern: regexp.MustCompile(`^.+$`), validate: validMicrosoftDownloadHosts}, {Name: microsoftLibrariesSetting, Options: []string{}, pattern: regexp.MustCompile(`^.+$`), validate: validMicrosoftLibraries}}
}
func (microsoftOAuth) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretClientSecret, Required: true}}
}
func (microsoftOAuth) CheckSecret(name, value string) error {
	if name != SecretClientSecret || len(value) < 8 || len(value) > 250 || !printable(value) {
		return invalidSecret(name)
	}
	return nil
}
func microsoftEndpoint(settings map[string]string, action string) string {
	tenant := settings[microsoftTenant]
	if tenant == "" {
		tenant = "organizations"
	}
	if !microsoftTenantPattern.MatchString(tenant) {
		return ""
	}
	return "https://login.microsoftonline.com/" + tenant + "/oauth2/v2.0/" + action
}
func (microsoftOAuth) AuthURL(s map[string]string) string  { return microsoftEndpoint(s, "authorize") }
func (microsoftOAuth) TokenURL(s map[string]string) string { return microsoftEndpoint(s, "token") }
func (microsoftOAuth) scopes() []string {
	return []string{"openid", "email", "offline_access", "User.Read", "Files.Read.All", "Sites.Read.All"}
}
func (microsoftOAuth) authOptions(map[string]string) []oauth2.AuthCodeOption { return nil }
func (microsoftOAuth) grantedScopes(token *oauth2.Token) ([]string, error) {
	raw, ok := token.Extra("scope").(string)
	if !ok {
		return nil, errOAuthRefused
	}
	var result []string
	for _, scope := range strings.Fields(raw) {
		scope = strings.TrimPrefix(scope, "https://graph.microsoft.com/")
		switch scope {
		case "openid", "email", "offline_access", "User.Read", "Files.Read.All", "Sites.Read.All":
		default:
			return nil, errOAuthRefused
		}
		if !slices.Contains(result, scope) {
			result = append(result, scope)
		}
	}
	for _, required := range []string{"User.Read", "Files.Read.All", "Sites.Read.All"} {
		if !slices.Contains(result, required) {
			return nil, errOAuthRefused
		}
	}
	return result, nil
}
func (microsoftOAuth) account(ctx context.Context, client *Client, _ map[string]string, token *oauth2.Token) (string, string, error) {
	data, err := (graphReader{client: client, token: token.AccessToken}).get(ctx, "/v1.0/me", url.Values{"$select": {"id,mail,userPrincipalName"}}, 16<<10)
	if err != nil {
		return "", "", errOAuthRefused
	}
	var profile struct {
		ID        string `json:"id"`
		Mail      string `json:"mail"`
		Principal string `json:"userPrincipalName"`
	}
	if json.Unmarshal(data, &profile) != nil {
		return "", "", errOAuthRefused
	}
	label := profile.Mail
	if label == "" {
		label = profile.Principal
	}
	valid := func(s string, max int) bool {
		return s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !strings.ContainsFunc(s, unicode.IsControl)
	}
	if !valid(profile.ID, 255) || !valid(label, 320) {
		return "", "", errOAuthRefused
	}
	return profile.ID, label, nil
}
