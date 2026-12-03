//go:build unix

package main

import (
	"errors"
	"flag"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	brokerCompose  = "deploy/oauth-broker/compose.yaml"
	brokerCaddy    = "deploy/oauth-broker/Caddyfile"
	brokerDocument = "docs/oauth-broker.md"
)

var composeComment = regexp.MustCompile(`(?m)^[ \t]*#.*\n|[ \t]+#.*$`)

func readBrokerCompose(t *testing.T) string {
	t.Helper()
	return composeComment.ReplaceAllString(readRepoFile(t, brokerCompose), "")
}

func composeService(t *testing.T, compose, name string) string {
	t.Helper()
	services := compose[strings.Index(compose, "\nservices:\n"):]
	start := strings.Index(services, "\n  "+name+":\n")
	if start < 0 {
		t.Fatalf("no %s service", name)
	}
	rest := services[start+1:]
	if end := regexp.MustCompile(`\n(  [a-z][a-z-]*:\n|[a-z])`).FindStringIndex(rest[len(name)+4:]); end != nil {
		rest = rest[:len(name)+4+end[0]]
	}
	return rest
}

func composeServiceNames(compose string) []string {
	services := compose[strings.Index(compose, "\nservices:\n")+len("\nservices:\n"):]
	if end := regexp.MustCompile(`\n[a-z]`).FindStringIndex(services); end != nil {
		services = services[:end[0]]
	}
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^  ([a-z][a-z-]*):\s*$`).FindAllStringSubmatch(services, -1) {
		names = append(names, m[1])
	}
	return names
}

func TestBrokerComposeIsTheOneBrokerBehindCaddy(t *testing.T) {
	compose := readBrokerCompose(t)
	if names := composeServiceNames(compose); strings.Join(names, ",") != "broker,caddy" {
		t.Fatalf("services: %v", names)
	}
	for _, banned := range []string{"replicas", "scale:", "deploy:", "container_name"} {
		if strings.Contains(compose, banned) {
			t.Errorf("the broker's compose has %q: two brokers behind one origin lose each other's handoffs", banned)
		}
	}
}

func TestBrokerContainerIsHardenedAsDeployed(t *testing.T) {
	compose := readBrokerCompose(t)
	broker := composeService(t, compose, "broker")
	for _, want := range []string{
		`command: ["oauth-broker"]`, "read_only: true", "cap_drop: [ALL]", `security_opt: ["no-new-privileges:true"]`,
		"mem_limit:", "pids_limit:", "- /data:size=", `"-health"`,
		"image: ${TASKTO_IMAGE_PREFIX:-}taskto:",
	} {
		if !strings.Contains(broker, want) {
			t.Errorf("the broker service doesn't have %q", want)
		}
	}
	for _, banned := range []string{"entrypoint:", "user:", "privileged", "cap_add", "ports:", "volumes:", "volumes_from", "docker.sock", "network_mode", "pid:", "ipc:", "devices"} {
		if strings.Contains(broker, banned) {
			t.Errorf("the broker service has %q", banned)
		}
	}
	grace := regexp.MustCompile(`stop_grace_period:\s*(\d+)s`).FindStringSubmatch(broker)
	if grace == nil {
		t.Fatal("no stop_grace_period in seconds")
	}
	seconds, _ := strconv.Atoi(grace[1])
	if time.Duration(seconds)*time.Second <= brokerDrain {
		t.Errorf("stop_grace_period %ds doesn't outlast the %v drain", seconds, brokerDrain)
	}
}

func TestBrokerSecretsAreFilesForTheBrokerAlone(t *testing.T) {
	compose := readBrokerCompose(t)
	broker, caddy := composeService(t, compose, "broker"), composeService(t, compose, "caddy")
	if strings.Contains(caddy, "secrets") {
		t.Error("Caddy is given a secret")
	}
	if strings.Count(compose, "\n    secrets:\n") != 1 {
		t.Error("a service other than the broker lists secrets")
	}
	top := compose[strings.LastIndex(compose, "\nsecrets:\n"):]
	top = top[:strings.Index(top, "\nvolumes:")]
	entries := regexp.MustCompile(`(?m)^  (\w+):\n    file: (\S+)$`).FindAllStringSubmatch(top, -1)
	if len(entries) != 2 {
		t.Fatalf("the top-level secrets aren't two file secrets: %q", top)
	}
	for _, e := range entries {
		if !strings.Contains(broker, "      - "+e[1]+"\n") {
			t.Errorf("secret %s isn't given to the broker", e[1])
		}
		if strings.Contains(e[2], "..") || !strings.HasPrefix(e[2], "./secrets/") {
			t.Errorf("secret %s is read from %s", e[1], e[2])
		}
		if !strings.Contains(broker, "/run/secrets/"+e[1]+"\n") {
			t.Errorf("the broker isn't told the path of %s", e[1])
		}
	}
	for _, line := range strings.Split(broker, "\n") {
		m := regexp.MustCompile(`^\s+(TASKTO_[A-Z_]+):\s*(.*)$`).FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		if regexp.MustCompile(`SECRET|KEY|TOKEN|PASSWORD|CLIENT_ID`).MatchString(name) && !strings.HasSuffix(name, "_FILE") {
			t.Errorf("%s carries a credential in the environment", name)
		}
		if strings.HasSuffix(name, "_FILE") && !strings.HasPrefix(m[2], "/run/secrets/") {
			t.Errorf("%s isn't a path under /run/secrets", name)
		}
	}
	if !strings.Contains(readRepoFile(t, ".gitignore"), "deploy/oauth-broker/secrets") {
		t.Error("the secrets directory isn't git-ignored")
	}
}

func TestBrokerTrustsOnlyCaddysFixedAddress(t *testing.T) {
	compose := readBrokerCompose(t)
	trusted := regexp.MustCompile(`TASKTO_OAUTH_BROKER_TRUSTED_PROXIES:\s*(\S+)`).FindStringSubmatch(composeService(t, compose, "broker"))
	fixed := regexp.MustCompile(`ipv4_address:\s*(\S+)`).FindStringSubmatch(composeService(t, compose, "caddy"))
	subnet := regexp.MustCompile(`subnet:\s*(\S+)`).FindStringSubmatch(compose)
	pool := regexp.MustCompile(`ip_range:\s*(\S+)`).FindStringSubmatch(compose)
	if trusted == nil || fixed == nil || subnet == nil || pool == nil {
		t.Fatal("trusted proxy, Caddy's address, subnet or pool missing")
	}
	if trusted[1] != fixed[1] {
		t.Errorf("the broker trusts %s, Caddy is at %s", trusted[1], fixed[1])
	}
	addr := netip.MustParseAddr(fixed[1])
	if !netip.MustParsePrefix(subnet[1]).Contains(addr) || netip.MustParsePrefix(pool[1]).Contains(addr) {
		t.Errorf("Caddy's address must be in the subnet and outside the pool other containers draw from")
	}
	if strings.Contains(trusted[1], "/") || strings.Contains(trusted[1], ",") {
		t.Errorf("the trusted proxy isn't one address: %s", trusted[1])
	}
}

func TestBrokerCaddyKeepsRequestsOutOfItsLogsAndOverwritesForwardedHeaders(t *testing.T) {
	caddy := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(readRepoFile(t, brokerCaddy), "")
	for _, banned := range []string{"trusted_proxies", "trusted_proxies_strict", "client_ip_headers"} {
		if strings.Contains(caddy, banned) {
			t.Errorf("the Caddyfile has %s: Caddy would pass a client's X-Forwarded-For on", banned)
		}
	}
	global := caddy[:strings.Index(caddy, "{$TASKTO_BROKER_DOMAIN}")]
	exclude := regexp.MustCompile(`exclude\s+([^\n]+)`).FindStringSubmatch(global)
	if exclude == nil {
		t.Fatal("no log exclusion in the global options")
	}
	for _, logger := range []string{"http.log.error", "http.log.access", "http.handlers.reverse_proxy"} {
		if !strings.Contains(exclude[1], logger) {
			t.Errorf("Caddy's %s entries aren't excluded: a request's address, with the code and state, could be logged", logger)
		}
	}
	site := caddy[strings.Index(caddy, "{$TASKTO_BROKER_DOMAIN}"):]
	for _, banned := range []string{"\n\tlog", "log {", "log_name"} {
		if strings.Contains(site, banned) {
			t.Errorf("the site block turns logging on (%q)", banned)
		}
	}
	compose := readBrokerCompose(t)
	port := regexp.MustCompile(`TASKTO_OAUTH_BROKER_LISTEN:\s*0\.0\.0\.0:(\d+)`).FindStringSubmatch(compose)
	if port == nil || !strings.Contains(site, "reverse_proxy broker:"+port[1]+"\n") {
		t.Errorf("Caddy doesn't proxy to the broker's listen port")
	}
}

func TestBrokerDocumentNamesEveryFlagAndSetting(t *testing.T) {
	doc := readRepoFile(t, brokerDocument)
	var help syncBuffer
	_, err := parseOAuthBroker([]string{"-h"}, func(string) string { return "" }, &help)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	flags := regexp.MustCompile(`(?m)^\s+-([a-z-]+)`).FindAllStringSubmatch(help.String(), -1)
	if len(flags) < 8 {
		t.Fatalf("flags: %q", help.String())
	}
	for _, f := range flags {
		if !strings.Contains(doc, "`-"+f[1]+"`") {
			t.Errorf("%s doesn't document -%s", brokerDocument, f[1])
		}
		if f[1] == "health" {
			continue
		}
		env := "TASKTO_OAUTH_BROKER_" + strings.ToUpper(strings.ReplaceAll(f[1], "-", "_"))
		if !strings.Contains(help.String(), env) || !strings.Contains(doc, env) {
			t.Errorf("-%s: its variable %s isn't in the help or %s", f[1], env, brokerDocument)
		}
	}
	for _, claim := range []string{"X-Forwarded-For", "0400", "65532", "one broker", "restart"} {
		if !strings.Contains(doc, claim) {
			t.Errorf("%s doesn't say %q", brokerDocument, claim)
		}
	}
}
