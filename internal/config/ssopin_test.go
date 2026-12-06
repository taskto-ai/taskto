package config

import (
	"io"
	"testing"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func TestAnEmptyProvidersVariablePinsTheProvidersAndNoOtherEmptyVariableDoes(t *testing.T) {
	cfg, err := LoadFrom(nil, lookup(map[string]string{"TASKTO_SSO_PROVIDERS": ""}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PinnedBy("sso-providers") != PinnedByEnv || cfg.SSOProviders != "" {
		t.Fatalf("an empty providers variable: pinned by %q, path %q", cfg.PinnedBy("sso-providers"), cfg.SSOProviders)
	}
	cfg, err = LoadFrom(nil, lookup(map[string]string{"TASKTO_PUBLIC_URL": "", "TASKTO_TRUSTED_PROXIES": ""}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"sso-providers", "public-url", "trusted-proxies"} {
		if by := cfg.PinnedBy(flag); by != "" {
			t.Errorf("%s is pinned by %q with no variable or an empty one", flag, by)
		}
	}
	cfg, err = Load(nil, func(string) string { return "" }, io.Discard)
	if err != nil || cfg.PinnedBy("sso-providers") != "" {
		t.Fatalf("Load treats an empty variable as none: %q %v", cfg.PinnedBy("sso-providers"), err)
	}
}
