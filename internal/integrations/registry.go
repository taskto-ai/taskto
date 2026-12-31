package integrations

import (
	"fmt"
	"net"
	"net/http"
	netmail "net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

const (
	KindPayments = "payments"
	KindFiles    = "files"
)

const (
	ModeTest = "test"
	ModeLive = "live"
)

const (
	SecretAPIKey                = "api_key"
	SecretWebhookSecret         = "webhook_secret"
	SecretWebhookSecretPrevious = "webhook_secret_previous"
	SecretClientSecret          = "client_secret"
)

const SettingClientID = "client_id"

type SecretSpec struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
}

type SettingSpec struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Options  []string `json:"options" apitypes:"nonnull"`
	Required bool     `json:"required"`
	pattern  *regexp.Regexp
	validate func(string) bool
}

type Provider interface {
	ID() string
	Kinds() []string
	Secrets() []SecretSpec
	Settings() []SettingSpec
	CheckSecret(name, value string) error
	Mode(settings map[string]string, apiKey string) string
	Hosts(settings map[string]string) []string
	APIVersion() string
}

type OAuthProvider interface {
	Provider
	AuthURL(map[string]string) string
	TokenURL(map[string]string) string
}

const MaxClientIDLen = 128

var (
	settingRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	clientIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
)

func settingPattern(name string) *regexp.Regexp {
	if name == SettingClientID {
		return clientIDRe
	}
	return settingRe
}

var registry = []Provider{stripe{}, square{}, googleDrive{}, microsoftOAuth{}, emailIMAP{}, meta{}, gmail, calendar}

func pays(p Provider) bool { return slices.Contains(p.Kinds(), KindPayments) }

func declaresSecret(p Provider, name string) bool {
	_, ok := secretSpec(p, name)
	return ok
}

func oauthEndpointsOwned(p OAuthProvider, settings map[string]string) bool {
	hosts := p.Hosts(settings)
	for _, raw := range []string{p.AuthURL(settings), p.TokenURL(settings)} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !slices.Contains(hosts, u.Hostname()) {
			return false
		}
	}
	return true
}

func clientChanged(p OAuthProvider, old, now map[string]string, secrets map[string]string) bool {
	if _, set := secrets[SecretClientSecret]; set {
		return true
	}
	return old[SettingClientID] != now[SettingClientID] || old[settingHostedDomain] != now[settingHostedDomain] || p.AuthURL(old) != p.AuthURL(now) || p.TokenURL(old) != p.TokenURL(now) || !slices.Equal(p.Hosts(old), p.Hosts(now))
}

func Providers() []Provider { return slices.Clone(registry) }

func Lookup(id string) Provider {
	for _, p := range registry {
		if p.ID() == id {
			return p
		}
	}
	return nil
}

func secretSpec(p Provider, name string) (SecretSpec, bool) {
	for _, s := range p.Secrets() {
		if s.Name == name {
			return s, true
		}
	}
	return SecretSpec{}, false
}

func invalidSecret(name string) *apierr.Error {
	return apierr.New(http.StatusBadRequest, apierr.CodeIntegrationSecretInvalid,
		fmt.Sprintf("%s isn't a valid credential for this provider", name), apierr.Params{"secret": name})
}

func allOrNone(settings map[string]string, names ...string) bool {
	given := 0
	for _, name := range names {
		if _, ok := settings[name]; ok {
			given++
		}
	}
	return given == 0 || given == len(names)
}

func checkSettings(p Provider, settings map[string]string) *apierr.Error {
	return checkSettingsWith(p, settings, false)
}

