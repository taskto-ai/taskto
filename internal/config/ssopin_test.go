package config

import (
	"io"
	"testing"
)

func TestOnlyAFlagOrAConfigLinePinsTheProvidersWhenEmptyAndAnEmptyVariableDoesNot(t *testing.T) {
	cfg, err := Load([]string{"-sso-providers="}, func(string) string { return "" }, io.Discard)
	if err != nil || cfg.PinnedBy("sso-providers") != PinnedByFlag {
		t.Fatalf("an empty flag: %q %v", cfg.PinnedBy("sso-providers"), err)
	}
	env := map[string]string{"TASKTO_SSO_PROVIDERS": ""}
	cfg, err = Load(nil, func(k string) string { return env[k] }, io.Discard)
	if err != nil || cfg.PinnedBy("sso-providers") != "" || cfg.SSOProviders != "" {
		t.Fatalf("the empty variable the Compose file passes when the host sets none: pinned by %q, %v", cfg.PinnedBy("sso-providers"), err)
	}
}
