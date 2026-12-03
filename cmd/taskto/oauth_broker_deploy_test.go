//go:build unix

package main

import (
	"errors"
	"flag"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	brokerCompose  = "deploy/oauth-broker/compose.yaml"
	brokerCaddy    = "deploy/oauth-broker/Caddyfile"
	brokerDocument = "docs/oauth-broker.md"
)

type composeProject struct {
	Name     string                    `yaml:"name"`
	Services map[string]composeService `yaml:"services"`
	Networks map[string]composeNetwork `yaml:"networks"`
	Secrets  map[string]composeSecret  `yaml:"secrets"`
	Volumes  map[string]any            `yaml:"volumes"`
}

type composeService struct {
	Build           any                       `yaml:"build"`
	Image           string                    `yaml:"image"`
	Restart         string                    `yaml:"restart"`
	StopGracePeriod string                    `yaml:"stop_grace_period"`
	Command         []string                  `yaml:"command"`
	Environment     map[string]string         `yaml:"environment"`
	Secrets         []string                  `yaml:"secrets"`
	ReadOnly        bool                      `yaml:"read_only"`
	Tmpfs           []string                  `yaml:"tmpfs"`
	CapDrop         []string                  `yaml:"cap_drop"`
	SecurityOpt     []string                  `yaml:"security_opt"`
	MemLimit        string                    `yaml:"mem_limit"`
	PidsLimit       int                       `yaml:"pids_limit"`
	Healthcheck     *composeHealthcheck       `yaml:"healthcheck"`
	DependsOn       any                       `yaml:"depends_on"`
	Ports           []string                  `yaml:"ports"`
	Volumes         []string                  `yaml:"volumes"`
	Networks        map[string]composeAddress `yaml:"networks"`
}

type composeHealthcheck struct {
	Test        []string `yaml:"test"`
	Disable     bool     `yaml:"disable"`
	Interval    string   `yaml:"interval"`
	Timeout     string   `yaml:"timeout"`
	Retries     int      `yaml:"retries"`
	StartPeriod string   `yaml:"start_period"`
}

type composeAddress struct {
	IPv4 string `yaml:"ipv4_address"`
}

type composeNetwork struct {
	IPAM struct {
		Config []struct {
			Subnet  string `yaml:"subnet"`
			IPRange string `yaml:"ip_range"`
		} `yaml:"config"`
	} `yaml:"ipam"`
}

type composeSecret struct {
	File string `yaml:"file"`
}

func syntaxComposeIgnoresOrChanges(n *yaml.Node) string {
	switch {
	case n.Anchor != "":
		return "an anchor"
	case n.Kind == yaml.AliasNode:
		return "an alias"
	case n.Style&yaml.TaggedStyle != 0:
		return "the tag " + n.Tag
	case n.Kind == yaml.ScalarNode && n.Tag == "!!merge":
		return "a merge key"
	}
	for _, child := range n.Content {
		if found := syntaxComposeIgnoresOrChanges(child); found != "" {
			return found
		}
	}
	return ""
}

func readBrokerCompose(t *testing.T) composeProject {
	t.Helper()
	text := readRepoFile(t, brokerCompose)
	nodes := yaml.NewDecoder(strings.NewReader(text))
	documents := 0
	for {
		var root yaml.Node
		err := nodes.Decode(&root)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%s isn't YAML: %v", brokerCompose, err)
		}
		documents++
		if found := syntaxComposeIgnoresOrChanges(&root); found != "" {
			t.Fatalf("%s uses %s, which this test doesn't interpret as Compose does", brokerCompose, found)
		}
	}
	if documents != 1 {
		t.Fatalf("%s has %d YAML documents; this test reads one", brokerCompose, documents)
	}
	dec := yaml.NewDecoder(strings.NewReader(text))
	dec.KnownFields(true)
	var project composeProject
	if err := dec.Decode(&project); err != nil {
		t.Fatalf("%s isn't a project made only of settings this test checks: %v", brokerCompose, err)
	}
	return project
}

func TestBrokerComposeIsTheOneBrokerBehindCaddy(t *testing.T) {
	project := readBrokerCompose(t)
	var names []string
	for name := range project.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "broker,caddy" {
		t.Fatalf("services: %v", names)
	}
}

