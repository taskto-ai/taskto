package config

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "taskto.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func load(t *testing.T, args []string, vars map[string]string) Config {
	t.Helper()
	cfg, err := Load(args, env(vars), io.Discard)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

func unpinned(c Config) Config {
	c.Pinned = nil
	return c
}

func TestDefaults(t *testing.T) {
	cfg := load(t, nil, nil)
	if !reflect.DeepEqual(unpinned(cfg), Default()) {
		t.Fatalf("cfg = %+v, want the defaults %+v", cfg, Default())
	}
	if cfg.InsecureCookies {
		t.Fatal("insecure cookies are on by default")
	}
	if cfg.Agent || cfg.AgentNode != "node" || cfg.AgentEntry != "" || cfg.AgentProviders != "" {
		t.Fatalf("agent runtime defaults = %+v, want off, node from PATH, no entry or providers", cfg)
	}
}

func TestPrecedence(t *testing.T) {
	file := writeConfig(t, `
# every setting, from the file
addr = "file:1"
data_dir = "/file" # trailing comment
insecure_cookies = true
agent = true
agent_node = "/file/node"
agent_entry = "/file/index.js"
agent_providers = "/file/providers.json"
`)
	allEnv := map[string]string{
		"TASKTO_CONFIG":           file,
		"TASKTO_ADDR":             "env:2",
		"TASKTO_DATA_DIR":         "/env",
		"TASKTO_INSECURE_COOKIES": "false",
		"TASKTO_AGENT":            "false",
		"TASKTO_AGENT_NODE":       "/env/node",
		"TASKTO_AGENT_ENTRY":      "/env/index.js",
		"TASKTO_AGENT_PROVIDERS":  "/env/providers.json",
	}
	allFlags := []string{"-addr", "flag:3", "-data-dir", "/flag", "-insecure-cookies",
		"-agent", "-agent-node", "/flag/node", "-agent-entry", "/flag/index.js", "-agent-providers", "/flag/providers.json"}
	fromFile := Config{Agent: true, AgentNode: "/file/node", AgentEntry: "/file/index.js", AgentProviders: "/file/providers.json"}
	fromEnv := Config{Agent: false, AgentNode: "/env/node", AgentEntry: "/env/index.js", AgentProviders: "/env/providers.json"}
	fromFlags := Config{Agent: true, AgentNode: "/flag/node", AgentEntry: "/flag/index.js", AgentProviders: "/flag/providers.json"}
	with := func(agent Config, c Config) Config {
		c.Agent, c.AgentNode, c.AgentEntry, c.AgentProviders = agent.Agent, agent.AgentNode, agent.AgentEntry, agent.AgentProviders
		return c
	}

	tests := []struct {
		name string
		args []string
		env  map[string]string
		want Config
	}{
		{"file over default", nil, map[string]string{"TASKTO_CONFIG": file},
			with(fromFile, Config{Addr: "file:1", DataDir: "/file", InsecureCookies: true, ConfigFile: file})},
		{"env over file", nil, allEnv,
			with(fromEnv, Config{Addr: "env:2", DataDir: "/env", ConfigFile: file})},
		{"flag over env", allFlags, allEnv,
			with(fromFlags, Config{Addr: "flag:3", DataDir: "/flag", InsecureCookies: true, ConfigFile: file})},
		{"flag set back to the default still wins", []string{"-addr", "127.0.0.1:8080", "-insecure-cookies=false", "-agent-node", "node"}, allEnv,
			with(Config{AgentNode: "node", AgentEntry: "/env/index.js", AgentProviders: "/env/providers.json"},
				Config{Addr: "127.0.0.1:8080", DataDir: "/env", ConfigFile: file})},
		{"env over default", nil, map[string]string{"TASKTO_ADDR": ":9000", "TASKTO_AGENT": "true"},
			Config{Addr: ":9000", DataDir: "data", Agent: true, AgentNode: "node"}},
		{"empty env is unset", nil, map[string]string{"TASKTO_CONFIG": file, "TASKTO_ADDR": "", "TASKTO_AGENT_NODE": ""},
			with(fromFile, Config{Addr: "file:1", DataDir: "/file", InsecureCookies: true, ConfigFile: file})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := load(t, tt.args, tt.env); !reflect.DeepEqual(unpinned(got), tt.want) {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestConfigFlagWinsOverConfigEnv(t *testing.T) {
	fromEnv := writeConfig(t, `addr = "env-file:1"`)
	fromFlag := writeConfig(t, `addr = "flag-file:2"`)
	cfg := load(t, []string{"-config", fromFlag}, map[string]string{"TASKTO_CONFIG": fromEnv})
	if cfg.Addr != "flag-file:2" || cfg.ConfigFile != fromFlag {
		t.Fatalf("cfg = %+v, want the file named by -config", cfg)
	}
}

func TestVersionFlag(t *testing.T) {
	if !load(t, []string{"-version"}, nil).ShowVersion {
		t.Fatal("-version did not set ShowVersion")
	}
}

func TestFileStrings(t *testing.T) {
	file := writeConfig(t, `data_dir = "/srv/task#to \"data\""`)
	if got := load(t, []string{"-config", file}, nil).DataDir; got != `/srv/task#to "data"` {
		t.Fatalf("DataDir = %q", got)
	}
}

func TestStorageQuotasAreUnlimitedUntilSet(t *testing.T) {
	if cfg := load(t, nil, nil); cfg.StorageQuotaWorkspace != 0 || cfg.StorageQuotaUser != 0 {
		t.Fatalf("quotas by default = %d, %d; want none", cfg.StorageQuotaWorkspace, cfg.StorageQuotaUser)
	}
	file := writeConfig(t, "storage_quota_user = \"2 GiB\"")
	cfg := load(t, []string{"-config", file, "-storage-quota-workspace", "100GiB"}, nil)
	if cfg.StorageQuotaWorkspace != 100<<30 || cfg.StorageQuotaUser != 2<<30 {
		t.Fatalf("quotas = %d, %d; want 100 GiB and 2 GiB", cfg.StorageQuotaWorkspace, cfg.StorageQuotaUser)
	}
	if cfg := load(t, nil, map[string]string{"TASKTO_STORAGE_QUOTA_USER": "512MiB"}); cfg.StorageQuotaUser != 512<<20 {
		t.Fatalf("user quota from the environment = %d", cfg.StorageQuotaUser)
	}
	if _, err := Load([]string{"-storage-quota-user", "0"}, env(nil), io.Discard); err == nil {
		t.Error("a quota of 0 is written by leaving it out: want an error")
	}
}

func TestSizes(t *testing.T) {
	file := writeConfig(t, "kb_max_file_size = \"2 MiB\"\nkb_large_file_size = \"1 MiB\"")
	cfg := load(t, []string{"-config", file, "-kb-max-repo-size", "3GiB"}, map[string]string{"TASKTO_KB_MAX_UNVERSIONED_SIZE": "5GiB"})
	if cfg.KBMaxFileSize != 2<<20 || cfg.KBMaxRepoSize != 3<<30 || cfg.KBLargeFileSize != 1<<20 || cfg.KBMaxUnversionedSize != 5<<30 {
		t.Fatalf("sizes = %d, %d, %d, %d; want 2 MiB, 3 GiB, 1 MiB and 5 GiB",
			cfg.KBMaxFileSize, cfg.KBMaxRepoSize, cfg.KBLargeFileSize, cfg.KBMaxUnversionedSize)
	}
	cfg = load(t, nil, map[string]string{"TASKTO_KB_MAX_FILE_SIZE": "1048577", "TASKTO_KB_MAX_REPO_SIZE": "64KiB"})
	if cfg.KBMaxFileSize != 1<<20+1 || cfg.KBMaxRepoSize != 64<<10 {
		t.Fatalf("sizes = %d, %d; want 1048577 and 64 KiB", cfg.KBMaxFileSize, cfg.KBMaxRepoSize)
	}
	for _, bad := range []string{"0", "-1", "10MB", "MiB", "1.5GiB", "9999999999999GiB"} {
		if _, err := Load([]string{"-kb-max-file-size", bad}, env(nil), io.Discard); err == nil {
			t.Errorf("-kb-max-file-size %q: no error", bad)
		}
	}
}

func TestSearchVectorCache(t *testing.T) {
	if got := load(t, nil, nil).SearchVectorCache; got != 0 {
		t.Fatalf("default = %d, want 0 (the search index's)", got)
	}
	if got := load(t, nil, map[string]string{"TASKTO_SEARCH_VECTOR_CACHE": "512MiB"}).SearchVectorCache; got != 512<<20 {
		t.Fatalf("from the environment = %d, want 512 MiB", got)
	}
	file := writeConfig(t, `search_vector_cache = "off"`)
	if got := load(t, []string{"-config", file}, nil).SearchVectorCache; got != -1 {
		t.Fatalf("off = %d, want -1", got)
	}
	if got := load(t, []string{"-config", file, "-search-vector-cache", "2GiB"}, nil).SearchVectorCache; got != 2<<30 {
		t.Fatalf("flag over file = %d, want 2 GiB", got)
	}
	for _, bad := range []string{"0", "-1", "none", "1.5GiB"} {
		if _, err := Load([]string{"-search-vector-cache", bad}, env(nil), io.Discard); err == nil {
			t.Errorf("-search-vector-cache %q: no error", bad)
		}
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		file    string
		wantErr string
	}{
		{name: "unknown flag", args: []string{"-nope"}, wantErr: "not defined"},
		{name: "positional argument", args: []string{"serve"}, wantErr: `unexpected argument "serve"`},
		{name: "bad bool flag", args: []string{"-insecure-cookies=maybe"}, wantErr: "-insecure-cookies: want true or false"},
		{name: "bad bool env", env: map[string]string{"TASKTO_INSECURE_COOKIES": "maybe"}, wantErr: "TASKTO_INSECURE_COOKIES"},
		{name: "empty address", args: []string{"-addr", ""}, wantErr: "listen address is empty"},
		{name: "agent without node", args: []string{"-agent", "-agent-node", ""}, wantErr: "Node.js executable is empty"},
		{name: "bad agent env", env: map[string]string{"TASKTO_AGENT": "yes"}, wantErr: "TASKTO_AGENT:"},
		{name: "missing file", args: []string{"-config", "/does/not/exist.toml"}, wantErr: "no such file"},
		{name: "unknown key", file: "port = \"80\"", wantErr: `line 1: unknown key "port"`},
		{name: "repeated key", file: "addr = \"a:1\"\naddr = \"b:2\"", wantErr: "line 2: addr is set twice"},
		{name: "no equals sign", file: "addr", wantErr: "line 1: want key = value"},
		{name: "unquoted string", file: "addr = :80", wantErr: "want a double-quoted string"},
		{name: "unterminated string", file: `addr = "a:1`, wantErr: "bad string"},
		{name: "quoted bool", file: `insecure_cookies = "true"`, wantErr: "want true or false"},
		{name: "table", file: "[server]\naddr = \"a:1\"", wantErr: "line 1: want key = value"},
		{name: "bad trusted proxy", env: map[string]string{"TASKTO_TRUSTED_PROXIES": "10.0.0.0/8, proxy.example.com"}, wantErr: `TASKTO_TRUSTED_PROXIES: trusted proxies: "proxy.example.com" isn't an IP address`},
		{name: "bad trusted prefix", args: []string{"-trusted-proxies", "10.0.0.0/33"}, wantErr: "isn't a CIDR prefix"},
		{name: "bad egress policy", env: map[string]string{"TASKTO_PROVIDER_EGRESS_PERSONAL": "public, any"}, wantErr: `TASKTO_PROVIDER_EGRESS_PERSONAL: egress policy: "any" can't be combined`},
		{name: "bad egress entry", args: []string{"-provider-egress-workspace", "public, ollama:11434"}, wantErr: "isn't a host name, IP address or CIDR prefix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := tt.args
			if tt.file != "" {
				args = append(args, "-config", writeConfig(t, tt.file))
			}
			_, err := Load(args, env(tt.env), io.Discard)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	file := writeConfig(t, `trusted_proxies = "10.1.2.3/8, 192.0.2.7 ,2001:db8::/32,::ffff:198.51.100.1"`)
	cfg := load(t, []string{"-config", file}, nil)
	var got []string
	for _, p := range cfg.TrustedProxyPrefixes() {
		got = append(got, p.String())
	}
	if want := "10.0.0.0/8 192.0.2.7/32 2001:db8::/32 198.51.100.1/32"; strings.Join(got, " ") != want {
		t.Fatalf("trusted proxies = %v, want %s", got, want)
	}
	if p := load(t, nil, nil).TrustedProxyPrefixes(); len(p) != 0 {
		t.Fatalf("trusted proxies by default = %v, want none", p)
	}
}

func TestProviderEgress(t *testing.T) {
	ws, personal := load(t, nil, nil).Egress()
	if !ws.IsAny() || !personal.IsAny() {
		t.Fatalf("egress by default = %s, %s; want any for both", ws, personal)
	}
	file := writeConfig(t, `provider_egress_workspace = "public, 10.1.2.3/24"`)
	ws, personal = load(t, []string{"-config", file}, map[string]string{"TASKTO_PROVIDER_EGRESS_PERSONAL": "public"}).Egress()
	if ws.String() != "public,10.1.2.0/24" || personal.String() != "public" {
		t.Fatalf("egress = %s, %s", ws, personal)
	}
}

func TestHelp(t *testing.T) {
	var out strings.Builder
	_, err := Load([]string{"-h"}, env(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"-addr", "TASKTO_ADDR", "-data-dir", "TASKTO_DATA_DIR", "-insecure-cookies", "TASKTO_INSECURE_COOKIES", "-config",
		"-agent", "TASKTO_AGENT", "-agent-node", "TASKTO_AGENT_NODE", "-agent-entry", "TASKTO_AGENT_ENTRY", "-agent-providers", "TASKTO_AGENT_PROVIDERS", "-trusted-proxies", "TASKTO_TRUSTED_PROXIES",
		"-provider-egress-workspace", "TASKTO_PROVIDER_EGRESS_WORKSPACE", "-provider-egress-personal", "TASKTO_PROVIDER_EGRESS_PERSONAL",
		"-cli-workers", "TASKTO_CLI_WORKERS", "-cli-worker-socket", "TASKTO_CLI_WORKER_SOCKET",
		"-cli-proxy-listen", "TASKTO_CLI_PROXY_LISTEN", "-cli-proxy-url", "TASKTO_CLI_PROXY_URL",
		"-browser", "TASKTO_BROWSER", "-browser-chromium", "TASKTO_BROWSER_CHROMIUM"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("usage doesn't mention %s:\n%s", want, out.String())
		}
	}
}

func TestCLIProxy(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{"TASKTO_CLI_PROXY_LISTEN": "0.0.0.0:8081", "TASKTO_CLI_PROXY_URL": "http://taskto:8081"}), io.Discard)
	if err != nil || cfg.CLIProxyListen != "0.0.0.0:8081" || cfg.CLIProxyURL != "http://taskto:8081" {
		t.Fatalf("proxy: %+v %v", cfg, err)
	}
	for _, bad := range []string{"taskto:8081", "ftp://taskto", "http://u:p@taskto:8081", "http://taskto:8081/v1", "http://taskto:8081?x=1", "http://taskto:8081?", "http://taskto:8081#x"} {
		if _, err := Load([]string{"-cli-proxy-listen", ":8081", "-cli-proxy-url", bad}, env(nil), io.Discard); err == nil {
			t.Errorf("proxy URL %q accepted", bad)
		}
	}
	if _, err := Load([]string{"-cli-proxy-url", "http://taskto:8081"}, env(nil), io.Discard); err == nil {
		t.Error("a proxy URL without a listener accepted")
	}

	container := []string{"-cli-workers", "container", "-cli-worker-socket", "/run/taskto-cli/worker.sock"}
	cfg, err = Load(append(container, "-cli-proxy-listen", "unix:/run/taskto-cli/proxy/proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"), env(nil), io.Discard)
	if err != nil || cfg.CLIProxyListen != "unix:/run/taskto-cli/proxy/proxy.sock" {
		t.Fatalf("proxy on a socket: %+v %v", cfg, err)
	}
	for name, args := range map[string][]string{
		"relative path": append(container, "-cli-proxy-listen", "unix:proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"),
		"unclean path":  append(container, "-cli-proxy-listen", "unix:/run/../proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"),
		"no URL":        append(container, "-cli-proxy-listen", "unix:/run/taskto-cli/proxy/proxy.sock"),
		"not container": {"-cli-workers", "local", "-cli-proxy-listen", "unix:/tmp/proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"},
	} {
		if _, err := Load(args, env(nil), io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheCLIProxyCannotListenWhereTheServerDoes(t *testing.T) {
	for _, tc := range []struct {
		addr, proxy, mode string
		ok                bool
	}{
		{"127.0.0.1:8080", "127.0.0.1:8080", "container", false},
		{"0.0.0.0:8080", "127.0.0.1:8080", "local", false},
		{"127.0.0.1:8080", ":8080", "container", false},
		{"127.0.0.1:8080", "[::]:8080", "container", false},
		{"127.0.0.1:8080", "127.0.0.1:08080", "container", false},
		{"127.0.0.1:80", "127.0.0.1:http", "container", false},
		{"127.0.0.1:8080", "localhost:8080", "container", false},
		{"127.0.0.1:8080", "[::ffff:127.0.0.1]:8080", "container", false},
		{"127.0.0.1:8080", "127.0.0.1:8080", "off", true},
		{"127.0.0.1:8080", "127.0.0.1:8081", "container", true},
		{"127.0.0.1:0", "127.0.0.1:0", "local", true},
		{"127.0.0.1:8080", "127.0.0.2:8080", "container", true},
	} {
		_, err := Load([]string{"-addr", tc.addr, "-cli-proxy-listen", tc.proxy, "-cli-proxy-url", "http://taskto:8081",
			"-cli-workers", tc.mode, "-cli-worker-socket", "/run/taskto-cli/worker.sock"}, env(nil), io.Discard)
		if (err == nil) != tc.ok {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestTheTerminalsOverrideStartsOnItsOwn(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "deploy", "terminal.compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"TASKTO_CLI_WORKER_SOCKET": "/run/taskto-cli/worker.sock"}
	for line := range strings.Lines(string(text)) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), ": "); ok && strings.HasPrefix(name, "TASKTO_") {
			vars[name] = strings.Trim(value, `"`)
		}
	}
	cfg, err := Load(nil, env(vars), io.Discard)
	if err != nil || !cfg.Terminals {
		t.Fatalf("a host whose CLI workers were chosen in Server admin: %v, %v", cfg.Terminals, err)
	}
}

func TestTheHomeConnectionsSocketNameIsOnlyTakenFromTheProxyWhenPairedComputersAndTheBrowserAreOn(t *testing.T) {
	proxy := []string{"-cli-proxy-listen", "unix:/run/taskto-cli/proxy/proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"}
	named := []string{"-cli-proxy-listen", "unix:/run/taskto-cli/proxy/home.sock", "-cli-proxy-url", "http://127.0.0.1:8081"}
	container := func(socket string) []string {
		return []string{"-cli-workers", "container", "-cli-worker-socket", socket}
	}
	on := []string{"-paired-computers", "-browser"}
	for name, args := range map[string][]string{
		"the name of the home connection's socket, both switches on": append(append(container("/run/taskto-cli/worker.sock"), named...), on...),
	} {
		if _, err := Load(args, env(nil), io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, off := range map[string][]string{
		"neither switch":        nil,
		"paired computers only": {"-paired-computers"},
		"the browser only":      {"-browser"},
	} {
		if _, err := Load(append(append(container("/run/taskto-cli/worker.sock"), named...), off...), env(nil), io.Discard); err != nil {
			t.Errorf("%s, the proxy's socket named home.sock: %v", name, err)
		}
	}
	for name, socket := range map[string]string{
		"the worker's control socket in the home connection's place":                      "/run/taskto-cli/proxy/home.sock",
		"the worker's control socket in the home connection's place, spelled another way": "/run/taskto-cli/proxy/./home.sock",
	} {
		for switches, extra := range map[string][]string{"neither switch": nil, "both switches": on} {
			if _, err := Load(append(append(container(socket), proxy...), extra...), env(nil), io.Discard); err == nil {
				t.Errorf("%s, %s: accepted, and the worker refuses it", name, switches)
			}
		}
	}
}

func TestTheConfigurationReadsTheControlSocketsPathAsTheWorkerDoes(t *testing.T) {
	base := t.TempDir()
	proxyDir := filepath.Join(base, "proxy")
	controlDir := filepath.Join(base, "control")
	for _, dir := range []string{filepath.Join(proxyDir, "child"), filepath.Join(controlDir, "child")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	intoProxy := filepath.Join(base, "into-proxy")
	if err := os.Symlink(filepath.Join(proxyDir, "child"), intoProxy); err != nil {
		t.Fatal(err)
	}
	intoControl := filepath.Join(proxyDir, "alias")
	if err := os.Symlink(filepath.Join(controlDir, "child"), intoControl); err != nil {
		t.Fatal(err)
	}
	t.Chdir(base)
	proxy := []string{"-cli-proxy-listen", "unix:" + filepath.Join(proxyDir, "proxy.sock"), "-cli-proxy-url", "http://127.0.0.1:8081"}
	load := func(control string) error {
		_, err := Load(append([]string{"-cli-workers", "container", "-cli-worker-socket", control}, proxy...), env(nil), io.Discard)
		return err
	}
	for name, control := range map[string]string{
		"a relative path to the proxy's directory":    "proxy/home.sock",
		"a link to the proxy's directory then dotdot": intoProxy + "/../home.sock",
	} {
		if err := load(control); err == nil {
			t.Errorf("%s: accepted, and the worker refuses it", name)
		}
	}
	for name, control := range map[string]string{
		"a link out of the proxy's directory then dotdot": intoControl + "/../home.sock",
		"another name in the proxy's directory":           "proxy/worker.sock",
	} {
		if err := load(control); err != nil {
			t.Errorf("%s: refused, and the worker accepts it: %v", name, err)
		}
	}
}

func TestBrowser(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil || cfg.Browser {
		t.Fatalf("default: %v %v", cfg.Browser, err)
	}
	if _, err := Load([]string{"-browser"}, env(nil), io.Discard); err != nil {
		t.Fatalf("-browser leaves the mode to the default: %v", err)
	}
	cfg, err = Load([]string{"-browser", "-cli-workers", "local", "-browser-chromium", "/opt/chromium"}, env(nil), io.Discard)
	if err != nil || !cfg.Browser || cfg.BrowserChromium != "/opt/chromium" {
		t.Fatalf("on: %+v %v", cfg, err)
	}
	cfg, err = Load(nil, env(map[string]string{"TASKTO_BROWSER": "true", "TASKTO_CLI_WORKERS": "container", "TASKTO_CLI_WORKER_SOCKET": "/run/w.sock"}), io.Discard)
	if err != nil || !cfg.Browser {
		t.Fatalf("env: %v %v", cfg.Browser, err)
	}
}

func TestCLIWorkers(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil || cfg.CLIWorkers != "" {
		t.Fatalf("default: %q %v", cfg.CLIWorkers, err)
	}
	cfg, err = Load([]string{"-cli-workers", "container", "-cli-worker-socket", "/run/w.sock"}, env(nil), io.Discard)
	if err != nil || cfg.CLIWorkers != "container" || cfg.CLIWorkerSocket != "/run/w.sock" {
		t.Errorf("container: %+v %v", cfg, err)
	}
	if _, err := Load([]string{"-cli-workers", "container"}, env(nil), io.Discard); err == nil {
		t.Error("container without a socket accepted")
	}
	for _, v := range []string{"off", "local", "local-unsafe"} {
		cfg, err := Load([]string{"-cli-workers", v}, env(nil), io.Discard)
		if err != nil || cfg.CLIWorkers != v {
			t.Errorf("%s: %q %v", v, cfg.CLIWorkers, err)
		}
		cfg, err = Load(nil, env(map[string]string{"TASKTO_CLI_WORKERS": v}), io.Discard)
		if err != nil || cfg.CLIWorkers != v {
			t.Errorf("env %s: %q %v", v, cfg.CLIWorkers, err)
		}
	}
	for _, v := range []string{"on", "docker", "LOCAL"} {
		if _, err := Load([]string{"-cli-workers", v}, env(nil), io.Discard); err == nil {
			t.Errorf("%s accepted", v)
		}
	}
}

func TestPushContact(t *testing.T) {
	if got := load(t, nil, nil).PushContact; got != "" {
		t.Fatalf("push contact by default = %q, want none (the server's default applies)", got)
	}
	file := writeConfig(t, `push_contact = "mailto:file@example.org"`)
	if got := load(t, []string{"-config", file}, nil).PushContact; got != "mailto:file@example.org" {
		t.Fatalf("from the file: %q", got)
	}
	env := map[string]string{"TASKTO_PUSH_CONTACT": "https://ops.example.org/contact"}
	if got := load(t, []string{"-config", file}, env).PushContact; got != "https://ops.example.org/contact" {
		t.Fatalf("env over file: %q", got)
	}
	if got := load(t, []string{"-config", file, "-push-contact", "mailto:flag@example.org"}, env).PushContact; got != "mailto:flag@example.org" {
		t.Fatalf("flag over env: %q", got)
	}
}

func TestPushContactMustBeMailtoOrHTTPS(t *testing.T) {
	for _, bad := range []string{
		"http://example.org", "ftp://example.org", "example.org", "mailto:", "mailto:nobody", "mailto:@example.org",
		"mailto:a@", "https://", "https://user:pw@example.org", "https://exa mple.org", "javascript:alert(1)",
	} {
		if err := ValidatePushContact(bad); err == nil {
			t.Errorf("%q accepted as a push contact", bad)
		}
		if _, err := Load([]string{"-push-contact", bad}, func(string) string { return "" }, io.Discard); err == nil {
			t.Errorf("-push-contact %q accepted", bad)
		}
	}
	for _, good := range []string{"", "mailto:ops@example.org", "https://example.org", "https://example.org/contact?x=1"} {
		if err := ValidatePushContact(good); err != nil {
			t.Errorf("%q refused: %v", good, err)
		}
	}
}

func TestSSOSettings(t *testing.T) {
	file := writeConfig(t, `
sso_providers = "/file/sso.json"
public_url = "https://file.example.com"
disable_password_login = true
`)
	got := load(t, nil, map[string]string{"TASKTO_CONFIG": file})
	if got.SSOProviders != "/file/sso.json" || got.PublicURL != "https://file.example.com" || !got.DisablePasswordLogin {
		t.Fatalf("from the file: %+v", got)
	}
	got = load(t, nil, map[string]string{"TASKTO_CONFIG": file, "TASKTO_SSO_PROVIDERS": "/env/sso.json",
		"TASKTO_PUBLIC_URL": "https://env.example.com/", "TASKTO_DISABLE_PASSWORD_LOGIN": "false"})
	if got.SSOProviders != "/env/sso.json" || got.PublicURL != "https://env.example.com" || got.DisablePasswordLogin {
		t.Fatalf("from the environment: %+v", got)
	}
	got = load(t, []string{"-sso-providers", "/flag/sso.json", "-public-url", "https://flag.example.com", "-disable-password-login"},
		map[string]string{"TASKTO_CONFIG": file, "TASKTO_PUBLIC_URL": "https://env.example.com"})
	if got.SSOProviders != "/flag/sso.json" || got.PublicURL != "https://flag.example.com" || !got.DisablePasswordLogin {
		t.Fatalf("from flags: %+v", got)
	}
}

func TestSSOValidation(t *testing.T) {
	sso := map[string]string{"TASKTO_SSO_PROVIDERS": "/etc/taskto/sso.json"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range sso {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, tt := range map[string]struct {
		env  map[string]string
		fail string
	}{
		"providers need a public url":           {sso, "-public-url"},
		"https":                                 {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com"}), ""},
		"a port":                                {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com:8443"}), ""},
		"http":                                  {with(map[string]string{"TASKTO_PUBLIC_URL": "http://taskto.example.com"}), "must be https"},
		"http localhost without insecure":       {with(map[string]string{"TASKTO_PUBLIC_URL": "http://localhost:8080"}), "must be https"},
		"http localhost":                        {with(map[string]string{"TASKTO_PUBLIC_URL": "http://localhost:8080", "TASKTO_INSECURE_COOKIES": "true"}), ""},
		"http 127.0.0.1":                        {with(map[string]string{"TASKTO_PUBLIC_URL": "http://127.0.0.1:8080", "TASKTO_INSECURE_COOKIES": "true"}), ""},
		"http [::1]":                            {with(map[string]string{"TASKTO_PUBLIC_URL": "http://[::1]:8080", "TASKTO_INSECURE_COOKIES": "true"}), ""},
		"http elsewhere with insecure cookies":  {with(map[string]string{"TASKTO_PUBLIC_URL": "http://taskto.example.com", "TASKTO_INSECURE_COOKIES": "true"}), "must be https"},
		"a path":                                {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com/app"}), "without a path"},
		"a query":                               {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com?a=b"}), "without a path"},
		"a fragment":                            {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com#a"}), "without a path"},
		"credentials":                           {with(map[string]string{"TASKTO_PUBLIC_URL": "https://user:fake@taskto.example.com"}), "without a path"},
		"no host":                               {with(map[string]string{"TASKTO_PUBLIC_URL": "https://"}), "without a path"},
		"another scheme":                        {with(map[string]string{"TASKTO_PUBLIC_URL": "ftp://taskto.example.com"}), "must be https"},
		"passwords off without providers":       {map[string]string{"TASKTO_DISABLE_PASSWORD_LOGIN": "true"}, "-disable-password-login needs -sso-providers"},
		"passwords off with providers":          {with(map[string]string{"TASKTO_PUBLIC_URL": "https://taskto.example.com", "TASKTO_DISABLE_PASSWORD_LOGIN": "true"}), ""},
		"a public url alone is checked as well": {map[string]string{"TASKTO_PUBLIC_URL": "http://taskto.example.com"}, "must be https"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(nil, env(tt.env), io.Discard)
			switch {
			case tt.fail == "" && err != nil:
				t.Fatalf("Load: %v", err)
			case tt.fail != "" && (err == nil || !strings.Contains(err.Error(), tt.fail)):
				t.Fatalf("Load error = %v, want one with %q", err, tt.fail)
			}
		})
	}
}

func TestUpdateStatusDir(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{"TASKTO_UPDATE_STATUS_DIR": "/update-status"}), io.Discard)
	if err != nil || cfg.UpdateStatusDir != "/update-status" {
		t.Fatalf("%q, %v", cfg.UpdateStatusDir, err)
	}
	if cfg, err := Load(nil, env(nil), io.Discard); err != nil || cfg.UpdateStatusDir != "" {
		t.Fatalf("default: %q, %v", cfg.UpdateStatusDir, err)
	}
	if _, err := Load([]string{"-update-status-dir", "relative/dir"}, env(nil), io.Discard); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("a relative path: %v", err)
	}
}

func TestIntegrationEgress(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.IntegrationEgressPolicy(); p.IsAny() || p.String() != "public" {
		t.Fatalf("default policy = %q", p.String())
	}
	cfg, err = Load(nil, env(map[string]string{"TASKTO_INTEGRATION_EGRESS": "any"}), io.Discard)
	if err != nil || !cfg.IntegrationEgressPolicy().IsAny() {
		t.Fatalf("any: %v, %+v", err, cfg.IntegrationEgress)
	}
	cfg, err = Load([]string{"-integration-egress", "public"}, env(map[string]string{"TASKTO_INTEGRATION_EGRESS": "any"}), io.Discard)
	if err != nil || cfg.IntegrationEgressPolicy().IsAny() {
		t.Fatalf("the flag takes precedence: %v, %+v", err, cfg.IntegrationEgress)
	}
	if _, err := Load(nil, env(map[string]string{"TASKTO_INTEGRATION_EGRESS": "nonsense!"}), io.Discard); err == nil || !strings.Contains(err.Error(), "egress") {
		t.Fatalf("a bad policy: %v", err)
	}
}

func TestIntegrationEgressEmptyIsPublic(t *testing.T) {
	file := writeConfig(t, `integration_egress = ""`)
	for name, tt := range map[string]struct {
		args []string
		env  map[string]string
	}{
		"an empty flag":     {args: []string{"-integration-egress", ""}},
		"a blank flag":      {args: []string{"-integration-egress", "  "}},
		"an empty variable": {env: map[string]string{"TASKTO_INTEGRATION_EGRESS": ""}},
		"an empty file key": {args: []string{"-config", file}},
	} {
		cfg, err := Load(tt.args, env(tt.env), io.Discard)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p := cfg.IntegrationEgressPolicy(); p.IsAny() || p.String() != "public" {
			t.Errorf("%s: policy = %q, want public", name, p.String())
		}
	}
	for _, v := range []string{"", "  ", "nonsense!", "any, public", ",,"} {
		if p := (Config{IntegrationEgress: v}).IntegrationEgressPolicy(); p.IsAny() || p.String() != "public" {
			t.Errorf("IntegrationEgress = %q: policy = %q, want public", v, p.String())
		}
	}
	if p := (Config{IntegrationEgress: "any"}).IntegrationEgressPolicy(); !p.IsAny() {
		t.Error("an explicit any was refused")
	}
}

func TestIntegrationEgressKeepsWhatWasWritten(t *testing.T) {
	for _, v := range []string{"any.", "ANY.", "public, any."} {
		cfg, err := Load([]string{"-integration-egress", v}, env(nil), io.Discard)
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if cfg.IntegrationEgressPolicy().IsAny() {
			t.Errorf("%q was read as any", v)
		}
	}
	cfg, err := Load([]string{"-integration-egress", "ANY"}, env(nil), io.Discard)
	if err != nil || !cfg.IntegrationEgressPolicy().IsAny() {
		t.Errorf("a literal any is the opt-out: %v", err)
	}
}

func TestSMTPSettings(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{
		"TASKTO_SMTP_HOST": "smtp.example.com", "TASKTO_SMTP_FROM": "taskto <taskto@example.com>",
		"TASKTO_SMTP_USERNAME": "taskto", "TASKTO_SMTP_PASSWORD_FILE": "/run/secrets/smtp",
		"TASKTO_SMTP_EGRESS": "public",
	}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTPHost != "smtp.example.com" || cfg.SMTPSecurityMode() != "starttls" || cfg.SMTPPortNumber() != 587 ||
		cfg.SMTPUsername != "taskto" || cfg.SMTPPasswordFile != "/run/secrets/smtp" || cfg.SMTPEgressPolicy().IsAny() {
		t.Fatalf("config = %+v", cfg)
	}
	if !strings.Contains(cfg.SMTPFrom, "taskto@example.com") {
		t.Fatalf("from = %q", cfg.SMTPFrom)
	}

	for security, port := range map[string]int{"starttls": 587, "tls": 465, "none": 25} {
		c, err := Load([]string{"-smtp-host", "relay.example.com", "-smtp-from", "a@example.com", "-smtp-security", security}, env(nil), io.Discard)
		if err != nil || c.SMTPPortNumber() != port {
			t.Fatalf("%s: port %d, %v", security, c.SMTPPortNumber(), err)
		}
	}
	c, err := Load([]string{"-smtp-host", "relay.example.com", "-smtp-from", "a@example.com", "-smtp-port", "2525"}, env(nil), io.Discard)
	if err != nil || c.SMTPPortNumber() != 2525 {
		t.Fatalf("port %d, %v", c.SMTPPortNumber(), err)
	}
}

func TestSMTPValidation(t *testing.T) {
	base := map[string]string{"TASKTO_SMTP_HOST": "smtp.example.com", "TASKTO_SMTP_FROM": "taskto@example.com"}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	for name, tt := range map[string]struct {
		env  map[string]string
		fail string
	}{
		"none":                     {nil, ""},
		"a host and a sender":      {base, ""},
		"a host without sender":    {map[string]string{"TASKTO_SMTP_HOST": "smtp.example.com"}, "needs -smtp-from"},
		"a sender without host":    {map[string]string{"TASKTO_SMTP_FROM": "taskto@example.com"}, "need -smtp-host"},
		"a bad sender":             {with(map[string]string{"TASKTO_SMTP_FROM": "not an address"}), "TASKTO_SMTP_FROM"},
		"a host with a port":       {map[string]string{"TASKTO_SMTP_HOST": "smtp.example.com:587", "TASKTO_SMTP_FROM": "a@example.com"}, "-smtp-port"},
		"a bad port":               {with(map[string]string{"TASKTO_SMTP_PORT": "70000"}), "port"},
		"a bad security":           {with(map[string]string{"TASKTO_SMTP_SECURITY": "ssl"}), "starttls, tls or none"},
		"a username alone":         {with(map[string]string{"TASKTO_SMTP_USERNAME": "u"}), "go together"},
		"a relative password":      {with(map[string]string{"TASKTO_SMTP_USERNAME": "u", "TASKTO_SMTP_PASSWORD_FILE": "smtp"}), "absolute"},
		"credentials in clear":     {with(map[string]string{"TASKTO_SMTP_USERNAME": "u", "TASKTO_SMTP_PASSWORD_FILE": "/p", "TASKTO_SMTP_SECURITY": "none"}), "clear text"},
		"clear to a loopback":      {map[string]string{"TASKTO_SMTP_HOST": "127.0.0.1", "TASKTO_SMTP_FROM": "a@example.com", "TASKTO_SMTP_USERNAME": "u", "TASKTO_SMTP_PASSWORD_FILE": "/p", "TASKTO_SMTP_SECURITY": "none"}, "clear text"},
		"clear to localhost":       {map[string]string{"TASKTO_SMTP_HOST": "localhost", "TASKTO_SMTP_FROM": "a@example.com", "TASKTO_SMTP_USERNAME": "u", "TASKTO_SMTP_PASSWORD_FILE": "/p", "TASKTO_SMTP_SECURITY": "none"}, "clear text"},
		"a relay without sign-in":  {map[string]string{"TASKTO_SMTP_HOST": "127.0.0.1", "TASKTO_SMTP_FROM": "a@example.com", "TASKTO_SMTP_SECURITY": "none"}, ""},
		"an IPv6 host with a port": {map[string]string{"TASKTO_SMTP_HOST": "[::1]:587", "TASKTO_SMTP_FROM": "a@example.com"}, "-smtp-port"},
		"an IPv6 zone":             {map[string]string{"TASKTO_SMTP_HOST": "fe80::1%eth0", "TASKTO_SMTP_FROM": "a@example.com"}, "-smtp-port"},
		"a bad egress":             {with(map[string]string{"TASKTO_SMTP_EGRESS": "nonsense!"}), "egress"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(nil, env(tt.env), io.Discard)
			switch {
			case tt.fail == "" && err != nil:
				t.Fatalf("Load: %v", err)
			case tt.fail != "" && (err == nil || !strings.Contains(err.Error(), tt.fail)):
				t.Fatalf("Load error = %v, want one with %q", err, tt.fail)
			}
		})
	}
}

func TestSMTPHostTakesIPv6Literals(t *testing.T) {
	for in, want := range map[string]string{
		"smtp.example.com": "smtp.example.com", "::1": "::1", "[::1]": "::1", "[2001:DB8::25]": "2001:db8::25", "2001:db8::25": "2001:db8::25",
	} {
		for how, args := range map[string][]string{
			"flag": {"-smtp-host", in, "-smtp-from", "a@example.com"},
			"env":  nil,
		} {
			e := env(map[string]string{})
			if how == "env" {
				e = env(map[string]string{"TASKTO_SMTP_HOST": in, "TASKTO_SMTP_FROM": "a@example.com"})
			}
			c, err := Load(args, e, io.Discard)
			if err != nil || c.SMTPHost != want {
				t.Errorf("%s %q: host %q, %v; want %q", how, in, c.SMTPHost, err, want)
			}
		}
	}
	for _, in := range []string{"[::1]:25", "::1]", "[::1", "1.2.3.4:25", "smtp.example.com:587"} {
		if _, err := Load([]string{"-smtp-host", in, "-smtp-from", "a@example.com"}, env(nil), io.Discard); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestAuditRetention(t *testing.T) {
	if got := load(t, nil, nil).AuditRetention(); got != 365*24*time.Hour {
		t.Fatalf("by default %v, want a year", got)
	}
	file := writeConfig(t, `audit_retention = "90"`)
	if got := load(t, []string{"-config", file}, nil).AuditRetention(); got != 90*24*time.Hour {
		t.Fatalf("from the file: %v", got)
	}
	env := map[string]string{"TASKTO_AUDIT_RETENTION": "30"}
	if got := load(t, []string{"-config", file}, env).AuditRetention(); got != 30*24*time.Hour {
		t.Fatalf("env over file: %v", got)
	}
	if got := load(t, []string{"-config", file, "-audit-retention", "7"}, env).AuditRetention(); got != 7*24*time.Hour {
		t.Fatalf("flag over env: %v", got)
	}
	if got := load(t, []string{"-audit-retention", "off"}, nil).AuditRetention(); got != 0 {
		t.Fatalf("off: %v, want 0", got)
	}
}

func TestAuditRetentionMustBeDaysOrOff(t *testing.T) {
	for _, bad := range []string{"0", "-5", "abc", "1.5", "40000", "1y", ""} {
		if _, err := Load([]string{"-audit-retention", bad}, env(nil), io.Discard); err == nil {
			t.Errorf("-audit-retention %q accepted", bad)
		}
	}
}

func TestWorkspaceCreationSetting(t *testing.T) {
	if got := load(t, nil, nil).WorkspaceCreationMode(); got != "admins" {
		t.Fatalf("default = %q, want admins", got)
	}
	file := writeConfig(t, `workspace_creation = "off"`)
	if got := load(t, nil, map[string]string{"TASKTO_CONFIG": file}).WorkspaceCreationMode(); got != "off" {
		t.Fatalf("from the file: %q", got)
	}
	if got := load(t, nil, map[string]string{"TASKTO_CONFIG": file, "TASKTO_WORKSPACE_CREATION": "anyone"}).WorkspaceCreationMode(); got != "anyone" {
		t.Fatalf("from the environment: %q", got)
	}
	got := load(t, []string{"-workspace-creation", "admins"}, map[string]string{"TASKTO_CONFIG": file, "TASKTO_WORKSPACE_CREATION": "anyone"})
	if got.WorkspaceCreationMode() != "admins" {
		t.Fatalf("from a flag: %q", got.WorkspaceCreationMode())
	}
	for _, bad := range []string{"everyone", "Admins", "true"} {
		if _, err := Load(nil, env(map[string]string{"TASKTO_WORKSPACE_CREATION": bad}), io.Discard); err == nil ||
			!strings.Contains(err.Error(), "must be admins, anyone or off") {
			t.Errorf("%q: err = %v", bad, err)
		}
	}
}

func TestAppDeletedRetention(t *testing.T) {
	if got := load(t, nil, nil).AppDeletedRetention(); got != 90*24*time.Hour {
		t.Fatalf("by default %v, want 90 days", got)
	}
	file := writeConfig(t, `app_deleted_retention = "30"`)
	if got := load(t, []string{"-config", file}, nil).AppDeletedRetention(); got != 30*24*time.Hour {
		t.Fatalf("from the file: %v", got)
	}
	env := map[string]string{"TASKTO_APP_DELETED_RETENTION": "14"}
	if got := load(t, []string{"-config", file}, env).AppDeletedRetention(); got != 14*24*time.Hour {
		t.Fatalf("env over file: %v", got)
	}
	if got := load(t, []string{"-config", file, "-app-deleted-retention", "7"}, env).AppDeletedRetention(); got != 7*24*time.Hour {
		t.Fatalf("flag over env: %v", got)
	}
	if got := load(t, []string{"-app-deleted-retention", "off"}, nil).AppDeletedRetention(); got != 0 {
		t.Fatalf("off: %v, want 0 (for ever)", got)
	}
}

func TestAppDeletedRetentionMustBeDaysOrOff(t *testing.T) {
	for _, bad := range []string{"0", "-5", "abc", "1.5", "40000", "1y", ""} {
		if _, err := Load([]string{"-app-deleted-retention", bad}, env(nil), io.Discard); err == nil {
			t.Errorf("-app-deleted-retention %q accepted", bad)
		}
	}
}

func TestTheLocalVoiceIsOffUntilTheOperatorTurnsItOn(t *testing.T) {
	if got := load(t, nil, nil).LocalSpeech(); got != "off" {
		t.Fatalf("the local voice by default = %q", got)
	}
	file := writeConfig(t, `speech_local = "supertonic"`)
	if got := load(t, []string{"-config", file}, nil).LocalSpeech(); got != "supertonic" {
		t.Fatalf("from the file: %q", got)
	}
	if got := load(t, []string{"-config", file}, map[string]string{"TASKTO_SPEECH_LOCAL": "off"}).LocalSpeech(); got != "off" {
		t.Fatalf("env over file: %q", got)
	}
	if _, err := Load([]string{"-speech-local", "piper"}, env(nil), io.Discard); err == nil {
		t.Fatal("a voice nothing ships was accepted")
	}
}

func TestPairedComputers(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil || cfg.PairedComputers {
		t.Fatalf("default: %v %v", cfg.PairedComputers, err)
	}
	cfg, err = Load([]string{"-paired-computers"}, env(nil), io.Discard)
	if err != nil || !cfg.PairedComputers {
		t.Fatalf("flag: %v %v", cfg.PairedComputers, err)
	}
	cfg, err = Load(nil, env(map[string]string{"TASKTO_PAIRED_COMPUTERS": "true"}), io.Discard)
	if err != nil || !cfg.PairedComputers {
		t.Fatalf("env: %v %v", cfg.PairedComputers, err)
	}
	cfg, err = Load([]string{"-paired-computers=false"}, env(map[string]string{"TASKTO_PAIRED_COMPUTERS": "true"}), io.Discard)
	if err != nil || cfg.PairedComputers {
		t.Fatalf("flag over env: %v %v", cfg.PairedComputers, err)
	}
	if _, err := Load(nil, env(map[string]string{"TASKTO_PAIRED_COMPUTERS": "maybe"}), io.Discard); err == nil {
		t.Fatal("a bad value was accepted")
	}
}

func TestPairedComputersFromTheConfigFile(t *testing.T) {
	file := writeConfig(t, `paired_computers = true`)
	if got := load(t, []string{"-config", file}, nil); !got.PairedComputers {
		t.Fatal("the file's paired_computers = true was not read")
	}
	if got := load(t, []string{"-config", file}, map[string]string{"TASKTO_PAIRED_COMPUTERS": "false"}); got.PairedComputers {
		t.Fatal("env false did not win over the file")
	}
	if got := load(t, []string{"-config", file, "-paired-computers=false"}, nil); got.PairedComputers {
		t.Fatal("the flag false did not win over the file")
	}
	if got := load(t, []string{"-config", writeConfig(t, `paired_computers = false`)}, map[string]string{"TASKTO_PAIRED_COMPUTERS": "true"}); !got.PairedComputers {
		t.Fatal("env true did not win over the file's false")
	}
	for _, bad := range []string{`paired_computers = 1`, `paired_computers = "yes"`} {
		if _, err := Load([]string{"-config", writeConfig(t, bad)}, env(nil), io.Discard); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestEverySourceThatSetsASettingPinsIt(t *testing.T) {
	file := writeConfig(t, "smtp_host = \"file.example.org\"\nsmtp_from = \"a@example.org\"\nkb_max_file_size = \"5MiB\"\naccount_deletion_days = \"30\"\n")
	cfg := load(t,
		[]string{"-config", file, "-smtp-from", "b@example.org", "-audit-retention", "off"},
		map[string]string{"TASKTO_SMTP_FROM": "env@example.org", "TASKTO_KB_MAX_FILE_SIZE": "9MiB", "TASKTO_PUSH_CONTACT": "", "TASKTO_APP_DELETED_RETENTION": "30"},
	)
	want := map[string]string{
		"config": PinnedByFlag, "smtp-host": PinnedByFile, "smtp-from": PinnedByFlag, "kb-max-file-size": PinnedByEnv,
		"account-deletion-days": PinnedByFile, "audit-retention": PinnedByFlag, "app-deleted-retention": PinnedByEnv,
	}
	for flag, by := range want {
		if got := cfg.PinnedBy(flag); got != by {
			t.Errorf("%s is pinned by %q, want %q", flag, got, by)
		}
	}
	for _, flag := range []string{"push-contact", "smtp-port", "addr", "storage-quota-user"} {
		if got := cfg.PinnedBy(flag); got != "" {
			t.Errorf("%s is pinned by %q though nothing set it (an empty variable doesn't)", flag, got)
		}
	}
}

func TestAFlagGivenEmptyPinsAndAnEnvConfigFilePins(t *testing.T) {
	cfg := load(t, []string{"-smtp-host="}, nil)
	if cfg.PinnedBy("smtp-host") != PinnedByFlag {
		t.Fatalf("an empty flag is still given: pinned by %q", cfg.PinnedBy("smtp-host"))
	}
	file := writeConfig(t, `addr = ":1"`)
	if got := load(t, nil, map[string]string{"TASKTO_CONFIG": file}).PinnedBy("config"); got != PinnedByEnv {
		t.Fatalf("config from the environment is pinned by %q", got)
	}
}

func TestValueSetAndValidateShareStartupsChecks(t *testing.T) {
	cfg := Default()
	if v, ok := cfg.Value("smtp-port"); !ok || v != "587" {
		t.Fatalf("the default port shows %q, %v: the number a start would use", v, ok)
	}
	if v, _ := cfg.Value("audit-retention"); v != "365" {
		t.Fatalf("the default audit retention shows %q", v)
	}
	if err := cfg.Set("smtp-port", "70000"); err == nil {
		t.Fatal("a port that stops a start was accepted")
	}
	if err := cfg.Set("nonsense", "1"); err == nil {
		t.Fatal("an unknown setting was accepted")
	}
	if err := cfg.Set("smtp-host", "smtp.example.org"); err != nil {
		t.Fatal(err)
	}
	if err := Validate(&cfg); err == nil {
		t.Fatal("an SMTP host without a sender passed the checks of a start")
	}
	if v, ok := cfg.Value("config"); !ok || v != "" {
		t.Fatalf("config shows %q, %v", v, ok)
	}
}

func TestASavedPasswordStandsInForThePasswordFileInTheCrossFieldChecks(t *testing.T) {
	base := Default()
	base.SMTPHost, base.SMTPFrom = "smtp.example.com", "taskto@example.com"
	for name, tc := range map[string]struct {
		change func(*Config)
		want   string
	}{
		"a username with a saved password":    {func(c *Config) { c.SMTPUsername, c.SMTPPasswordSaved = "u", true }, ""},
		"a username with a file":              {func(c *Config) { c.SMTPUsername, c.SMTPPasswordFile = "u", "/p" }, ""},
		"a username with neither":             {func(c *Config) { c.SMTPUsername = "u" }, "go together"},
		"a saved password with no username":   {func(c *Config) { c.SMTPPasswordSaved = true }, "go together"},
		"a saved password in clear text":      {func(c *Config) { c.SMTPUsername, c.SMTPPasswordSaved, c.SMTPSecurity = "u", true, "none" }, "clear text"},
		"a saved password without a host":     {func(c *Config) { c.SMTPHost, c.SMTPFrom, c.SMTPPasswordSaved = "", "", true }, "need -smtp-host"},
		"no password and no username at all":  {func(c *Config) {}, ""},
		"an unauthenticated relay, no saving": {func(c *Config) { c.SMTPSecurity = "none" }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := base
			tc.change(&cfg)
			err := Validate(&cfg)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoadNeverTakesASavedPasswordFromTheHost(t *testing.T) {
	cfg, err := Load([]string{"-smtp-host", "relay.example.com", "-smtp-from", "a@example.com"}, env(map[string]string{"TASKTO_SMTP_PASSWORD": "x"}), io.Discard)
	if err != nil || cfg.SMTPPasswordSaved {
		t.Fatalf("saved = %v, %v", cfg.SMTPPasswordSaved, err)
	}
	if _, err := Load([]string{"-smtp-host", "relay.example.com", "-smtp-from", "a@example.com", "-smtp-username", "u"}, env(nil), io.Discard); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("a host username with no password file: %v", err)
	}
}

func TestAPublicURLNeedsAHostName(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://taskto.example.com": true, "https://taskto.example.com:8443": true, "https://taskto.example.com:65535": true,
		"https://taskto.example.com:65536": false, "https://taskto.example.com:0": false, "https://taskto.example.com:99999999999": false, "https://taskto.example.com:": false, "https://:443": false, "https://": false,
		"https://taskto.example.com/x": false, "http://taskto.example.com": false, "https://u@taskto.example.com": false,
	} {
		_, err := ValidatePublicURL(in, false)
		if (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestTerminalWorkerOptIn(t *testing.T) {
	if load(t, nil, nil).Terminals {
		t.Fatal("on by default")
	}
	for _, mode := range []string{"", "off", "local", "local-unsafe", "container"} {
		args := []string{"-terminals", "-cli-workers", mode, "-cli-worker-socket", "/run/worker.sock"}
		if _, err := Load(args, env(nil), io.Discard); (err == nil) != (mode == "container") {
			t.Fatalf("mode %q: %v", mode, err)
		}
	}
	if _, err := Load([]string{"-terminals", "-unsafe-privileged-agents", "-cli-workers", "container", "-cli-worker-socket", "/run/worker.sock"}, env(nil), io.Discard); err == nil {
		t.Fatal("unsafe mode")
	}
}

func TestComputerTerminalsAreOffByDefaultAndNeedPairedComputers(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil || cfg.ComputerTerminals {
		t.Fatalf("default: %v %v", cfg.ComputerTerminals, err)
	}
	if cfg, err = Load([]string{"-paired-computers"}, env(map[string]string{"TASKTO_COMPUTER_TERMINALS": "true"}), io.Discard); err != nil || !cfg.ComputerTerminals {
		t.Fatalf("both on: %v %v", cfg.ComputerTerminals, err)
	}
	if _, err = Load([]string{"-computer-terminals"}, env(nil), io.Discard); err == nil || !strings.Contains(err.Error(), "-paired-computers") {
		t.Fatalf("without paired computers: %v", err)
	}
}
