package main

import (
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readRepoFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestInstallKeepsSecureCookies(t *testing.T) {
	for _, name := range []string{"Dockerfile", "compose.yaml"} {
		if strings.Contains(strings.ToLower(readRepoFile(t, name)), "insecure") {
			t.Errorf("%s mentions insecure cookies", name)
		}
	}
}

func TestInstallKeepsAgentsUnprivileged(t *testing.T) {
	for _, name := range []string{"Dockerfile", "compose.yaml", "deploy/Caddyfile", "deploy/cli-workers.sh"} {
		if strings.Contains(strings.ToLower(readRepoFile(t, name)), "unsafe") {
			t.Errorf("%s mentions an unsafe development switch", name)
		}
	}
	compose := readRepoFile(t, "compose.yaml")
	i, j := strings.Index(compose, "\n  taskto:\n"), strings.Index(compose, "\n  cli-worker:\n")
	if i < 0 || j < i {
		t.Fatal("no taskto service before the cli-worker one")
	}
	service := compose[i:j]
	for _, want := range []string{"cap_drop: [ALL]", `security_opt: ["no-new-privileges:true"]`} {
		if !strings.Contains(service, want) {
			t.Errorf("the taskto service doesn't have %q", want)
		}
	}
	if strings.Contains(service, "privileged") || strings.Contains(service, "user:") {
		t.Error("the taskto service changes the image's user or privileges")
	}
}

func TestImageIsPinnedAndUnprivileged(t *testing.T) {
	dockerfile := readRepoFile(t, "Dockerfile")
	from := regexp.MustCompile(`(?m)^FROM\s+(?:--platform=\S+\s+)?(\S+)`)
	stages := from.FindAllStringSubmatch(dockerfile, -1)
	if len(stages) == 0 {
		t.Fatal("no FROM in the Dockerfile")
	}
	for _, s := range stages {
		if !regexp.MustCompile(`^[^@\s]+:[^@\s]+@sha256:[0-9a-f]{64}$`).MatchString(s[1]) {
			t.Errorf("base image %s isn't pinned by tag and digest", s[1])
		}
	}
	for _, want := range []string{"\nUSER 65532:65532\n", "TASKTO_AGENT_DEFAULT=true", "TASKTO_DATA_DIR=/data", "\nVOLUME /data\n"} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the Dockerfile doesn't have %q", strings.TrimSpace(want))
		}
	}

	for _, name := range []string{"compose.yaml", "deploy/backup-host/compose.yaml"} {
		for _, m := range regexp.MustCompile(`(?m)^\s+image:\s*(\S+)`).FindAllStringSubmatch(readRepoFile(t, name), -1) {
			ours := strings.TrimPrefix(m[1], "${TASKTO_IMAGE_PREFIX:-}")
			if built := strings.SplitN(ours, ":", 2)[0]; slices.Contains([]string{"taskto", "taskto-cli-worker", "taskto-backup", "taskto-terminal"}, built) {
				if name == "compose.yaml" && ours == m[1] {
					t.Errorf("compose.yaml: image %s can't be pointed at the published images (TASKTO_IMAGE_PREFIX)", m[1])
				}
				continue
			}
			if !strings.Contains(m[1], "@sha256:") {
				t.Errorf("%s: image %s isn't pinned by digest", name, m[1])
			}
		}
	}
}

