package server

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

type noFiles struct{}

func (noFiles) Usage(access.Space) (int64, int64, error) { return 0, 0, nil }

func settingsStack(t *testing.T, args []string) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackWith(t, args, "test_secret", "push_contact")
}

func settingsStackWith(t *testing.T, args []string, editable ...string) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackBound(t, args, func(descs []serversettings.Descriptor) {
		for i := range descs {
			descs[i].Editable = descs[i].Guarded || slices.Contains(editable, descs[i].Name)
			descs[i].RestartRequired = !strings.HasPrefix(descs[i].Name, "smtp_")
		}
	}, false, serversettings.Descriptor{Name: "test_secret", Group: serversettings.GroupEmail, Secret: true, ScreenOnly: true, Editable: true, RestartRequired: true})
}

func productionSettingsStack(t *testing.T, args []string) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackFrom(t, args, func([]serversettings.Descriptor) {})
}

func settingsStackFrom(t *testing.T, args []string, mutate func([]serversettings.Descriptor)) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackBound(t, args, mutate, false)
}

func settingsStackBound(t *testing.T, args []string, mutate func([]serversettings.Descriptor), bindAccounts bool, extra ...serversettings.Descriptor) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackFull(t, args, mutate, bindAccounts, noFiles{}, nil, extra...)
}

func settingsStackOptions(t *testing.T, args []string, mutate func([]serversettings.Descriptor), bindAccounts bool, probe func(context.Context, gallery.Options) (gallery.Verified, error), extra ...serversettings.Descriptor) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackFull(t, args, mutate, bindAccounts, noFiles{}, probe, extra...)
}

func settingsStackMeasured(t *testing.T, args []string, mutate func([]serversettings.Descriptor), bindAccounts bool, files quota.Files, extra ...serversettings.Descriptor) (*stack, *serversettings.Service) {
	t.Helper()
	return settingsStackFull(t, args, mutate, bindAccounts, files, nil, extra...)
}

func settingsStackFull(t *testing.T, args []string, mutate func([]serversettings.Descriptor), bindAccounts bool, files quota.Files, probe func(context.Context, gallery.Options) (gallery.Verified, error), extra ...serversettings.Descriptor) (*stack, *serversettings.Service) {
	t.Helper()
	var svc *serversettings.Service
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Auth.WorkspaceCreation = "anyone"
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
		host, err := config.Load(args, func(string) string { return "" }, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.PublicURL, o.Auth.SignInHosts = host.PublicURL, host.SignInHostList()
		descs := serversettings.Registry()
		mutate(descs)
		descs = append(descs, extra...)
		svc, err = serversettings.New(sqlDB, key, host, serversettings.Options{Descriptors: descs, Probe: probe})
		if err != nil {
			t.Fatal(err)
		}
		o.ServerSettings = svc
		o.Quota = quota.New(sqlDB, quota.Limits{}, files)
		svc.SetUsage(o.Quota)
		o.AccountsReady = func(accounts *auth.Service) {
			consumers := serversettings.Consumers{Quota: o.Quota}
			if bindAccounts {
				consumers.Accounts = accounts
				consumers.Grace = accounts
				consumers.Tokens = accounts
				consumers.Hosts = accounts
			}
			svc.BindLive(consumers)
		}
	})
	return s, svc
}

func TestServerSettingsAreForTheOperatorAloneAndCarryNoSecret(t *testing.T) {
	s, svc := settingsStack(t, []string{"-kb-max-file-size", "9MiB"})
	canary := "canary-" + "smtp" + "-pw-value"
	if err := svc.Update(context.Background(), s.alice.id, []serversettings.Change{serversettings.Set("test_secret", canary)}); err != nil {
		t.Fatal(err)
	}
	path := func(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/server-settings", ws) }

	rec := s.request(http.MethodGet, path(s.one), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("operator: %d %v", rec.Code, rec.Header())
	}
	if strings.Contains(rec.Body.String(), canary) {
		t.Fatalf("a secret is in the reply: %s", rec.Body)
	}
	_, body := s.browser(s.alice.cookie, http.MethodGet, path(s.one), nil)
	byName := map[string]map[string]any{}
	for _, item := range body["settings"].([]any) {
		m := item.(map[string]any)
		byName[m["name"].(string)] = m
	}
	if len(byName) < 50 {
		t.Fatalf("only %d settings listed", len(byName))
	}
	if pw := byName["test_secret"]; pw["value"] != "set" || pw["source"] != "screen" || pw["secret"] != true || pw["editable"] != true {
		t.Fatalf("the secret: %v", pw)
	}
	if kb := byName["kb_max_file_size"]; kb["value"] != "9MiB" || kb["source"] != "host" || kb["host_source"] != "flag" || kb["editable"] != false {
		t.Fatalf("a pinned setting: %v", kb)
	}
	if addr := byName["addr"]; addr["editable"] != false || addr["group"] != "setup" || addr["source"] != "default" {
		t.Fatalf("a bootstrap setting: %v", addr)
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodGet, path(s.two), nil); code != http.StatusOK {
		t.Fatalf("operator, other workspace: %d", code)
	}
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	if code, body := s.browser(s.bob.cookie, http.MethodGet, path(bobs), nil); code != http.StatusForbidden || body["code"] != "operator_only" || body["settings"] != nil {
		t.Fatalf("an admin of a workspace they made: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, path(s.one), nil); code != http.StatusForbidden || body["code"] != "admin_only" || body["settings"] != nil {
		t.Fatalf("member: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, path(s.two), nil); code != http.StatusNotFound || body["settings"] != nil {
		t.Fatalf("outsider: %d %v", code, body)
	}
	if code, _ := s.browser("", http.MethodGet, path(s.one), nil); code != http.StatusUnauthorized {
		t.Fatalf("no login: %d", code)
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	if code, body := s.api(token, http.MethodGet, path(s.one), nil); code != http.StatusForbidden || body["code"] != "token_refused" || body["settings"] != nil {
		t.Fatalf("access token of the operator: %d %v", code, body)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		if code, _ := s.browser(s.alice.cookie, method, path(s.one), map[string]any{"name": "push_contact", "value": "x"}); code == http.StatusOK || code == http.StatusCreated || code == http.StatusNoContent {
			t.Fatalf("%s changed something: %d", method, code)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM server_settings WHERE name <> 'test_secret'`); n != 0 {
		t.Fatalf("a request wrote %d rows", n)
	}
}

func TestServerSettingsRouteIsAbsentWhenNothingServesThem(t *testing.T) {
	s := newStack(t)
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/server-settings", s.one), nil); code != http.StatusNotFound {
		t.Fatalf("code %d", code)
	}
}