func TestBrokerContainerIsHardenedAsDeployed(t *testing.T) {
	broker := readBrokerCompose(t).Services["broker"]
	if !strings.HasPrefix(broker.Image, "${TASKTO_IMAGE_PREFIX:-}taskto-oauth-broker:") {
		t.Errorf("image %q isn't the broker's published image (and can't be pointed at the published images)", broker.Image)
	}
	if len(broker.Command) != 0 {
		t.Errorf("command %v: the broker's image already runs `taskto oauth-broker`", broker.Command)
	}
	if build, ok := broker.Build.(map[string]any); !ok || build["target"] != "oauth-broker" {
		t.Errorf("a local build doesn't make the broker's image: %v", broker.Build)
	}
	if !broker.ReadOnly {
		t.Error("the filesystem isn't read-only")
	}
	if strings.Join(broker.CapDrop, ",") != "ALL" {
		t.Errorf("cap_drop %v", broker.CapDrop)
	}
	if strings.Join(broker.SecurityOpt, ",") != "no-new-privileges:true" {
		t.Errorf("security_opt %v", broker.SecurityOpt)
	}
	if !regexp.MustCompile(`^[1-9][0-9]*[bkmg]?$`).MatchString(broker.MemLimit) || broker.PidsLimit <= 0 {
		t.Errorf("no memory or process limit: %q %d", broker.MemLimit, broker.PidsLimit)
	}
	if len(broker.Ports) != 0 || len(broker.Volumes) != 0 {
		t.Errorf("the broker publishes ports or mounts volumes: %v %v", broker.Ports, broker.Volumes)
	}
	check := broker.Healthcheck
	if check == nil || check.Disable || !slices.Equal(check.Test, []string{"CMD", "/app/bin/taskto", "oauth-broker", "-health"}) {
		t.Errorf("the health check isn't the broker's -health: %+v", check)
	}
	grace, err := time.ParseDuration(broker.StopGracePeriod)
	if err != nil || grace <= brokerDrain {
		t.Errorf("stop_grace_period %q doesn't outlast the %v drain", broker.StopGracePeriod, brokerDrain)
	}
}

func startupPathVariable(secretName string) string {
	return "TASKTO_OAUTH_BROKER_" + strings.ToUpper(secretName) + "_FILE"
}

func TestBrokerSecretsAreFilesForTheBrokerAlone(t *testing.T) {
	project := readBrokerCompose(t)
	broker, caddy := project.Services["broker"], project.Services["caddy"]
	if len(caddy.Secrets) != 0 {
		t.Error("Caddy is given a secret")
	}
	if len(project.Secrets) != 3 {
		t.Fatalf("the top-level secrets aren't three: %v", project.Secrets)
	}
	for name, secret := range project.Secrets {
		if !slices.Contains(broker.Secrets, name) {
			t.Errorf("secret %s isn't given to the broker", name)
		}
		if strings.Contains(secret.File, "..") || !strings.HasPrefix(secret.File, "./secrets/") {
			t.Errorf("secret %s is read from %q", name, secret.File)
		}
		variable := startupPathVariable(name)
		if name != "google_client_id" && name != "google_client_secret" && name != "instance_tokens" || broker.Environment[variable] != "/run/secrets/"+name {
			t.Errorf("the broker isn't told the path of %s in %s", name, variable)
		}
	}
	if len(broker.Secrets) != len(project.Secrets) {
		t.Errorf("the broker lists secrets %v", broker.Secrets)
	}
	for variable, value := range broker.Environment {
		if regexp.MustCompile(`SECRET|KEY|TOKEN|PASSWORD|CLIENT_ID`).MatchString(variable) && !strings.HasSuffix(variable, "_FILE") {
			t.Errorf("%s carries a credential in the environment", variable)
		}
		if strings.HasSuffix(variable, "_FILE") && !strings.HasPrefix(value, "/run/secrets/") {
			t.Errorf("%s isn't a path under /run/secrets", variable)
		}
	}
	if !strings.Contains(readRepoFile(t, ".gitignore"), "deploy/oauth-broker/secrets") {
		t.Error("the secrets directory isn't git-ignored")
	}
}