func TestBackupsAreAppendOnly(t *testing.T) {
	compose := readRepoFile(t, "compose.yaml")
	for _, want := range []string{"target: backup", "--stdin-from-command", "-uncompressed", "RESTIC_PASSWORD_FILE", "RESTIC_REPOSITORY_FILE"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose.yaml's backup service doesn't have %q", want)
		}
	}
	i := strings.Index(compose, "\n  backup-schedule:\n")
	if i < 0 {
		t.Fatal("compose.yaml has no backup-schedule service")
	}
	schedule := compose[i:]
	if j := strings.Index(schedule[1:], "\n\n"); j > 0 {
		schedule = schedule[:j+1]
	}
	for _, want := range []string{"<<: *backup", "profiles: [backup-schedule]", "restart: unless-stopped", "entrypoint: [taskto, backup-schedule]", "<<: *backup-env", "TASKTO_BACKUP_AT:"} {
		if !strings.Contains(schedule, want) {
			t.Errorf("compose.yaml's backup-schedule service doesn't have %q", want)
		}
	}
	for _, banned := range []string{"forget", "--prune", "RESTIC_PASSWORD:", "RESTIC_REPOSITORY:"} {
		if strings.Contains(compose, banned) {
			t.Errorf("compose.yaml has %q: the server's side only adds snapshots, and its secrets are files", banned)
		}
	}

	host := readRepoFile(t, "deploy/backup-host/compose.yaml")
	if m := regexp.MustCompile(`(?m)^\s+OPTIONS:\s*(.*)$`).FindStringSubmatch(host); m == nil || !strings.HasPrefix(m[1], "--append-only --private-repos") {
		t.Errorf("the backup host's rest-server OPTIONS = %q, want --append-only --private-repos first, fixed", m)
	}
	if !strings.Contains(host, "${TASKTO_BACKUP_ADDR:?") {
		t.Error("the backup host publishes rest-server without requiring TASKTO_BACKUP_ADDR")
	}
	if !strings.Contains(host, "--keep-within=") {
		t.Error("the backup host's prune job doesn't forget by --keep-within")
	}
	for _, unsafe := range []string{"--keep-last", "--keep-hourly", "--keep-daily", "--keep-weekly", "--keep-monthly", "--keep-yearly", "--keep-tag", "--keep-within-"} {
		if strings.Contains(host, unsafe) {
			t.Errorf("the backup host's prune job uses %s, which forged snapshots can game", unsafe)
		}
	}
}

func TestBackupHostCleanupSchedule(t *testing.T) {
	service := readRepoFile(t, "deploy/backup-host/taskto-backup-prune.service")
	for _, want := range []string{
		"WorkingDirectory=/srv/taskto-backup-host",
		"ExecStart=/usr/bin/flock --exclusive --nonblock /run/lock/taskto-backup-prune.lock /usr/bin/docker compose run --rm -T prune",
		"TimeoutStartSec=infinity",
	} {
		if !strings.Contains(service, want+"\n") {
			t.Errorf("backup host cleanup service lacks %q", want)
		}
	}
	timer := parseUnit(t, readRepoFile(t, "deploy/backup-host/taskto-backup-prune.timer"))
	for section, wants := range map[string]map[string][]string{
		"Timer": {
			"OnCalendar": {"Sun *-*-* 18:00:00 UTC"},
			"Persistent": {"false"},
			"WakeSystem": {"false"},
		},
		"Install": {"WantedBy": {"timers.target"}},
	} {
		for key, want := range wants {
			if got := timer[section][key]; !slices.Equal(got, want) {
				t.Errorf("backup host cleanup timer [%s] %s = %q, want %q", section, key, got, want)
			}
		}
	}
	for _, key := range []string{"OnBootSec", "OnStartupSec", "OnActiveSec", "OnUnitActiveSec", "OnUnitInactiveSec"} {
		if got := timer["Timer"][key]; len(got) > 0 {
			t.Errorf("backup host cleanup timer has %s=%q beside its weekly OnCalendar", key, got)
		}
	}
	host := readRepoFile(t, "deploy/backup-host/compose.yaml")
	if !strings.Contains(host, `command: [forget, "--retry-lock=6h", "--keep-within=`) {
		t.Error("the backup host's prune job doesn't wait for the repository's lock")
	}
}

func parseUnit(t *testing.T, text string) map[string]map[string][]string {
	t.Helper()
	unit := map[string]map[string][]string{}
	section := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = line[1 : len(line)-1]
			if unit[section] == nil {
				unit[section] = map[string][]string{}
			}
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || section == "" {
			t.Fatalf("unit line %q is not a setting in a section", line)
		}
		unit[section][key] = append(unit[section][key], value)
	}
	return unit
}

func archiveWithoutMember(rawURL, member string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return true
	}
	return strings.HasSuffix(u.Path, ".tar.gz") && member == ""
}

func TestArchiveWithoutMemberIsSeenThroughAQueryString(t *testing.T) {
	for _, tc := range []struct {
		url, member string
		want        bool
	}{
		{"https://example.test/v1.2.3/tool.tar.gz", "", true},
		{"https://example.test/v1.2.3/tool.tar.gz?download=1", "", true},
		{"https://example.test/v1.2.3/tool.tar.gz#frag", "", true},
		{"https://example.test/v1.2.3/tool.tar.gz?download=1", "tool", false},
		{"https://example.test/v1.2.3/tool", "", false},
	} {
		if got := archiveWithoutMember(tc.url, tc.member); got != tc.want {
			t.Errorf("archiveWithoutMember(%q, %q) = %v", tc.url, tc.member, got)
		}
	}
}