func checkSettingsWith(p Provider, settings map[string]string, clientOptional bool) *apierr.Error {
	bad := func(name string) *apierr.Error {
		return apierr.New(http.StatusBadRequest, apierr.CodeIntegrationSettingInvalid,
			fmt.Sprintf("setting %s is missing or not valid", name), apierr.Params{"setting": name})
	}
	known := map[string]SettingSpec{}
	for _, spec := range p.Settings() {
		known[spec.Name] = spec
	}
	for name := range settings {
		if _, ok := known[name]; !ok {
			return bad("unknown")
		}
	}
	for name, spec := range known {
		v, given := settings[name]
		pattern := spec.pattern
		switch spec.Kind {
		case "host":
			pattern = hostRe
		case "login":
			pattern = loginRe
		case "folder":
			pattern = folderRe
		}
		if pattern == nil {
			pattern = settingPattern(name)
		}
		switch {
		case !given && spec.Required && (!clientOptional || name != SettingClientID):
			return bad(name)
		case !given:
		case len(spec.Options) > 0 && !slices.Contains(spec.Options, v):
			return bad(name)
		case spec.Kind == "host" && (len(v) > 253 || net.ParseIP(v) != nil):
			return bad(name)
		case spec.validate != nil && !spec.validate(v):
			return bad(name)
		case len(spec.Options) == 0 && !pattern.MatchString(v):
			return bad(name)
		}
	}
	if _, ok := p.(emailIMAP); ok && !allOrNone(settings, settingSMTPHost, settingSMTPPort, settingFromAddress) {
		return bad(settingSMTPHost)
	}
	if _, ok := p.(meta); ok && settings["whatsapp_phone_number_id"] == "" && settings["instagram_account_id"] == "" {
		return bad("channel")
	}
	return nil
}

type stripe struct{}

var (
	stripeKeyRe     = regexp.MustCompile(`^(sk|rk)_(test|live)_[A-Za-z0-9]{8,250}$`)
	stripeWebhookRe = regexp.MustCompile(`^whsec_[A-Za-z0-9+/=_-]{8,250}$`)
)

func (stripe) ID() string      { return "stripe" }
func (stripe) Kinds() []string { return []string{KindPayments} }
func (stripe) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretAPIKey, Required: true}, {Name: SecretWebhookSecret}}
}
func (stripe) Settings() []SettingSpec { return []SettingSpec{} }

const StripeAPIVersion = "2026-11-18.endive"

func (stripe) Hosts(map[string]string) []string { return []string{"api.stripe.com"} }
func (stripe) APIVersion() string               { return StripeAPIVersion }

func (stripe) CheckSecret(name, value string) error {
	switch {
	case name == SecretAPIKey && stripeKeyRe.MatchString(value):
		return nil
	case name == SecretWebhookSecret && stripeWebhookRe.MatchString(value):
		return nil
	}
	return invalidSecret(name)
}

func (stripe) Mode(_ map[string]string, apiKey string) string {
	switch {
	case strings.Contains(apiKey, "_test_"):
		return ModeTest
	case strings.Contains(apiKey, "_live_"):
		return ModeLive
	}
	return ""
}

type square struct{}

var (
	squareTokenRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{16,255}$`)
	squareWebhookRe = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{8,255}$`)
)

func (square) ID() string      { return "square" }
func (square) Kinds() []string { return []string{KindPayments} }
func (square) Secrets() []SecretSpec {
	return []SecretSpec{{Name: SecretAPIKey, Required: true}, {Name: SecretWebhookSecret}}
}
func (square) Settings() []SettingSpec {
	return []SettingSpec{
		{Name: "environment", Options: []string{"sandbox", "production"}, Required: true},
		{Name: "location_id", Options: []string{}, Required: true},
	}
}

func (square) Hosts(settings map[string]string) []string {
	if settings["environment"] == "production" {
		return []string{"connect.squareup.com"}
	}
	return []string{"connect.squareupsandbox.com"}
}

func (square) CheckSecret(name, value string) error {
	switch {
	case name == SecretAPIKey && squareTokenRe.MatchString(value):
		return nil
	case name == SecretWebhookSecret && squareWebhookRe.MatchString(value):
		return nil
	}
	return invalidSecret(name)
}

func (square) Mode(settings map[string]string, _ string) string {
	if settings["environment"] == "production" {
		return ModeLive
	}
	return ModeTest
}

var (
	hostRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	loginRe  = regexp.MustCompile(`^[!-~]{1,320}$`)
	folderRe = regexp.MustCompile(`^[A-Za-z0-9 ._/\[\]-]{1,100}$`)
)