func TestBrokerTrustsOnlyCaddysFixedAddress(t *testing.T) {
	project := readBrokerCompose(t)
	trusted := project.Services["broker"].Environment["TASKTO_OAUTH_BROKER_TRUSTED_PROXIES"]
	fixed := project.Services["caddy"].Networks["default"].IPv4
	config := project.Networks["default"].IPAM.Config
	if trusted == "" || fixed == "" || len(config) != 1 || config[0].Subnet == "" || config[0].IPRange == "" {
		t.Fatal("trusted proxy, Caddy's address, subnet or pool missing")
	}
	if trusted != fixed {
		t.Errorf("the broker trusts %s, Caddy is at %s", trusted, fixed)
	}
	addr := netip.MustParseAddr(fixed)
	if !netip.MustParsePrefix(config[0].Subnet).Contains(addr) || netip.MustParsePrefix(config[0].IPRange).Contains(addr) {
		t.Errorf("Caddy's address must be in the subnet and outside the pool other containers draw from")
	}
	if strings.Contains(trusted, "/") || strings.Contains(trusted, ",") {
		t.Errorf("the trusted proxy isn't one address: %s", trusted)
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
	port := regexp.MustCompile(`^0\.0\.0\.0:(\d+)$`).FindStringSubmatch(readBrokerCompose(t).Services["broker"].Environment["TASKTO_OAUTH_BROKER_LISTEN"])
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

func dockerfileStage(t *testing.T, name string) string {
	t.Helper()
	dockerfile := readRepoFile(t, "Dockerfile")
	start := regexp.MustCompile(`(?m)^FROM .* AS ` + regexp.QuoteMeta(name) + `$`).FindStringIndex(dockerfile)
	if start == nil {
		t.Fatalf("the Dockerfile has no stage %s", name)
	}
	rest := dockerfile[start[1]:]
	if next := regexp.MustCompile(`(?m)^FROM `).FindStringIndex(rest); next != nil {
		rest = rest[:next[0]]
	}
	return dockerfile[start[0]:start[1]] + rest
}

func TestBrokerImageIsSlimStaticAndDeclaresNoVolume(t *testing.T) {
	image := dockerfileStage(t, "oauth-broker")
	if !regexp.MustCompile(`(?m)^FROM gcr\.io/distroless/static-debian13:nonroot@sha256:[0-9a-f]{64} AS oauth-broker$`).MatchString(image) {
		t.Errorf("the broker's image isn't on the pinned static distroless base:\n%s", image)
	}
	for _, want := range []string{"\nUSER 65532:65532\n", "\nENTRYPOINT [\"/app/bin/taskto\", \"oauth-broker\"]\n", "\nCOPY --from=go-broker /out/taskto /app/bin/taskto\n"} {
		if !strings.Contains(image, want) {
			t.Errorf("the broker's image doesn't have %q", strings.TrimSpace(want))
		}
	}
	for _, banned := range []string{"VOLUME", "--from=js", "node", "agent", "EXPOSE", "ENV "} {
		if strings.Contains(image, banned) {
			t.Errorf("the broker's image has %q", banned)
		}
	}
	build := dockerfileStage(t, "go-broker")
	if !strings.Contains(build, "-tags nospeechlib") || strings.Contains(build, "--from=js") || strings.Contains(build, "internal/webui/dist") {
		t.Errorf("the broker's binary isn't built without the web app and the speech loader:\n%s", build)
	}
	compose := readBrokerCompose(t).Services["broker"]
	if compose.Healthcheck == nil || len(compose.Healthcheck.Test) < 2 || compose.Healthcheck.Test[1] != "/app/bin/taskto" {
		t.Errorf("the health check doesn't run the binary where the image puts it: %+v", compose.Healthcheck)
	}
	if !strings.Contains(readRepoFile(t, ".github/scripts/images.sh"), "taskto-oauth-broker:oauth-broker") {
		t.Error("images.sh doesn't build and publish the broker's image")
	}
}

func TestBrokerCountersStayOnAPortCaddyNeverReaches(t *testing.T) {
	project := readBrokerCompose(t)
	environment := project.Services["broker"].Environment
	main := regexp.MustCompile(`^0\.0\.0\.0:(\d+)$`).FindStringSubmatch(environment["TASKTO_OAUTH_BROKER_LISTEN"])
	metrics := regexp.MustCompile(`^0\.0\.0\.0:(\d+)$`).FindStringSubmatch(environment["TASKTO_OAUTH_BROKER_METRICS_LISTEN"])
	if main == nil || metrics == nil || main[1] == metrics[1] {
		t.Fatalf("listen %q, metrics %q", environment["TASKTO_OAUTH_BROKER_LISTEN"], environment["TASKTO_OAUTH_BROKER_METRICS_LISTEN"])
	}
	caddy := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(readRepoFile(t, brokerCaddy), "")
	if strings.Contains(caddy, metrics[1]) || len(regexp.MustCompile(`(?m)^\s*reverse_proxy\s`).FindAllString(caddy, -1)) != 1 {
		t.Error("Caddy can reach the counters' port")
	}
	for name, service := range project.Services {
		for _, port := range service.Ports {
			if strings.Contains(port, metrics[1]) {
				t.Errorf("%s publishes the counters' port: %s", name, port)
			}
		}
	}
}
