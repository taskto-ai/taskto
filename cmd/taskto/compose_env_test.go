package main

import (
	"io"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"taskto.ai/taskto/internal/config"
)

var composeVariable = regexp.MustCompile(`\$\{([A-Z0-9_]+)(:?-)?([^}]*)\}`)

func renderedComposeEnvironment(t *testing.T, vars map[string]string) func(string) string {
	t.Helper()
	var compose struct {
		Services map[string]struct {
			Environment map[string]string `yaml:"environment"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal([]byte(readRepoFile(t, "compose.yaml")), &compose); err != nil {
		t.Fatal(err)
	}
	rendered := map[string]string{}
	for name, value := range compose.Services["taskto"].Environment {
		rendered[name] = composeVariable.ReplaceAllStringFunc(value, func(m string) string {
			parts := composeVariable.FindStringSubmatch(m)
			if v, ok := vars[parts[1]]; ok && (v != "" || parts[2] != ":-") {
				return v
			}
			return parts[3]
		})
	}
	return func(name string) string { return rendered[name] }
}

func TestTheRenderedComposeEnvironmentsLoadAndResolveInEveryMode(t *testing.T) {
	type want struct {
		mode, listen, url string
		browser           bool
	}
	const socket = "unix:/run/taskto-cli/proxy/proxy.sock"
	for name, tc := range map[string]struct {
		vars    map[string]string
		defMode string
		want    want
		err     string
	}{
		"the default install":                                {nil, "local", want{mode: "off", listen: socket, url: "http://127.0.0.1:8081"}, ""},
		"the default install where the server could be root": {nil, "off", want{mode: "off", listen: socket, url: "http://127.0.0.1:8081"}, ""},
		"the CLI workers left to Server admin":               {map[string]string{"TASKTO_CLI_WORKERS": ""}, "local-unsafe", want{mode: "off", listen: socket, url: "http://127.0.0.1:8081"}, ""},
		"the CLI profile":                                    {map[string]string{"TASKTO_CLI_WORKERS": "container"}, "off", want{mode: "container", listen: socket, url: "http://127.0.0.1:8081"}, ""},
		"the CLI profile with the browser":                   {map[string]string{"TASKTO_CLI_WORKERS": "container", "TASKTO_BROWSER": "true"}, "off", want{mode: "container", listen: socket, url: "http://127.0.0.1:8081", browser: true}, ""},
		"the CLI profile with the browser and computers":     {map[string]string{"TASKTO_CLI_WORKERS": "container", "TASKTO_BROWSER": "true", "TASKTO_PAIRED_COMPUTERS": "true"}, "off", want{mode: "container", listen: socket, url: "http://127.0.0.1:8081", browser: true}, ""},
		"the browser with the workers off":                   {map[string]string{"TASKTO_BROWSER": "true"}, "local", want{mode: "off", listen: socket, url: "http://127.0.0.1:8081", browser: true}, ""},
		"an operator's local mode":                           {map[string]string{"TASKTO_CLI_WORKERS": "local"}, "off", want{}, "is for -cli-workers container"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.Load(nil, renderedComposeEnvironment(t, tc.vars), io.Discard)
			if err == nil {
				err = cfg.ResolveCLIWorkers(func() string { return tc.defMode })
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := want{cfg.CLIWorkers, cfg.CLIProxyListen, cfg.CLIProxyURL, cfg.Browser}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestInstallCIStartsBothComposeConfigurationsOnCleanVolumes(t *testing.T) {
	for _, name := range ciFiles {
		ci := readRepoFile(t, name)
		for _, want := range []string{"sh deploy/install-start-test.sh", "install-start-test: OK"} {
			if !strings.Contains(ci, want) {
				t.Errorf("%s doesn't run the install's start test (%q)", name, want)
			}
		}
	}
	script := readRepoFile(t, "deploy/install-start-test.sh")
	for _, want := range []string{
		`scenario "the default install" "$id-default"`,
		`scenario "the CLI profile" "$id-cli" --profile cli`,
		"export TASKTO_CLI_WORKERS=container",
		"docker compose -p $project",
		"down -v --remove-orphans",
		"GET /healthz",
		"the default install makes no CLI worker",
		"docker run -d --privileged",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("deploy/install-start-test.sh doesn't have %q", want)
		}
	}
	for _, never := range []string{"docker kill", "docker stop", "docker rm $(", "pkill", "killall"} {
		if strings.Contains(script, never) {
			t.Errorf("deploy/install-start-test.sh has %q", never)
		}
	}
}