const (
	settingSMTPHost    = "smtp_host"
	settingSMTPPort    = "smtp_port"
	settingFromAddress = "from_address"
)

func bareAddress(v string) bool {
	a, err := netmail.ParseAddress(v)
	return err == nil && a.Address == v && a.Name == ""
}

type emailIMAP struct{}

func (emailIMAP) ID() string            { return "email_imap" }
func (emailIMAP) Kinds() []string       { return []string{KindMessages} }
func (emailIMAP) Secrets() []SecretSpec { return []SecretSpec{{Name: "password", Required: true}} }
func (emailIMAP) Settings() []SettingSpec {
	return []SettingSpec{
		{Name: "host", Kind: "host", Required: true, Options: []string{}},
		{Name: "port", Required: true, Options: []string{"993"}},
		{Name: "username", Kind: "login", Required: true, Options: []string{}},
		{Name: "folder", Kind: "folder", Required: true, Options: []string{}},
		{Name: settingSMTPHost, Kind: "host", Options: []string{}},
		{Name: settingSMTPPort, Options: []string{"465", "587"}},
		{Name: settingFromAddress, Kind: "login", Options: []string{}, validate: bareAddress},
	}
}
func (emailIMAP) Hosts(settings map[string]string) []string { return []string{settings["host"]} }
func (emailIMAP) APIVersion() string                        { return "" }
func (emailIMAP) Mode(map[string]string, string) string     { return ModeLive }
func (emailIMAP) CheckSecret(name, value string) error {
	if name == "password" && len(value) > 0 && len(value) <= 512 && utf8.ValidString(value) {
		valid := true
		for _, r := range value {
			if !unicode.IsPrint(r) {
				valid = false
				break
			}
		}
		if valid {
			return nil
		}
	}
	return invalidSecret(name)
}
func normalizeSettings(p Provider, settings map[string]string) map[string]string {
	if p.ID() != "email_imap" {
		return settings
	}
	out := make(map[string]string, len(settings)+1)
	for k, v := range settings {
		out[k] = v
	}
	for _, name := range []string{"host", settingSMTPHost} {
		if value, set := out[name]; set {
			if host, ok := asciiLower(value); ok {
				out[name] = host
			}
		}
	}
	if _, ok := out["folder"]; !ok {
		out["folder"] = "INBOX"
	}
	return out
}

const MetaGraphVersion = "v27.0"
const metaVerifyToken = "verify_token"

type meta struct{}

var metaTokenRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)
var metaSecretRe = regexp.MustCompile(`^[a-f0-9]{32}$`)
var metaPhoneRe = regexp.MustCompile(`^[0-9]{5,30}$`)

func (meta) ID() string      { return "meta" }
func (meta) Kinds() []string { return []string{KindMessages} }
func (meta) Secrets() []SecretSpec {
	return []SecretSpec{{Name: "access_token", Required: true}, {Name: SecretWebhookSecret, Required: true}, {Name: secretInstagramAccessToken}}
}
func (meta) Settings() []SettingSpec {
	return []SettingSpec{{Name: "whatsapp_phone_number_id", pattern: metaPhoneRe, Options: []string{}}, {Name: "instagram_account_id", pattern: metaPhoneRe, Options: []string{}}, {Name: "graph_version", Required: true, Options: []string{MetaGraphVersion}}}
}
func (meta) Hosts(settings map[string]string) []string {
	if metaInstagramOnly(settings) {
		return []string{instagramHost}
	}
	if settings["whatsapp_phone_number_id"] != "" && settings["instagram_account_id"] != "" {
		return []string{metaFacebookHost, instagramHost}
	}
	return []string{metaFacebookHost}
}
func (meta) APIVersion() string                    { return MetaGraphVersion }
func (meta) Mode(map[string]string, string) string { return ModeLive }
func (meta) CheckSecret(name, value string) error {
	if (name == "access_token" || name == secretInstagramAccessToken) && len(value) >= 50 && len(value) <= 1024 && metaTokenRe.MatchString(value) || name == SecretWebhookSecret && metaSecretRe.MatchString(value) {
		return nil
	}
	return invalidSecret(name)
}
