package config

import (
	"io"
	"strings"
	"testing"
)

func TestManagedSignInIsOffUnlessTheOperatorNamesABroker(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ManagedOAuthURL != "" {
		t.Fatalf("default = %q", cfg.ManagedOAuthURL)
	}
	cfg, err = Load(nil, env(map[string]string{"TASKTO_MANAGED_OAUTH_URL": "  "}), io.Discard)
	if err != nil || cfg.ManagedOAuthURL != "" {
		t.Fatalf("a blank value must mean off: %q, %v", cfg.ManagedOAuthURL, err)
	}
}

func TestTheBrokerAddressIsAnHTTPSOriginAndNothingElse(t *testing.T) {
	userinfo := strings.Join([]string{"someone", "else"}, ":")
	for name, value := range map[string]string{
		"http":        "http://broker.example.org",
		"no scheme":   "broker.example.org",
		"credentials": "https://" + userinfo + "@broker.example.org",
		"a path":      "https://broker.example.org/oauth",
		"a query":     "https://broker.example.org?x=1",
		"empty query": "https://broker.example.org?",
		"a fragment":  "https://broker.example.org#x",
		"empty frag":  "https://broker.example.org/#",
		"no host":     "https:///",
		"opaque":      "https:broker.example.org",
		"port 65536":  "https://broker.example.org:65536",
		"port 0":      "https://broker.example.org:0",
		"empty port":  "https://broker.example.org:",
		"huge port":   "https://broker.example.org:99999999999",
	} {
		if _, err := Load(nil, env(map[string]string{"TASKTO_MANAGED_OAUTH_URL": value}), io.Discard); err == nil {
			t.Errorf("%s: the server would start", name)
		}
	}
}

func TestTheBrokerAddressTakesAnyTCPPort(t *testing.T) {
	for _, port := range []string{"1", "443", "8443", "65535"} {
		cfg, err := Load(nil, env(map[string]string{"TASKTO_MANAGED_OAUTH_URL": "https://broker.example.org:" + port}), io.Discard)
		if err != nil || cfg.ManagedOAuthURL != "https://broker.example.org:"+port {
			t.Errorf("port %s: %q, %v", port, cfg.ManagedOAuthURL, err)
		}
	}
}

func TestTheBrokerAddressComesFromEveryWayOfConfiguringAndTheFlagWins(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{"TASKTO_MANAGED_OAUTH_URL": "https://Broker.Example.org/"}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ManagedOAuthURL != "https://broker.example.org" {
		t.Fatalf("variable = %q", cfg.ManagedOAuthURL)
	}
	file := writeConfig(t, "managed_oauth_url = \"https://file.example.org\"\n")
	cfg, err = Load([]string{"-config", file}, env(nil), io.Discard)
	if err != nil || cfg.ManagedOAuthURL != "https://file.example.org" {
		t.Fatalf("file = %q, %v", cfg.ManagedOAuthURL, err)
	}
	cfg, err = Load([]string{"-config", file, "-managed-oauth-url", "https://flag.example.org:8443"}, env(map[string]string{"TASKTO_MANAGED_OAUTH_URL": "https://variable.example.org"}), io.Discard)
	if err != nil || cfg.ManagedOAuthURL != "https://flag.example.org:8443" {
		t.Fatalf("flag = %q, %v", cfg.ManagedOAuthURL, err)
	}
}