func TestCLIWorkerIsPinnedAndHardened(t *testing.T) {
	type pin struct {
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
		Member string `json:"member"`
	}
	var manifest struct {
		CLIs map[string]struct {
			Version   string `json:"version"`
			Platforms map[string]struct {
				pin
				Helpers map[string]pin `json:"helpers"`
			} `json:"platforms"`
		} `json:"clis"`
	}
	if err := json.Unmarshal([]byte(readRepoFile(t, "deploy/cli-workers.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	sum := regexp.MustCompile(`^[0-9a-f]{64}$`)
	if v := manifest.CLIs["antigravity"].Version; slices.Compare(versionNumbers(v), []int{1, 5, 22}) < 0 {
		t.Errorf("antigravity %q is older than 1.5.22, which has `agy usage --json` and the personal sign-in", v)
	}
	for _, cli := range []string{"claude", "codex", "grok", "opencode", "antigravity"} {
		c, ok := manifest.CLIs[cli]
		if !ok || !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(c.Version) {
			t.Errorf("%s: no version in the manifest", cli)
			continue
		}
		for _, arch := range []string{"amd64", "arm64"} {
			p := c.Platforms[arch]
			if !strings.HasPrefix(p.URL, "https://") || !strings.Contains(p.URL, c.Version) || !sum.MatchString(p.SHA256) {
				t.Errorf("%s %s: url %q sha256 %q", cli, arch, p.URL, p.SHA256)
			}
			if archiveWithoutMember(p.URL, p.Member) {
				t.Errorf("%s %s: an archive with no member to install", cli, arch)
			}
			if cli != "codex" {
				continue
			}
			h := p.Helpers["codex-code-mode-host"]
			want := strings.Replace(p.URL, "/codex-", "/codex-code-mode-host-", 1)
			if h.URL != want || !sum.MatchString(h.SHA256) || h.Member != strings.TrimSuffix(path.Base(want), ".tar.gz") {
				t.Errorf("codex %s: the program that runs its tools is pinned as %+v, want the one of the same release, %s", arch, h, want)
			}
		}
	}
	for _, cli := range []string{"claude", "codex"} {
		name := filepath.Join("..", "..", "internal", "cliworker", "testdata", cli+"-"+manifest.CLIs[cli].Version+"-turn.jsonl")
		if _, err := os.Stat(name); err != nil {
			t.Errorf("no fixture recorded from the pinned %s: %v", cli, err)
		}
	}

	dockerfile := readRepoFile(t, "Dockerfile")
	for _, want := range []string{" AS cli-worker\n", "sh /src/cli-workers.sh install \"$TARGETARCH\"", "-perm /6000", "/usr/bin/tini"} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the Dockerfile doesn't have %q", want)
		}
	}
	for _, want := range []string{"chromium fonts-liberation x11vnc xvfb", "chmod 1777 /tmp/.X11-unix"} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the Dockerfile doesn't have %q", want)
		}
	}
	if strings.Contains(dockerfile, "google-chrome") {
		t.Error("the image installs Google Chrome, whose terms don't allow shipping it")
	}
	stages := regexp.MustCompile(`(?m)^FROM .*$`).FindAllString(dockerfile, -1)
	if last := stages[len(stages)-1]; !strings.Contains(last, "distroless") {
		t.Errorf("the last stage is %q, not the server's", last)
	}

	compose := readRepoFile(t, "compose.yaml")
	i := strings.Index(compose, "\n  cli-worker:\n")
	if i < 0 {
		t.Fatal("no cli-worker service")
	}
	service := compose[i:]
	if j := strings.Index(service[1:], "\n  caddy:"); j > 0 {
		service = service[:j]
	}
	for _, want := range []string{"cap_drop: [ALL]", "cap_add: [SETUID, SETGID, CHOWN, KILL]", `security_opt: ["no-new-privileges:true"]`, "target: cli-worker", "65532:65532"} {
		if !strings.Contains(service, want) {
			t.Errorf("the cli-worker service doesn't have %q", want)
		}
	}
	for _, never := range []string{"privileged", "/var/run/docker.sock", "- data:", "SYS_ADMIN", "seccomp", "apparmor"} {
		if strings.Contains(service, never) {
			t.Errorf("the cli-worker service has %q", never)
		}
	}
}

