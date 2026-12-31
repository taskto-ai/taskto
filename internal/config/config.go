package config

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	netmail "net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/hostaddr"
	"taskto.ai/taskto/internal/mail"
)

const HomeSocketName = "home.sock"

const AgentDefaultEnv = "TASKTO_AGENT_DEFAULT"

var CLIWorkerModes = []string{"off", "container", "local", "local-unsafe"}

type Config struct {
	Addr                    string
	DataDir                 string
	UpdateStatusDir         string
	UpdateRequestDir        string
	CapacityReportDir       string
	RestoreDrillDir         string
	RemovalsLogDir          string
	InsecureCookies         bool
	AuditLogStdout          bool
	TrustedProxies          string
	SSOProviders            string
	SSORows                 bool
	PublicURL               string
	SignInHosts             string
	SignInHostCheck         string
	DisablePasswordLogin    bool
	WorkspaceCreation       string
	ProviderEgressWorkspace string
	ProviderEgressPersonal  string

	Agent          bool
	AgentNode      string
	AgentEntry     string
	AgentProviders string

	CLIWorkers             string
	Terminals              bool
	AgentByDefault         bool
	defaultCLIWorkers      string
	LocalTerminals         bool
	LocalTerminalFolders   string
	CLIWorkerSocket        string
	UnsafePrivilegedAgents bool
	CLIProxyListen         string
	CLIProxyURL            string
	Browser                bool
	PairedComputers        bool
	ComputerTerminals      bool
	BrowserChromium        string

	KBMaxFileSize         int64
	KBLargeFileSize       int64
	KBMaxRepoSize         int64
	KBMaxUnversionedSize  int64
	StorageQuotaWorkspace int64
	StorageQuotaUser      int64
	AccountDeletionDays   int
	SpaceDeletionDays     int
	RecordMaxKiB          int
	RecordPageSize        int
	CLIFilesMax           int
	CLIFilesBytes         int64
	CLIFilesFile          int64
	CLIFilesPerPerson     int
	CLIFilesSeconds       int
	SearchVectorCache     int64

	DictationLocal string
	DictationCache string
	SpeechLocal    string
	SpeechCache    string
	AddonsDir      string
	PushContact    string

	SMTPHost         string
	SMTPPort         int
	SMTPSecurity     string
	SMTPFrom         string
	SMTPUsername     string
	SMTPPasswordFile string
	SMTPEgress       string

	SMTPPasswordSaved bool

	IntegrationEgress string

	AppGalleryURL    string
	AppGalleryKey    string
	AppGalleryEgress string

	ManagedOAuthURL string

	AuditRetentionDays int

	AppDeletedRetentionDays int

	SessionLifetimeMinutes    int
	SessionIdleTimeoutMinutes int

	AccessTokenMaxDays int

	MaxConcurrentTurns int
	MaxOpenStreams     int
	SearchMaxDocuments int

	ConfigFile  string
	ShowVersion bool

	Pinned map[string]string
}

const (
	PinnedByFile = "file"
	PinnedByEnv  = "env"
	PinnedByFlag = "flag"
)

func (c Config) PinnedBy(flag string) string { return c.Pinned[flag] }

func (c *Config) pin(flag, by string) {
	if c.Pinned == nil {
		c.Pinned = map[string]string{}
	}
	c.Pinned[flag] = by
}

func (c Config) Clone() Config {
	c.Pinned = maps.Clone(c.Pinned)
	return c
}

type Descriptor struct {
	Flag, Env, Key, Usage string
	Bool                  bool
}

func (c Config) Defaults() Config {
	d := Default()
	d.DataDir, d.Agent = c.DataDir, c.AgentByDefault
	d.CLIWorkers = c.DefaultCLIWorkers()
	return d
}

func (c Config) DefaultCLIWorkers() string {
	if c.defaultCLIWorkers == "" && c.CLIWorkerSocket != "" {
		return "off"
	}
	return c.defaultCLIWorkers
}

func Descriptors() []Descriptor {
	out := make([]Descriptor, 0, len(settings)+1)
	for _, s := range settings {
		out = append(out, Descriptor{Flag: s.flag, Env: s.env, Key: s.key, Usage: s.usage, Bool: s.isBool})
	}
	return append(out, Descriptor{Flag: "config", Env: "TASKTO_CONFIG", Usage: "config file to read"})
}

func (c Config) Value(flag string) (string, bool) {
	if flag == "config" {
		return c.ConfigFile, true
	}
	for _, s := range settings {
		if s.flag == flag {
			return s.get(c), true
		}
	}
	return "", false
}

func (c *Config) Set(flag, value string) error {
	for _, s := range settings {
		if s.flag == flag {
			return s.set(c, value)
		}
	}
	return fmt.Errorf("%q is not a setting", flag)
}

func Default() Config {
	return Config{Addr: "127.0.0.1:8080", DataDir: "data", AgentNode: "node"}
}

type setting struct {
	flag, env, key string
	usage          string
	isBool         bool
	get            func(Config) string
	set            func(*Config, string) error
}

