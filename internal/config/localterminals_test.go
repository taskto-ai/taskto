package config

import (
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestLocalTerminalsAreRefusedUnlessOnlyThisMachineReachesTheServer(t *testing.T) {
	good := []string{"-local-terminals", "-cli-workers", "local", "-addr", "127.0.0.1:8080"}
	for _, addr := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "127.0.0.9:1"} {
		cfg, err := Load(append(slices.Clone(good), "-addr", addr), env(nil), io.Discard)
		if err != nil || !cfg.LocalTerminals {
			t.Errorf("-addr %s: on=%v err=%v", addr, cfg.LocalTerminals, err)
		}
	}
	for name, c := range map[string]struct {
		extra []string
		says  string
	}{
		"workers off":          {[]string{"-cli-workers", "off"}, "-cli-workers local"},
		"container workers":    {[]string{"-cli-workers", "container", "-cli-worker-socket", "/run/worker.sock"}, "-cli-workers local"},
		"unsafe local workers": {[]string{"-cli-workers", "local-unsafe"}, "-cli-workers local"},
		"the unsafe override":  {[]string{"-unsafe-privileged-agents"}, "-unsafe-privileged-agents"},
		"every address":        {[]string{"-addr", ":8080"}, "loopback"},
		"every IPv4 address":   {[]string{"-addr", "0.0.0.0:8080"}, "loopback"},
		"a network address":    {[]string{"-addr", "192.0.2.7:8080"}, "loopback"},
		"a host name":          {[]string{"-addr", "server.example:8080"}, "loopback"},
		"a public URL":         {[]string{"-public-url", "https://tasks.example"}, "-public-url"},
	} {
		_, err := Load(append(slices.Clone(good), c.extra...), env(nil), io.Discard)
		if err == nil || !strings.Contains(err.Error(), "-local-terminals") || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want a refusal that names %s", name, err, c.says)
		}
	}
	if _, err := Load([]string{"-local-terminals", "-addr", "127.0.0.1:8080"}, env(nil), io.Discard); err == nil || !strings.Contains(err.Error(), "-cli-workers local") {
		t.Errorf("no workers named: %v", err)
	}
	if cfg, err := Load([]string{"-cli-workers", "local"}, env(nil), io.Discard); err != nil || cfg.LocalTerminals {
		t.Errorf("without the switch: on=%v err=%v", cfg.LocalTerminals, err)
	}
}

func TestLocalTerminalFolders(t *testing.T) {
	got, err := ParseLocalTerminalFolders(" /srv/code , /home/ana/my projects")
	if err != nil || !slices.Equal(got, []string{"/srv/code", "/home/ana/my projects"}) {
		t.Fatalf("%q, %v", got, err)
	}
	if got, err := ParseLocalTerminalFolders(" "); err != nil || got != nil {
		t.Fatalf("empty: %q, %v", got, err)
	}
	if got, err := ParseLocalTerminalFolders(folders(32)); err != nil || len(got) != 32 {
		t.Fatalf("32 folders: %d, %v", len(got), err)
	}
	for _, v := range []string{"code", "/srv/../etc", "/srv/", "/srv,", "/srv,/srv", "/a\nb", folders(33)} {
		if _, err := Load([]string{"-local-terminal-folders", v}, env(nil), io.Discard); err == nil {
			t.Errorf("%q was taken", v)
		}
	}
}

func folders(n int) string {
	all := make([]string, n)
	for i := range all {
		all[i] = "/f" + strconv.Itoa(i)
	}
	return strings.Join(all, ",")
}