var ciFiles = []string{".github/workflows/ci.yml"}

func TestBackupToolVersionsAgree(t *testing.T) {
	image := regexp.MustCompile(`(?m)^FROM restic/restic:(\S+)@sha256:\S+ AS backup$`).FindStringSubmatch(readRepoFile(t, "Dockerfile"))
	if image == nil {
		t.Fatal("no restic/restic stage named backup in the Dockerfile")
	}
	version := image[1]
	for _, name := range ciFiles {
		if !strings.Contains(readRepoFile(t, name), "releases/download/v"+version+"/restic_"+version+"_linux_") {
			t.Errorf("%s doesn't download restic %s, the backup image's version", name, version)
		}
	}
	if !strings.Contains(readRepoFile(t, "deploy/backup-host/compose.yaml"), "image: restic/restic:"+version+"@sha256:") {
		t.Errorf("the backup host's prune job doesn't run restic %s, the backup image's version", version)
	}
}

func TestInstallRunbookStaysSafe(t *testing.T) {
	runbook := readRepoFile(t, "deploy/INSTALL.md")
	for _, want := range []string{"TASKTO_CLI_WORKERS=container", "TASKTO_PROVIDER_EGRESS_PERSONAL: public", "TASKTO_PROVIDER_EGRESS_WORKSPACE: public"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("deploy/INSTALL.md doesn't set %s", want)
		}
	}
	if !strings.Contains(runbook, "in **Settings → Password**, change it") {
		t.Error("deploy/INSTALL.md doesn't tell the owner to change the generated password")
	}
	for _, want := range []string{"## Step 15: backups", "## Step 17: the restore drill", "profiles=$profiles,backup-schedule",
		"backup-schedule -now", "-X DELETE",
		"RESTIC_TLS_CLIENT_CERT: /run/taskto-backup/client.pem", "$cert -X DELETE"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("deploy/INSTALL.md's backups don't have %q", want)
		}
	}
	drill := readRepoFile(t, "deploy/taskto-restore-drill.sh")
	for _, want := range []string{"dump latest /taskto.tar", "--network none", "restore -verify -require-sealed \"${removals_flag[@]}\" -"} {
		if !strings.Contains(drill, want) {
			t.Errorf("deploy/taskto-restore-drill.sh doesn't have %q", want)
		}
	}
	for _, never := range []string{"backup forget", "restic forget", "forget --", "Backups (optional)", `cat "$TASKTO_BACKUP_DIR`, "cat backup/", "cat /srv/taskto/backup/"} {
		if strings.Contains(runbook, never) {
			t.Errorf("deploy/INSTALL.md has %q", never)
		}
	}
	for _, never := range []string{"TASKTO_INSECURE_COOKIES=", "TASKTO_INSECURE_COOKIES:", "TASKTO_UNSAFE_PRIVILEGED_AGENTS=", "TASKTO_UNSAFE_PRIVILEGED_AGENTS:", "TASKTO_CLI_WORKERS=local", "-unsafe-privileged-agents", "--insecure"} {
		if strings.Contains(runbook, never) {
			t.Errorf("deploy/INSTALL.md has %q", never)
		}
	}
}