var settings = []setting{
	{
		flag: "addr", env: "TASKTO_ADDR", key: "addr",
		usage: "address to listen on",
		get:   func(c Config) string { return c.Addr },
		set:   func(c *Config, v string) error { c.Addr = v; return nil },
	},
	{
		flag: "data-dir", env: "TASKTO_DATA_DIR", key: "data_dir",
		usage: "directory for the database and other stored data",
		get:   func(c Config) string { return c.DataDir },
		set:   func(c *Config, v string) error { c.DataDir = v; return nil },
	},
	{
		flag: "update-status-dir", env: "TASKTO_UPDATE_STATUS_DIR", key: "update_status_dir",
		usage: "the directory where the host's updater writes its status, which admins see in Settings > About (read-only; an absolute path)",
		get:   func(c Config) string { return c.UpdateStatusDir },
		set: func(c *Config, v string) error {
			if v != "" && !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.UpdateStatusDir = v
			return nil
		},
	},
	{
		flag: "update-request-dir", env: "TASKTO_UPDATE_REQUEST_DIR", key: "update_request_dir",
		usage: "the directory where Update now (Settings > About) puts its request, for the host's updater to take (writable; an absolute path)",
		get:   func(c Config) string { return c.UpdateRequestDir },
		set: func(c *Config, v string) error {
			if v != "" && !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.UpdateRequestDir = v
			return nil
		},
	},
	{
		flag: "capacity-report-dir", env: "TASKTO_CAPACITY_REPORT_DIR", key: "capacity_report_dir",
		usage: "the directory where the host's collector writes report.json, which admins see in Server admin > Capacity (read-only; an absolute path)",
		get:   func(c Config) string { return c.CapacityReportDir },
		set: func(c *Config, v string) error {
			if v != "" && !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.CapacityReportDir = v
			return nil
		},
	},
	{
		flag: "restore-drill-dir", env: "TASKTO_RESTORE_DRILL_DIR", key: "restore_drill_dir",
		usage: "the directory where the host's restore drill writes drill.json, whose last result admins see in Server admin > Capacity (read-only; an absolute path)",
		get:   func(c Config) string { return c.RestoreDrillDir },
		set: func(c *Config, v string) error {
			if v != "" && !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.RestoreDrillDir = v
			return nil
		},
	},
	{
		flag: "removals-log-dir", env: "TASKTO_REMOVALS_LOG_DIR", key: "removals_log_dir",
		usage: "the directory, outside the data directory, of the removals log that taskto restore replays (writable; an absolute path; empty is off)",
		get:   func(c Config) string { return c.RemovalsLogDir },
		set: func(c *Config, v string) error {
			if v != "" && !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.RemovalsLogDir = v
			return nil
		},
	},
	{
		flag: "insecure-cookies", env: "TASKTO_INSECURE_COOKIES", key: "insecure_cookies", isBool: true,
		usage: "send the session cookie over plain http (local development only)",
		get:   func(c Config) string { return strconv.FormatBool(c.InsecureCookies) },
		set:   setBool(func(c *Config) *bool { return &c.InsecureCookies }),
	},
	{
		flag: "audit-log-stdout", env: "TASKTO_AUDIT_LOG_STDOUT", key: "audit_log_stdout", isBool: true,
		usage: "also write every audit event to standard output as one JSON line with the fields of the audit export (docs/audit.md)",
		get:   func(c Config) string { return strconv.FormatBool(c.AuditLogStdout) },
		set:   setBool(func(c *Config) *bool { return &c.AuditLogStdout }),
	},
	{
		flag: "trusted-proxies", env: "TASKTO_TRUSTED_PROXIES", key: "trusted_proxies",
		usage: "reverse proxies whose X-Forwarded-For is believed: comma-separated IP addresses or CIDR prefixes",
		get:   func(c Config) string { return c.TrustedProxies },
		set: func(c *Config, v string) error {
			if _, err := ParseTrustedProxies(v); err != nil {
				return err
			}
			c.TrustedProxies = v
			return nil
		},
	},
	{
		flag: "sso-providers", env: "TASKTO_SSO_PROVIDERS", key: "sso_providers",
		usage: "the single sign-on providers file, JSON (docs/sso.md); needs -public-url",
		get:   func(c Config) string { return c.SSOProviders },
		set:   func(c *Config, v string) error { c.SSOProviders = v; return nil },
	},
	{
		flag: "public-url", env: "TASKTO_PUBLIC_URL", key: "public_url",
		usage: "the server's external https origin, such as https://taskto.example.com, for single sign-on's redirect URIs and integrations' webhook addresses (the proxy must forward POST /hooks/*)",
		get:   func(c Config) string { return c.PublicURL },
		set:   func(c *Config, v string) error { c.PublicURL = v; return nil },
	},
	{
		flag: "sign-in-hosts", env: "TASKTO_SIGN_IN_HOSTS", key: "sign_in_hosts",
		usage: "other host names people sign in at besides -public-url's: exact names, comma-separated, with the port when it isn't 443 (docs/install.md)",
		get:   func(c Config) string { return c.SignInHosts },
		set: func(c *Config, v string) error {
			if _, err := hostaddr.ParseList(v); err != nil {
				return err
			}
			c.SignInHosts = v
			return nil
		},
	},
	{
		flag: "sign-in-host-check", env: "TASKTO_SIGN_IN_HOST_CHECK", key: "sign_in_host_check",
		usage: "what a sign-in under a host name that is neither -public-url's, nor in -sign-in-hosts, nor loopback gets: warn (default; it works and is noted) or refuse",
		get:   func(c Config) string { return c.SignInHostCheckMode() },
		set: func(c *Config, v string) error {
			if v != hostaddr.Warn && v != hostaddr.Refuse {
				return fmt.Errorf("want %s or %s, got %q", hostaddr.Warn, hostaddr.Refuse, v)
			}
			c.SignInHostCheck = v
			return nil
		},
	},
	{
		flag: "disable-password-login", env: "TASKTO_DISABLE_PASSWORD_LOGIN", key: "disable_password_login", isBool: true,
		usage: "turn password logins off, so everyone signs in with a single sign-on provider (needs -sso-providers)",
		get:   func(c Config) string { return strconv.FormatBool(c.DisablePasswordLogin) },
		set:   setBool(func(c *Config) *bool { return &c.DisablePasswordLogin }),
	},
	{
		flag: "workspace-creation", env: "TASKTO_WORKSPACE_CREATION", key: "workspace_creation",
		usage: "who may create a workspace: admins (default; an admin of any workspace), anyone (everyone signed in) or off",
		get:   func(c Config) string { return c.WorkspaceCreationMode() },
		set: func(c *Config, v string) error {
			switch v {
			case "admins", "anyone", "off":
				c.WorkspaceCreation = v
				return nil
			}
			return errors.New("must be admins, anyone or off")
		},
	},
	{
		flag: "provider-egress-workspace", env: "TASKTO_PROVIDER_EGRESS_WORKSPACE", key: "provider_egress_workspace",
		usage: "where workspaces' provider accounts may connect: any, public, or a comma-separated list of public, hosts and CIDR prefixes (default any)",
		get:   func(c Config) string { return c.ProviderEgressWorkspace },
		set:   setProviderEgress(func(c *Config) *string { return &c.ProviderEgressWorkspace }),
	},
	{
		flag: "provider-egress-personal", env: "TASKTO_PROVIDER_EGRESS_PERSONAL", key: "provider_egress_personal",
		usage: "where members' personal provider accounts may connect: any, public, or a comma-separated list of public, hosts and CIDR prefixes (default any)",
		get:   func(c Config) string { return c.ProviderEgressPersonal },
		set:   setProviderEgress(func(c *Config) *string { return &c.ProviderEgressPersonal }),
	},
	{
		flag: "smtp-host", env: "TASKTO_SMTP_HOST", key: "smtp_host",
		usage: "the SMTP server that sends the server's email (invitations, password resets, notifications); empty means no email",
		get:   func(c Config) string { return c.SMTPHost },
		set: func(c *Config, v string) error {
			host, err := mail.NormalizeHost(v)
			if err != nil {
				return errors.New("want a host name or IP address, with the port in -smtp-port")
			}
			c.SMTPHost = host
			return nil
		},
	},
	{
		flag: "smtp-port", env: "TASKTO_SMTP_PORT", key: "smtp_port",
		usage: "the SMTP server's port (default 587 with starttls, 465 with tls, 25 with none)",
		get:   func(c Config) string { return strconv.Itoa(c.SMTPPortNumber()) },
		set: func(c *Config, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 65535 {
				return errors.New("want a port from 1 to 65535")
			}
			c.SMTPPort = n
			return nil
		},
	},
	{
		flag: "smtp-security", env: "TASKTO_SMTP_SECURITY", key: "smtp_security",
		usage: "how the SMTP connection is secured: starttls (default), tls (implicit TLS) or none (a trusted local relay)",
		get:   func(c Config) string { return c.SMTPSecurityMode() },
		set: func(c *Config, v string) error {
			switch v {
			case "starttls", "tls", "none":
				c.SMTPSecurity = v
				return nil
			}
			return errors.New("must be starttls, tls or none")
		},
	},
	{
		flag: "smtp-from", env: "TASKTO_SMTP_FROM", key: "smtp_from",
		usage: "the sender of the server's email: an address, or Name <address>; needed with -smtp-host",
		get:   func(c Config) string { return c.SMTPFrom },
		set: func(c *Config, v string) error {
			a, err := netmail.ParseAddress(v)
			if err != nil {
				return errors.New("want an email address, or Name <address>")
			}
			c.SMTPFrom = a.String()
			return nil
		},
	},
	{
		flag: "smtp-username", env: "TASKTO_SMTP_USERNAME", key: "smtp_username",
		usage: "the user to sign in to the SMTP server as; needs -smtp-password-file",
		get:   func(c Config) string { return c.SMTPUsername },
		set:   func(c *Config, v string) error { c.SMTPUsername = v; return nil },
	},
	{
		flag: "smtp-password-file", env: "TASKTO_SMTP_PASSWORD_FILE", key: "smtp_password_file",
		usage: "the file the SMTP password is read from at startup (an absolute path); the password itself is never a setting",
		get:   func(c Config) string { return c.SMTPPasswordFile },
		set: func(c *Config, v string) error {
			if !filepath.IsAbs(v) {
				return errors.New("want an absolute path")
			}
			c.SMTPPasswordFile = v
			return nil
		},
	},
	{
		flag: "smtp-egress", env: "TASKTO_SMTP_EGRESS", key: "smtp_egress",
		usage: "where the SMTP connection may go: any, public, or a comma-separated list of public, hosts and CIDR prefixes (default any)",
		get:   func(c Config) string { return c.SMTPEgress },
		set:   setEgress(func(c *Config) *string { return &c.SMTPEgress }),
	},
	{
		flag: "integration-egress", env: "TASKTO_INTEGRATION_EGRESS", key: "integration_egress",
		usage: "where calls to integrations' providers may go: public, any, or a comma-separated list of public, hosts and CIDR prefixes (default public)",
		get:   func(c Config) string { return c.IntegrationEgress },
		set:   setIntegrationEgress(func(c *Config) *string { return &c.IntegrationEgress }),
	},
	{
		flag: "managed-oauth-url", env: "TASKTO_MANAGED_OAUTH_URL", key: "managed_oauth_url",
		usage: "the https address of a managed Google sign-in broker (empty means off: members connect Google Drive only through the workspace's own OAuth client)",
		get:   func(c Config) string { return c.ManagedOAuthURL },
		set:   setManagedOAuthURL,
	},
	{
		flag: "app-gallery-url", env: "TASKTO_APP_GALLERY_URL", key: "app_gallery_url",
		usage: "the https address of a signed app gallery's catalog (empty means no gallery); needs -app-gallery-key",
		get:   func(c Config) string { return c.AppGalleryURL },
		set:   setAppGalleryURL,
	},
	{
		flag: "app-gallery-key", env: "TASKTO_APP_GALLERY_KEY", key: "app_gallery_key",
		usage: "the base64 Ed25519 public key the gallery's catalog is signed with; two, comma-separated, while the gallery changes its key",
		get:   func(c Config) string { return c.AppGalleryKey },
		set:   setAppGalleryKey,
	},
	{
		flag: "app-gallery-egress", env: "TASKTO_APP_GALLERY_EGRESS", key: "app_gallery_egress",
		usage: "where the gallery fetch may go: public, any, or a comma-separated list of public, hosts and CIDR prefixes (default public)",
		get:   func(c Config) string { return c.AppGalleryEgress },
		set:   setAppGalleryEgress,
	},
	{
		flag: "agent", env: "TASKTO_AGENT", key: "agent", isBool: true,
		usage: "run the agent runtime (a Node.js sidecar)",
		get:   func(c Config) string { return strconv.FormatBool(c.Agent) },
		set:   setBool(func(c *Config) *bool { return &c.Agent }),
	},
	{
		flag: "agent-node", env: "TASKTO_AGENT_NODE", key: "agent_node",
		usage: "Node.js executable for the agent runtime",
		get:   func(c Config) string { return c.AgentNode },
		set:   func(c *Config, v string) error { c.AgentNode = v; return nil },
	},
	{
		flag: "agent-entry", env: "TASKTO_AGENT_ENTRY", key: "agent_entry",
		usage: "the agent runtime's entry point (default: agent/dist/index.js next to the binary or in the working directory)",
		get:   func(c Config) string { return c.AgentEntry },
		set:   func(c *Config, v string) error { c.AgentEntry = v; return nil },
	},
	{
		flag: "agent-providers", env: "TASKTO_AGENT_PROVIDERS", key: "agent_providers",
		usage: "the operator's model providers file for the agent runtime, offered to everyone (default: none)",
		get:   func(c Config) string { return c.AgentProviders },
		set:   func(c *Config, v string) error { c.AgentProviders = v; return nil },
	},
	{
		flag: "cli-workers", env: "TASKTO_CLI_WORKERS", key: "cli_workers",
		usage: "run conversations on the users' own Claude Code, Codex and Grok Build logins, and Antigravity's in container mode: off, container (a worker of its own, see -cli-worker-socket), local (one-user instances only) or local-unsafe (development); default local, or off where the server could act as root",
		get: func(c Config) string {
			if c.CLIWorkers == "" {
				return "off"
			}
			return c.CLIWorkers
		},
		set: func(c *Config, v string) error {
			if slices.Contains(CLIWorkerModes, v) {
				c.CLIWorkers = v
				return nil
			}
			return fmt.Errorf("must be off, container, local or local-unsafe")
		},
	},
	{
		flag: "unsafe-privileged-agents", env: "TASKTO_UNSAFE_PRIVILEGED_AGENTS", key: "unsafe_privileged_agents", isBool: true,
		usage: "development only: start the agent runtime and local CLI workers even when this server runs as root or has a passwordless sudo",
		get:   func(c Config) string { return strconv.FormatBool(c.UnsafePrivilegedAgents) },
		set:   setBool(func(c *Config) *bool { return &c.UnsafePrivilegedAgents }),
	},
	{
		flag: "terminals", env: "TASKTO_TERMINALS", key: "terminals", isBool: true,
		usage: "enable personal desk shells on the isolated terminal worker (requires container CLI workers)",
		get:   func(c Config) string { return strconv.FormatBool(c.Terminals) },
		set:   setBool(func(c *Config) *bool { return &c.Terminals }),
	},
	{
		flag: "local-terminals", env: "TASKTO_LOCAL_TERMINALS", key: "local_terminals", isBool: true,
		usage: "let the one person of this server open a shell of this server's own account from a browser on this same machine (requires -cli-workers local, a loopback -addr and no -public-url)",
		get:   func(c Config) string { return strconv.FormatBool(c.LocalTerminals) },
		set:   setBool(func(c *Config) *bool { return &c.LocalTerminals }),
	},
	{
		flag: "local-terminal-folders", env: "TASKTO_LOCAL_TERMINAL_FOLDERS", key: "local_terminal_folders",
		usage: "folders a local terminal may start in besides the home folder: comma-separated absolute paths",
		get:   func(c Config) string { return c.LocalTerminalFolders },
		set: func(c *Config, v string) error {
			if _, err := ParseLocalTerminalFolders(v); err != nil {
				return err
			}
			c.LocalTerminalFolders = v
			return nil
		},
	},
	{
		flag: "cli-worker-socket", env: "TASKTO_CLI_WORKER_SOCKET", key: "cli_worker_socket",
		usage: "the CLI worker's socket, with -cli-workers container",
		get:   func(c Config) string { return c.CLIWorkerSocket },
		set:   func(c *Config, v string) error { c.CLIWorkerSocket = v; return nil },
	},
	{
		flag: "cli-proxy-listen", env: "TASKTO_CLI_PROXY_LISTEN", key: "cli_proxy_listen",
		usage: "where the per-turn proxy listens (workspaces' shared CLI accounts, and taskto's tools for CLI turns), apart from the public address: host:port, or unix:/path for the CLI worker to relay (default: 127.0.0.1 on a free port with -cli-workers local or local-unsafe; none with container)",
		get:   func(c Config) string { return c.CLIProxyListen },
		set:   func(c *Config, v string) error { c.CLIProxyListen = v; return nil },
	},
	{
		flag: "cli-proxy-url", env: "TASKTO_CLI_PROXY_URL", key: "cli_proxy_url",
		usage: "the per-turn proxy as the CLIs reach it, such as http://127.0.0.1:8081 (default: its listen address with -cli-workers local)",
		get:   func(c Config) string { return c.CLIProxyURL },
		set:   func(c *Config, v string) error { c.CLIProxyURL = v; return nil },
	},
	{
		flag: "browser", env: "TASKTO_BROWSER", key: "browser", isBool: true,
		usage: "give the agent a browser per user, with a live view and hand-over for logins (with -cli-workers off, container, local or local-unsafe; unset takes the default)",
		get:   func(c Config) string { return strconv.FormatBool(c.Browser) },
		set:   setBool(func(c *Config) *bool { return &c.Browser }),
	},
	{
		flag: "paired-computers", env: "TASKTO_PAIRED_COMPUTERS", key: "paired_computers", isBool: true,
		usage: "let members pair their own computers to this server (serves /node/pair, /node/connect, /node/tunnel and Settings > Computers; off by default; the reverse proxy must pass WebSocket upgrades on /node/tunnel)",
		get:   func(c Config) string { return strconv.FormatBool(c.PairedComputers) },
		set:   setBool(func(c *Config) *bool { return &c.PairedComputers }),
	},
	{
		flag: "computer-terminals", env: "TASKTO_COMPUTER_TERMINALS", key: "computer_terminals", isBool: true,
		usage: "let people open a terminal on their own paired computer, where its owner turned that on at the computer and in Settings (off by default; requires -paired-computers)",
		get:   func(c Config) string { return strconv.FormatBool(c.ComputerTerminals) },
		set:   setBool(func(c *Config) *bool { return &c.ComputerTerminals }),
	},
	{
		flag: "browser-chromium", env: "TASKTO_BROWSER_CHROMIUM", key: "browser_chromium",
		usage: "the agent browser's Chromium in local mode (default: chromium on the PATH)",
		get:   func(c Config) string { return c.BrowserChromium },
		set:   func(c *Config, v string) error { c.BrowserChromium = v; return nil },
	},
	{
		flag: "kb-max-file-size", env: "TASKTO_KB_MAX_FILE_SIZE", key: "kb_max_file_size",
		usage: "largest file of any kind in the knowledge base, in bytes or with KiB, MiB or GiB (default 2GiB)",
		get:   func(c Config) string { return formatSize(c.KBMaxFileSize) },
		set:   setSize(func(c *Config) *int64 { return &c.KBMaxFileSize }),
	},
	{
		flag: "kb-large-file-size", env: "TASKTO_KB_LARGE_FILE_SIZE", key: "kb_large_file_size",
		usage: "size over which a knowledge-base file other than Markdown is kept out of git, unversioned (audio and video always are), and the largest Markdown document, in bytes or with KiB, MiB or GiB (default 50MiB)",
		get:   func(c Config) string { return formatSize(c.KBLargeFileSize) },
		set:   setSize(func(c *Config) *int64 { return &c.KBLargeFileSize }),
	},
	{
		flag: "kb-max-repo-size", env: "TASKTO_KB_MAX_REPO_SIZE", key: "kb_max_repo_size",
		usage: "cap on each space's knowledge-base repository, history included, in bytes or with KiB, MiB or GiB (default 1GiB)",
		get:   func(c Config) string { return formatSize(c.KBMaxRepoSize) },
		set:   setSize(func(c *Config) *int64 { return &c.KBMaxRepoSize }),
	},
	{
		flag: "kb-max-unversioned-size", env: "TASKTO_KB_MAX_UNVERSIONED_SIZE", key: "kb_max_unversioned_size",
		usage: "cap on the bytes of each space's unversioned knowledge-base files (large files, audio and video), in bytes or with KiB, MiB or GiB (default 20GiB)",
		get:   func(c Config) string { return formatSize(c.KBMaxUnversionedSize) },
		set:   setSize(func(c *Config) *int64 { return &c.KBMaxUnversionedSize }),
	},
	{
		flag: "storage-quota-workspace", env: "TASKTO_STORAGE_QUOTA_WORKSPACE", key: "storage_quota_workspace",
		usage: "most each workspace may store in all its spaces (knowledge base and app photos), in bytes or with KiB, MiB or GiB (default: unlimited)",
		get:   func(c Config) string { return formatSize(c.StorageQuotaWorkspace) },
		set:   setSize(func(c *Config) *int64 { return &c.StorageQuotaWorkspace }),
	},
	{
		flag: "storage-quota-user", env: "TASKTO_STORAGE_QUOTA_USER", key: "storage_quota_user",
		usage: "most each member's private space may store (knowledge base and app photos), in bytes or with KiB, MiB or GiB (default: unlimited)",
		get:   func(c Config) string { return formatSize(c.StorageQuotaUser) },
		set:   setSize(func(c *Config) *int64 { return &c.StorageQuotaUser }),
	},
	{
		flag: "record-max-kib", env: "TASKTO_RECORD_MAX_KIB", key: "record_max_kib",
		usage: "largest record of the record store, in KiB, from 1 to 1024 (default 64)",
		get:   boundedGet(func(c Config) int { return c.RecordMaxKiB }, 64),
		set:   boundedSet(func(c *Config) *int { return &c.RecordMaxKiB }, 1, 1024),
	},
	{
		flag: "record-page-size", env: "TASKTO_RECORD_PAGE_SIZE", key: "record_page_size",
		usage: "most records of the record store in one page of a list, from 1 to 1000 (default 100)",
		get:   boundedGet(func(c Config) int { return c.RecordPageSize }, 100),
		set:   boundedSet(func(c *Config) *int { return &c.RecordPageSize }, 1, 1000),
	},
	{
		flag: "account-deletion-days", env: "TASKTO_ACCOUNT_DELETION_DAYS", key: "account_deletion_days",
		usage: "days a deleted account is kept, switched off and cancellable by an operator, before everything it owned alone is purged, from 1 to 365 (default 14)",
		get: func(c Config) string {
			if c.AccountDeletionDays == 0 {
				return "14"
			}
			return strconv.Itoa(c.AccountDeletionDays)
		},
		set: func(c *Config, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 365 {
				return errors.New("want a number of days from 1 to 365")
			}
			c.AccountDeletionDays = n
			return nil
		},
	},
	{
		flag: "space-deletion-days", env: "TASKTO_SPACE_DELETION_DAYS", key: "space_deletion_days",
		usage: "days a shared space an admin asked to delete is kept, archived and cancellable by an admin, before the purge may start, from 1 to 365 (default 30)",
		get:   boundedGet(func(c Config) int { return c.SpaceDeletionDays }, DefaultSpaceDeletionDays),
		set:   boundedSet(func(c *Config) *int { return &c.SpaceDeletionDays }, 1, 365),
	},
	{
		flag: "cli-files-max-files", env: "TASKTO_CLI_FILES_MAX_FILES", key: "cli_files_max_files",
		usage: "most files a CLI conversation's working folder of the person's files holds, from 1 to 7000 (default 5000); the rest aren't written and the CLI is told which",
		get:   boundedGet(func(c Config) int { return c.CLIFilesMax }, 5000),
		set:   boundedSet(func(c *Config) *int { return &c.CLIFilesMax }, 1, 7000),
	},
	{
		flag: "cli-files-max-bytes", env: "TASKTO_CLI_FILES_MAX_BYTES", key: "cli_files_max_bytes",
		usage: "most bytes a CLI conversation's working folder of the person's files holds, in bytes or with KiB, MiB or GiB (default 512MiB)",
		get: func(c Config) string {
			if c.CLIFilesBytes == 0 {
				return "512MiB"
			}
			return formatSize(c.CLIFilesBytes)
		},
		set: setSize(func(c *Config) *int64 { return &c.CLIFilesBytes }),
	},
	{
		flag: "cli-files-max-file", env: "TASKTO_CLI_FILES_MAX_FILE", key: "cli_files_max_file",
		usage: "largest file written to a CLI conversation's working folder or saved back from it, never over the knowledge base's file limit (default 100MiB)",
		get: func(c Config) string {
			if c.CLIFilesFile == 0 {
				return "100MiB"
			}
			return formatSize(c.CLIFilesFile)
		},
		set: setSize(func(c *Config) *int64 { return &c.CLIFilesFile }),
	},
	{
		flag: "cli-files-per-person", env: "TASKTO_CLI_FILES_PER_PERSON", key: "cli_files_per_person",
		usage: "working folders of CLI conversations kept per person, from 1 to 50; past it the oldest is saved and removed (default 3)",
		get:   boundedGet(func(c Config) int { return c.CLIFilesPerPerson }, 3),
		set:   boundedSet(func(c *Config) *int { return &c.CLIFilesPerPerson }, 1, 50),
	},
	{
		flag: "cli-files-seconds", env: "TASKTO_CLI_FILES_SECONDS", key: "cli_files_seconds",
		usage: "seconds a call that writes or collects a CLI conversation's working folder may take, from 1 to 900 (default 120)",
		get:   boundedGet(func(c Config) int { return c.CLIFilesSeconds }, 120),
		set:   boundedSet(func(c *Config) *int { return &c.CLIFilesSeconds }, 1, 900),
	},
	{
		flag: "search-vector-cache", env: "TASKTO_SEARCH_VECTOR_CACHE", key: "search_vector_cache",
		usage: "most memory semantic search keeps vectors in, in bytes or with KiB, MiB or GiB, or off (default 1GiB)",
		get: func(c Config) string {
			if c.SearchVectorCache < 0 {
				return "off"
			}
			return formatSize(c.SearchVectorCache)
		},
		set: func(c *Config, v string) error {
			if v == "off" {
				c.SearchVectorCache = -1
				return nil
			}
			return setSize(func(c *Config) *int64 { return &c.SearchVectorCache })(c, v)
		},
	},
	{
		flag: "dictation-local", env: "TASKTO_DICTATION_LOCAL", key: "dictation_local",
		usage: "the local speech model for dictation, downloaded on first use: parakeet-v3, whistle or off (default parakeet-v3)",
		get:   func(c Config) string { return c.LocalDictation() },
		set: func(c *Config, v string) error {
			switch v {
			case "parakeet-v3", "whistle", "off":
				c.DictationLocal = v
				return nil
			}
			return fmt.Errorf("must be parakeet-v3, whistle or off")
		},
	},
	{
		flag: "dictation-cache", env: "TASKTO_DICTATION_CACHE", key: "dictation_cache",
		usage: "where the local speech model's files are kept (default <data-dir>/cache/dictation)",
		get:   func(c Config) string { return c.DictationCache },
		set:   func(c *Config, v string) error { c.DictationCache = v; return nil },
	},
	{
		flag: "speech-local", env: "TASKTO_SPEECH_LOCAL", key: "speech_local",
		usage: "the local voice for spoken replies, downloaded on first use: supertonic or off (default off)",
		get:   func(c Config) string { return c.LocalSpeech() },
		set: func(c *Config, v string) error {
			if v != "supertonic" && v != "off" {
				return fmt.Errorf("must be supertonic or off")
			}
			c.SpeechLocal = v
			return nil
		},
	},
	{
		flag: "speech-cache", env: "TASKTO_SPEECH_CACHE", key: "speech_cache",
		usage: "where the local voice's files are kept (default <data-dir>/cache/speech)",
		get:   func(c Config) string { return c.SpeechCache },
		set:   func(c *Config, v string) error { c.SpeechCache = v; return nil },
	},
	{
		flag: "addons-dir", env: "TASKTO_ADDONS_DIR", key: "addons_dir",
		usage: "where the operator installs add-ons such as Desert Ant Voz (default <data-dir>/addons)",
		get:   func(c Config) string { return c.AddonsDir },
		set:   func(c *Config, v string) error { c.AddonsDir = v; return nil },
	},
	{
		flag: "audit-retention", env: "TASKTO_AUDIT_RETENTION", key: "audit_retention",
		usage: "days the audit log's events are kept before they are removed, or off to keep them for ever (default 365)",
		get: func(c Config) string {
			switch {
			case c.AuditRetentionDays < 0:
				return "off"
			case c.AuditRetentionDays == 0:
				return strconv.Itoa(int(audit.DefaultRetention / (24 * time.Hour)))
			}
			return strconv.Itoa(c.AuditRetentionDays)
		},
		set: func(c *Config, v string) error {
			if v == "off" {
				c.AuditRetentionDays = -1
				return nil
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 36500 {
				return fmt.Errorf("want a number of days from 1 to 36500, or off, got %q", v)
			}
			c.AuditRetentionDays = n
			return nil
		},
	},
	{
		flag: "app-deleted-retention", env: "TASKTO_APP_DELETED_RETENTION", key: "app_deleted_retention",
		usage: "days an app's deleted records stay restorable before they and their history are removed, or off to keep them for ever (default 90)",
		get: func(c Config) string {
			switch {
			case c.AppDeletedRetentionDays < 0:
				return "off"
			case c.AppDeletedRetentionDays == 0:
				return "90"
			}
			return strconv.Itoa(c.AppDeletedRetentionDays)
		},
		set: func(c *Config, v string) error {
			if v == "off" {
				c.AppDeletedRetentionDays = -1
				return nil
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 36500 {
				return fmt.Errorf("want a number of days from 1 to 36500, or off, got %q", v)
			}
			c.AppDeletedRetentionDays = n
			return nil
		},
	},
	{
		flag: "session-lifetime", env: "TASKTO_SESSION_LIFETIME", key: "session_lifetime",
		usage: "minutes a login session lasts from its creation, from 60 to 43200 (default 43200, 30 days)",
		get:   func(c Config) string { return strconv.Itoa(int(c.SessionLifetime() / time.Minute)) },
		set: func(c *Config, v string) error {
			n, err := strconv.Atoi(v)
			if err != nil || n < MinSessionLifetimeMinutes || n > MaxSessionMinutes {
				return fmt.Errorf("want a number of minutes from %d to %d, got %q", MinSessionLifetimeMinutes, MaxSessionMinutes, v)
			}
			c.SessionLifetimeMinutes = n
			return nil
		},
	},
	{
		flag: "session-idle-timeout", env: "TASKTO_SESSION_IDLE_TIMEOUT", key: "session_idle_timeout",
		usage: "minutes a login session may go unused before it ends, from 15 to 43200, or off (default off)",
		get: func(c Config) string {
			if c.SessionIdleTimeoutMinutes == 0 {
				return "off"
			}
			return strconv.Itoa(c.SessionIdleTimeoutMinutes)
		},
		set: func(c *Config, v string) error {
			if v == "off" {
				c.SessionIdleTimeoutMinutes = 0
				return nil
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < MinSessionIdleMinutes || n > MaxSessionMinutes {
				return fmt.Errorf("want a number of minutes from %d to %d, or off, got %q", MinSessionIdleMinutes, MaxSessionMinutes, v)
			}
			c.SessionIdleTimeoutMinutes = n
			return nil
		},
	},
	{
		flag: "access-token-max-days", env: "TASKTO_ACCESS_TOKEN_MAX_DAYS", key: "access_token_max_days",
		usage: "days an access token may last from its creation, from 1 to 365, or off for no cap (default off)",
		get: func(c Config) string {
			if c.AccessTokenMaxDays == 0 {
				return "off"
			}
			return strconv.Itoa(c.AccessTokenMaxDays)
		},
		set: func(c *Config, v string) error {
			if v == "off" {
				c.AccessTokenMaxDays = 0
				return nil
			}
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > MaxAccessTokenMaxDays {
				return fmt.Errorf("want a number of days from 1 to %d, or off, got %q", MaxAccessTokenMaxDays, v)
			}
			c.AccessTokenMaxDays = n
			return nil
		},
	},
	{
		flag: "max-concurrent-turns", env: "TASKTO_MAX_CONCURRENT_TURNS", key: "max_concurrent_turns",
		usage: "agent turns this server runs at once, from 1 to 100000, or off for no limit (default off); a turn over it is refused with 429 and running turns are never cut",
		get:   offOrCountGet(func(c Config) int { return c.MaxConcurrentTurns }),
		set:   offOrCountSet(func(c *Config) *int { return &c.MaxConcurrentTurns }),
	},
	{
		flag: "max-open-streams", env: "TASKTO_MAX_OPEN_STREAMS", key: "max_open_streams",
		usage: "live event streams this server keeps open at once, from 1 to 100000, or off for no limit (default off); a stream over it is refused with 429 and open streams are never closed",
		get:   offOrCountGet(func(c Config) int { return c.MaxOpenStreams }),
		set:   offOrCountSet(func(c *Config) *int { return &c.MaxOpenStreams }),
	},
	{
		flag: "search-max-documents", env: "TASKTO_SEARCH_MAX_DOCUMENTS", key: "search_max_documents",
		usage: "documents the search index holds, from 1 to 100000000, or off for no limit (default off); past it new documents are left out of the index, never removed from it",
		get:   offOrCountGet(func(c Config) int { return c.SearchMaxDocuments }),
		set:   offOrCountSet(func(c *Config) *int { return &c.SearchMaxDocuments }),
	},
	{
		flag: "push-contact", env: "TASKTO_PUSH_CONTACT", key: "push_contact",
		usage: "how browsers' push services can reach you, a mailto: or https: URL (default https://taskto.ai)",
		get:   func(c Config) string { return c.PushContact },
		set: func(c *Config, v string) error {
			if err := ValidatePushContact(v); err != nil {
				return err
			}
			c.PushContact = v
			return nil
		},
	},
}

func (c Config) WorkspaceCreationMode() string {
	if c.WorkspaceCreation == "" {
		return "admins"
	}
	return c.WorkspaceCreation
}

func (c Config) SMTPSecurityMode() string {
	if c.SMTPSecurity == "" {
		return "starttls"
	}
	return c.SMTPSecurity
}

func (c Config) SMTPPortNumber() int {
	if c.SMTPPort != 0 {
		return c.SMTPPort
	}
	switch c.SMTPSecurityMode() {
	case "tls":
		return 465
	case "none":
		return 25
	}
	return 587
}

func (c Config) SMTPEgressPolicy() egress.Policy {
	p, _ := egress.Parse(c.SMTPEgress)
	return p
}

func (c Config) IntegrationEgressPolicy() egress.Policy {
	public := egress.MustParse("public")
	if strings.TrimSpace(c.IntegrationEgress) == "" {
		return public
	}
	p, err := egress.Parse(c.IntegrationEgress)
	if err != nil {
		return public
	}
	return p
}

func (c Config) AuditRetention() time.Duration {
	switch {
	case c.AuditRetentionDays < 0:
		return 0
	case c.AuditRetentionDays == 0:
		return audit.DefaultRetention
	}
	return time.Duration(c.AuditRetentionDays) * 24 * time.Hour
}

func (c Config) AppDeletedRetention() time.Duration {
	switch {
	case c.AppDeletedRetentionDays < 0:
		return 0
	case c.AppDeletedRetentionDays == 0:
		return 90 * 24 * time.Hour
	}
	return time.Duration(c.AppDeletedRetentionDays) * 24 * time.Hour
}

const (
	MinSessionLifetimeMinutes = 60
	MinSessionIdleMinutes     = 15
	MaxSessionMinutes         = 30 * 24 * 60
)

const DefaultSpaceDeletionDays = 30

func (c Config) SpaceDeletionGrace() time.Duration {
	days := c.SpaceDeletionDays
	if days == 0 {
		days = DefaultSpaceDeletionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

func (c Config) SessionLifetime() time.Duration {
	if c.SessionLifetimeMinutes == 0 {
		return MaxSessionMinutes * time.Minute
	}
	return time.Duration(c.SessionLifetimeMinutes) * time.Minute
}

const MaxAccessTokenMaxDays = 365

func (c Config) AccessTokenMaxAge() time.Duration {
	return time.Duration(c.AccessTokenMaxDays) * 24 * time.Hour
}

func (c Config) SessionIdleTimeout() time.Duration {
	return time.Duration(c.SessionIdleTimeoutMinutes) * time.Minute
}

func (c Config) LocalDictation() string {
	if c.DictationLocal == "" {
		return "parakeet-v3"
	}
	return c.DictationLocal
}

func (c Config) DictationCacheDir() string {
	if c.DictationCache != "" {
		return c.DictationCache
	}
	return filepath.Join(c.DataDir, "cache", "dictation")
}

func (c Config) LocalSpeech() string { return cmp.Or(c.SpeechLocal, "off") }

func (c Config) SpeechCacheDir() string {
	return cmp.Or(c.SpeechCache, filepath.Join(c.DataDir, "cache", "speech"))
}

func (c Config) AddonsDirectory() string {
	if c.AddonsDir != "" {
		return c.AddonsDir
	}
	return filepath.Join(c.DataDir, "addons")
}

func (c Config) TrustedProxyPrefixes() []netip.Prefix {
	prefixes, _ := ParseTrustedProxies(c.TrustedProxies)
	return prefixes
}

func ParseTrustedProxies(list string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("trusted proxies: %q isn't a CIDR prefix", item)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil || addr.Zone() != "" {
			return nil, fmt.Errorf("trusted proxies: %q isn't an IP address", item)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func (c Config) SignInHostCheckMode() string {
	if c.SignInHostCheck == hostaddr.Refuse {
		return hostaddr.Refuse
	}
	return hostaddr.Warn
}

func (c Config) SignInHostList() hostaddr.List {
	list, _ := hostaddr.ParseList(c.SignInHosts)
	return list
}

func (c Config) Egress() (workspace, personal egress.Policy) {
	workspace, _ = egress.Parse(c.ProviderEgressWorkspace)
	personal, _ = egress.Parse(c.ProviderEgressPersonal)
	return workspace, personal
}

func setEgress(field func(*Config) *string) func(*Config, string) error {
	return setEgressUpTo(field, 0)
}

func setProviderEgress(field func(*Config) *string) func(*Config, string) error {
	return setEgressUpTo(field, egress.MaxProviderEntries)
}

func setEgressUpTo(field func(*Config) *string, limit int) func(*Config, string) error {
	return func(c *Config, v string) error {
		p, err := egress.Parse(v)
		if err != nil {
			return fmt.Errorf("egress policy: %w", err)
		}
		if limit > 0 && len(p.Entries()) > limit {
			return fmt.Errorf("egress policy: more than %d entries", limit)
		}
		if !p.RoundTrips() {
			return fmt.Errorf("egress policy: %q can't be kept as written", v)
		}
		*field(c) = p.String()
		return nil
	}
}

func setIntegrationEgress(field func(*Config) *string) func(*Config, string) error {
	return func(c *Config, v string) error {
		v = strings.TrimSpace(v)
		if v == "" {
			*field(c) = "public"
			return nil
		}
		if _, err := egress.Parse(v); err != nil {
			return fmt.Errorf("egress policy: %w", err)
		}
		*field(c) = v
		return nil
	}
}

func setBool(field func(*Config) *bool) func(*Config, string) error {
	return func(c *Config, v string) error {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("want true or false, got %q", v)
		}
		*field(c) = b
		return nil
	}
}

var sizeUnits = []struct {
	suffix string
	bytes  int64
}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}}

const MaxInstanceCount = 100_000_000

func offOrCountGet(field func(Config) int) func(Config) string {
	return func(c Config) string {
		if n := field(c); n != 0 {
			return strconv.Itoa(n)
		}
		return "off"
	}
}

func offOrCountSet(field func(*Config) *int) func(*Config, string) error {
	return func(c *Config, v string) error {
		if v == "off" {
			*field(c) = 0
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxInstanceCount {
			return fmt.Errorf("want a number from 1 to %d, or off, got %q", MaxInstanceCount, v)
		}
		*field(c) = n
		return nil
	}
}

func boundedGet(field func(Config) int, def int) func(Config) string {
	return func(c Config) string {
		if n := field(c); n != 0 {
			return strconv.Itoa(n)
		}
		return strconv.Itoa(def)
	}
}

func boundedSet(field func(*Config) *int, lo, hi int) func(*Config, string) error {
	return func(c *Config, v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < lo || n > hi {
			return fmt.Errorf("want a number from %d to %d", lo, hi)
		}
		*field(c) = n
		return nil
	}
}

func setSize(field func(*Config) *int64) func(*Config, string) error {
	return func(c *Config, v string) error {
		num, unit := v, int64(1)
		for _, u := range sizeUnits {
			if n, ok := strings.CutSuffix(v, u.suffix); ok {
				num, unit = strings.TrimSpace(n), u.bytes
				break
			}
		}
		n, err := strconv.ParseInt(num, 10, 64)
		if err != nil || n < 1 || n > math.MaxInt64/unit {
			return fmt.Errorf("want a size like 1048576 or 10MiB, got %q", v)
		}
		*field(c) = n * unit
		return nil
	}
}

func FormatSize(n int64) string { return formatSize(n) }

func formatSize(n int64) string {
	if n == 0 {
		return ""
	}
	for _, u := range sizeUnits {
		if n%u.bytes == 0 {
			return strconv.FormatInt(n/u.bytes, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

type rawFlag struct {
	value  string
	isBool bool
}

func (f *rawFlag) String() string     { return f.value }
func (f *rawFlag) Set(v string) error { f.value = v; return nil }
func (f *rawFlag) IsBoolFlag() bool   { return f.isBool }

func Load(args []string, getenv func(string) string, output io.Writer) (Config, error) {
	cfg := Default()
	if v := getenv(AgentDefaultEnv); v != "" {
		if err := setBool(func(c *Config) *bool { return &c.AgentByDefault })(&cfg, v); err != nil {
			return Config{}, fmt.Errorf("%s: %w", AgentDefaultEnv, err)
		}
		cfg.Agent = cfg.AgentByDefault
	}

	fs := flag.NewFlagSet("taskto", flag.ContinueOnError)
	fs.SetOutput(output)
	configFile := fs.String("config", "", "config file to read (env TASKTO_CONFIG)")
	fs.BoolVar(&cfg.ShowVersion, "version", false, "print the version and exit")
	flags := make([]*rawFlag, len(settings))
	for i, s := range settings {
		flags[i] = &rawFlag{value: s.get(cfg), isBool: s.isBool}
		fs.Var(flags[i], s.flag, fmt.Sprintf("%s (env %s)", s.usage, s.env))
	}
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	cfg.ConfigFile = *configFile
	if cfg.ConfigFile != "" {
		cfg.pin("config", PinnedByFlag)
	} else if cfg.ConfigFile = getenv("TASKTO_CONFIG"); cfg.ConfigFile != "" {
		cfg.pin("config", PinnedByEnv)
	}
	if cfg.ConfigFile != "" {
		if err := readFile(&cfg, cfg.ConfigFile); err != nil {
			return Config{}, err
		}
	}

	for _, s := range settings {
		if v := getenv(s.env); v != "" {
			if err := s.set(&cfg, v); err != nil {
				return Config{}, fmt.Errorf("%s: %w", s.env, err)
			}
			cfg.pin(s.flag, PinnedByEnv)
		}
	}

	for i, s := range settings {
		if given[s.flag] {
			if err := s.set(&cfg, flags[i].value); err != nil {
				return Config{}, fmt.Errorf("-%s: %w", s.flag, err)
			}
			cfg.pin(s.flag, PinnedByFlag)
		}
	}
	if err := Validate(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg *Config) ResolveCLIWorkers(defaultMode func() string) error {
	if cfg.CLIWorkers == "" && cfg.CLIWorkerSocket != "" {
		cfg.CLIWorkers, cfg.defaultCLIWorkers = "off", "off"
	}
	if cfg.CLIWorkers == "" {
		cfg.CLIWorkers = defaultMode()
		cfg.defaultCLIWorkers = cfg.CLIWorkers
		if cfg.Browser && cfg.CLIWorkers == "off" {
			return errors.New("config: -browser needs -cli-workers: with none set, CLI workers stay off on a server that could act as root, so set -cli-workers container (docs/cli-workers.md)")
		}
	}
	return Validate(cfg)
}

func SameListener(a, b string) bool {
	hostA, portA, errA := net.SplitHostPort(a)
	hostB, portB, errB := net.SplitHostPort(b)
	if errA != nil || errB != nil {
		return false
	}
	numberA, errA := net.DefaultResolver.LookupPort(context.Background(), "tcp", portA)
	numberB, errB := net.DefaultResolver.LookupPort(context.Background(), "tcp", portB)
	if errA != nil || errB != nil || numberA != numberB || numberA == 0 {
		return false
	}
	return sameHost(hostA, hostB) || anyHost(hostA) || anyHost(hostB)
}

func sameHost(a, b string) bool {
	if strings.EqualFold(a, b) {
		return true
	}
	ipA, ipB := hostIP(a), hostIP(b)
	return ipA != nil && ipA.Equal(ipB)
}

func hostIP(host string) net.IP {
	if strings.EqualFold(host, "localhost") {
		return net.IPv4(127, 0, 0, 1)
	}
	return net.ParseIP(host)
}

func anyHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "" || ip != nil && ip.IsUnspecified()
}

func Validate(cfg *Config) error {
	if cfg.Addr == "" {
		return errors.New("config: the listen address is empty")
	}
	if cfg.DataDir == "" {
		return errors.New("config: the data directory is empty")
	}
	if cfg.Terminals && (cfg.CLIWorkers != "container" || cfg.UnsafePrivilegedAgents) {
		return errors.New("config: -terminals needs -cli-workers container without the unsafe override")
	}
	if cfg.ComputerTerminals && !cfg.PairedComputers {
		return errors.New("config: -computer-terminals needs -paired-computers")
	}
	if err := validateLocalTerminals(cfg); err != nil {
		return err
	}
	if cfg.CLIWorkers == "container" && cfg.CLIWorkerSocket == "" {
		return errors.New("config: -cli-workers container needs -cli-worker-socket")
	}
	if cfg.CLIWorkers == "container" && cfg.CLIProxyListen != "" && cfg.CLIProxyURL == "" && !strings.HasPrefix(cfg.CLIProxyListen, "unix:") {
		return errors.New("config: with -cli-workers container, -cli-proxy-listen needs -cli-proxy-url, the proxy's address as the worker reaches it")
	}
	if cfg.CLIProxyURL != "" {
		u, err := url.Parse(cfg.CLIProxyURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return errors.New("config: -cli-proxy-url must be an http or https address without a path, such as http://taskto:8081")
		}
	}
	if cfg.CLIWorkers != "" && cfg.CLIWorkers != "off" && SameListener(cfg.Addr, cfg.CLIProxyListen) {
		return errors.New("config: -cli-proxy-listen is the address the server itself listens on (-addr): give the proxy a port of its own")
	}
	if cfg.CLIProxyURL != "" && cfg.CLIProxyListen == "" {
		return errors.New("config: -cli-proxy-url needs -cli-proxy-listen, where the proxy listens")
	}
	if path, ok := strings.CutPrefix(cfg.CLIProxyListen, "unix:"); ok {
		switch {
		case cfg.CLIWorkers == "local" || cfg.CLIWorkers == "local-unsafe":
			return errors.New("config: -cli-proxy-listen unix: is for -cli-workers container, whose worker relays the socket to the CLIs")
		case !filepath.IsAbs(path) || filepath.Clean(path) != path:
			return errors.New("config: -cli-proxy-listen unix: needs an absolute path, such as unix:/run/taskto-cli/proxy/proxy.sock")
		case cfg.CLIWorkers == "container" && ResolveSocketPath(cfg.CLIWorkerSocket) == ResolveSocketPath(HomeSocketBeside(path)):
			return fmt.Errorf("config: -cli-worker-socket can't be %s in the proxy socket's directory: the home connection's socket is there", HomeSocketName)
		case cfg.PairedComputers && cfg.Browser && filepath.Base(path) == HomeSocketName:
			return fmt.Errorf("config: -cli-proxy-listen unix: can't name its socket %s, the name the home connection's socket beside it has", HomeSocketName)
		case cfg.CLIProxyURL == "":
			return errors.New("config: -cli-proxy-listen unix: needs -cli-proxy-url, the worker's relay as the CLIs reach it")
		}
	}
	if cfg.SSOProviders != "" {
		if cfg.PublicURL == "" {
			return errors.New("config: -sso-providers needs -public-url, the server's external address")
		}
	}
	if cfg.PublicURL != "" {
		origin, err := ValidatePublicURL(cfg.PublicURL, cfg.InsecureCookies)
		if err != nil {
			return fmt.Errorf("config: -public-url %w", err)
		}
		cfg.PublicURL = origin
	}
	if cfg.DisablePasswordLogin && cfg.SSOProviders == "" && !cfg.SSORows {
		return errors.New("config: -disable-password-login needs -sso-providers: nobody could log in")
	}
	if err := validateSMTP(*cfg); err != nil {
		return err
	}
	if err := validateAppGallery(*cfg); err != nil {
		return err
	}
	if cfg.Agent && cfg.AgentNode == "" {
		return errors.New("config: the agent runtime's Node.js executable is empty")
	}
	return nil
}

func validateSMTP(cfg Config) error {
	hasPassword := cfg.SMTPPasswordFile != "" || cfg.SMTPPasswordSaved
	if cfg.SMTPHost == "" {
		if cfg.SMTPPort != 0 || cfg.SMTPSecurity != "" || cfg.SMTPFrom != "" || cfg.SMTPUsername != "" ||
			hasPassword || cfg.SMTPEgress != "" {
			return errors.New("config: the smtp settings need -smtp-host, the SMTP server")
		}
		return nil
	}
	if cfg.SMTPFrom == "" {
		return errors.New("config: -smtp-host needs -smtp-from, the sender of the email")
	}
	if (cfg.SMTPUsername == "") != !hasPassword {
		return errors.New("config: -smtp-username and -smtp-password-file go together")
	}
	if cfg.SMTPUsername != "" && cfg.SMTPSecurityMode() == "none" {
		return errors.New("config: -smtp-security none would send the password in clear text; use starttls or tls, or leave out -smtp-username")
	}
	return nil
}

func readFile(cfg *Config, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := parse(cfg, raw); err != nil {
		return fmt.Errorf("config %s: %w", path, err)
	}
	return nil
}

func parse(cfg *Config, raw []byte) error {
	byKey := map[string]setting{}
	for _, s := range settings {
		byKey[s.key] = s
	}
	seen := map[string]bool{}

	sc := bufio.NewScanner(bytes.NewReader(raw))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(stripComment(sc.Text()))
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("line %d: want key = value", n)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		s, known := byKey[key]
		if !known {
			return fmt.Errorf("line %d: unknown key %q", n, key)
		}
		if seen[key] {
			return fmt.Errorf("line %d: %s is set twice", n, key)
		}
		seen[key] = true

		switch {
		case s.isBool && (value == "true" || value == "false"):
		case !s.isBool && strings.HasPrefix(value, `"`):
			unquoted, err := strconv.Unquote(value)
			if err != nil {
				return fmt.Errorf("line %d: %s: bad string %s", n, key, value)
			}
			value = unquoted
		case s.isBool:
			return fmt.Errorf("line %d: %s: want true or false, got %s", n, key, value)
		default:
			return fmt.Errorf("line %d: %s: want a double-quoted string, got %s", n, key, value)
		}
		if err := s.set(cfg, value); err != nil {
			return fmt.Errorf("line %d: %s: %w", n, key, err)
		}
		cfg.pin(s.flag, PinnedByFile)
	}
	return sc.Err()
}

func stripComment(line string) string {
	inString, escaped := false, false
	for i, r := range line {
		switch {
		case escaped:
			escaped = false
		case inString && r == '\\':
			escaped = true
		case r == '"':
			inString = !inString
		case r == '#' && !inString:
			return line[:i]
		}
	}
	return line
}

func ValidatePushContact(v string) error {
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || len(v) > 256 || strings.ContainsAny(v, " \t\r\n") {
		return errors.New("must be a mailto: address or an https: URL")
	}
	switch u.Scheme {
	case "mailto":
		local, domain, ok := strings.Cut(u.Opaque, "@")
		if ok && local != "" && domain != "" && !strings.Contains(domain, "@") {
			return nil
		}
		return errors.New("a mailto: contact needs an address, mailto:you@example.org")
	case "https":
		if u.Hostname() != "" && u.User == nil {
			return nil
		}
		return errors.New("an https: contact needs a host and no credentials")
	}
	return errors.New("must be a mailto: address or an https: URL")
}

func validOriginPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	port := u.Port()
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func ValidatePublicURL(v string, insecureCookies bool) (string, error) {
	u, err := url.Parse(v)
	bad := err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || !validOriginPort(u)
	if bad {
		return "", errors.New("must be an origin such as https://taskto.example.com, without a path, query or credentials")
	}
	switch u.Scheme {
	case "https":
	case "http":
		host := u.Hostname()
		ip, _ := netip.ParseAddr(host)
		if !insecureCookies || (host != "localhost" && !ip.IsLoopback()) {
			return "", errors.New("must be https; http is accepted only for localhost with -insecure-cookies")
		}
	default:
		return "", errors.New("must be https; http is accepted only for localhost with -insecure-cookies")
	}
	return u.Scheme + "://" + u.Host, nil
}