func TestCLIWorkerNetwork(t *testing.T) {
	compose := readRepoFile(t, "compose.yaml")
	i, j := strings.Index(compose, "\n  cli-worker:\n"), strings.Index(compose, "\n  caddy:\n")
	if i < 0 || j < i {
		t.Fatal("no cli-worker service before the caddy one")
	}
	worker := compose[i:j]
	for _, want := range []string{"networks: [worker]", "-proxy-socket\n      - /run/taskto-cli/proxy/proxy.sock", "dns: ["} {
		if !strings.Contains(worker, want) {
			t.Errorf("the cli-worker service doesn't have %q", want)
		}
	}
	if n := strings.Count(compose, "[worker]") + strings.Count(compose, "- worker\n"); n != 1 {
		t.Errorf("%d services on the worker's network, not just the worker", n)
	}
	for _, want := range []string{
		"TASKTO_CLI_PROXY_LISTEN: unix:/run/taskto-cli/proxy/proxy.sock",
		"TASKTO_CLI_PROXY_URL: http://127.0.0.1:8081",
		"\n  worker:\n    enable_ipv6: false\n    driver_opts:\n      com.docker.network.bridge.name: taskto-worker\n",
	} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose.yaml doesn't have %q", want)
		}
	}
	if strings.Contains(compose, "0.0.0.0:8081") || strings.Contains(compose, "taskto:8081") {
		t.Error("the proxy listens on the Compose network")
	}

	if !strings.Contains(readRepoFile(t, "deploy/worker-firewall.sh"), "\nbridge=taskto-worker\n") {
		t.Error("deploy/worker-firewall.sh isn't for compose.yaml's bridge, taskto-worker")
	}
	runbook := readRepoFile(t, "deploy/INSTALL.md")
	for _, want := range []string{`git show "${TASKTO_VERSION}:deploy/worker-firewall.sh"`, "Before=docker.service", "/usr/local/sbin/taskto-worker-firewall check", "the worker reaches the server"} {
		if !strings.Contains(runbook, want) {
			t.Errorf("deploy/INSTALL.md doesn't have %q", want)
		}
	}
	for _, name := range ciFiles {
		ci := readRepoFile(t, name)
		for _, want := range []string{"sh deploy/worker-network-test.sh", "worker-network-test: OK"} {
			if !strings.Contains(ci, want) {
				t.Errorf("%s doesn't run the worker's network test (%q)", name, want)
			}
		}
	}
}

func TestComposePassesThePairedComputersSwitchOffByDefault(t *testing.T) {
	compose := readRepoFile(t, "compose.yaml")
	i, j := strings.Index(compose, "\n  taskto:\n"), strings.Index(compose, "\n  cli-worker:\n")
	if i < 0 || j < i {
		t.Fatal("no taskto service before the cli-worker one")
	}
	const want = "      TASKTO_PAIRED_COMPUTERS: ${TASKTO_PAIRED_COMPUTERS:-}\n"
	if !strings.Contains(compose[i:j], want) {
		t.Errorf("the taskto service does not pass TASKTO_PAIRED_COMPUTERS from the .env file, off by default: %q", want)
	}
	if !strings.Contains(readRepoFile(t, "docs/install.md"), "TASKTO_PAIRED_COMPUTERS=true") {
		t.Error("docs/install.md no longer tells the operator how to turn paired computers on")
	}
}

func TestComposePassesTheComputerTerminalsSwitchOffByDefault(t *testing.T) {
	if compose := readRepoFile(t, "compose.yaml"); strings.Count(compose, "      TASKTO_COMPUTER_TERMINALS: ${TASKTO_COMPUTER_TERMINALS:-}\n") != 1 {
		t.Error("the taskto service does not pass TASKTO_COMPUTER_TERMINALS from the .env file, off by default")
	}
	if !strings.Contains(readRepoFile(t, "docs/install.md"), "TASKTO_COMPUTER_TERMINALS=true") {
		t.Error("docs/install.md doesn't tell the operator how to turn terminals on computers on")
	}
}

func TestServerHasTimeToShutDown(t *testing.T) {
	compose := readRepoFile(t, "compose.yaml")
	i, j := strings.Index(compose, "\n  taskto:\n"), strings.Index(compose, "\n  cli-worker:\n")
	if i < 0 || j < i {
		t.Fatal("no taskto service before the cli-worker one")
	}
	m := regexp.MustCompile(`(?m)^    stop_grace_period: (\S+)\s*$`).FindStringSubmatch(compose[i:j])
	if m == nil {
		t.Fatal("the taskto service has no stop_grace_period: Docker would kill it after 10 s")
	}
	grace, err := time.ParseDuration(m[1])
	if err != nil {
		t.Fatalf("stop_grace_period %q: %v", m[1], err)
	}
	if want := shutdownBudget + 15*time.Second; grace < want {
		t.Errorf("stop_grace_period is %s, less than the %s shutdown budget plus 15 s", grace, shutdownBudget)
	}
	if !strings.Contains(readRepoFile(t, "docs/install.md"), "stop_grace_period") {
		t.Error("docs/install.md doesn't explain the server's stop_grace_period")
	}
}

func versionNumbers(v string) []int {
	var out []int
	for _, part := range strings.Split(v, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		out = append(out, n)
	}
	return out
}
