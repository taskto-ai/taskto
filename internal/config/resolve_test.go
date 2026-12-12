package config

import (
	"io"
	"strings"
	"testing"
)

func TestResolvingTheWorkerModeBeforeTheChecksThatDependOnIt(t *testing.T) {
	container := []string{"-cli-workers", "container", "-cli-worker-socket", "/run/taskto-cli/worker.sock"}
	unixProxy := []string{"-cli-proxy-listen", "unix:/run/taskto-cli/proxy/proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"}
	join := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for name, tc := range map[string]struct {
		args    []string
		defMode string
		want    string
	}{
		"nothing set, default local":                  {nil, "local", ""},
		"nothing set, default off":                    {nil, "off", ""},
		"browser, unset, default local":               {[]string{"-browser"}, "local", ""},
		"browser, unset, default off":                 {[]string{"-browser"}, "off", "-browser needs -cli-workers"},
		"browser, explicit off":                       {[]string{"-browser", "-cli-workers", "off"}, "local", ""},
		"browser, explicit local":                     {[]string{"-browser", "-cli-workers", "local"}, "off", ""},
		"browser, explicit local-unsafe":              {[]string{"-browser", "-cli-workers", "local-unsafe"}, "off", ""},
		"browser, container":                          {join([]string{"-browser"}, container), "off", ""},
		"no browser, explicit off":                    {[]string{"-cli-workers", "off"}, "local", ""},
		"no browser, explicit local":                  {[]string{"-cli-workers", "local"}, "off", ""},
		"no browser, container":                       {container, "off", ""},
		"unix proxy, container":                       {join(container, unixProxy), "off", ""},
		"unix proxy, container and browser":           {join(container, unixProxy, []string{"-browser"}), "off", ""},
		"unix proxy, explicit off":                    {join([]string{"-cli-workers", "off"}, unixProxy), "local", ""},
		"unix proxy, explicit off and browser":        {join([]string{"-cli-workers", "off", "-browser"}, unixProxy), "local", ""},
		"unix proxy, unset, default off":              {unixProxy, "off", ""},
		"unix proxy, unset, default local":            {unixProxy, "local", "is for -cli-workers container"},
		"unix proxy, explicit local":                  {join([]string{"-cli-workers", "local"}, unixProxy), "off", "is for -cli-workers container"},
		"unix proxy, explicit local-unsafe":           {join([]string{"-cli-workers", "local-unsafe"}, unixProxy), "off", "is for -cli-workers container"},
		"unix proxy without a URL, off":               {[]string{"-cli-workers", "off", "-cli-proxy-listen", "unix:/run/taskto-cli/proxy/proxy.sock"}, "local", "needs -cli-proxy-url"},
		"unix proxy with a relative path, off":        {[]string{"-cli-workers", "off", "-cli-proxy-listen", "unix:proxy.sock", "-cli-proxy-url", "http://127.0.0.1:8081"}, "local", "absolute path"},
		"container without a socket":                  {[]string{"-cli-workers", "container"}, "off", "needs -cli-worker-socket"},
		"container, the worker's socket is home.sock": {join([]string{"-cli-workers", "container", "-cli-worker-socket", "/run/taskto-cli/proxy/home.sock"}, unixProxy), "off", "home connection's socket"},
		"off, the worker's socket is home.sock":       {join([]string{"-cli-workers", "off", "-cli-worker-socket", "/run/taskto-cli/proxy/home.sock"}, unixProxy), "local", ""},
		"paired computers and browser name home.sock": {join([]string{"-cli-workers", "off", "-browser", "-paired-computers", "-cli-proxy-listen", "unix:/run/taskto-cli/proxy/home.sock", "-cli-proxy-url", "http://127.0.0.1:8081"}), "local", "can't name its socket"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(tc.args, env(nil), io.Discard)
			if err == nil {
				err = cfg.ResolveCLIWorkers(func() string { return tc.defMode })
			}
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if err == nil {
				want := tc.defMode
				for i, a := range tc.args {
					if a == "-cli-workers" {
						want = tc.args[i+1]
					}
				}
				if cfg.CLIWorkers != want {
					t.Fatalf("mode = %q, want %q", cfg.CLIWorkers, want)
				}
			}
		})
	}
}

func TestResolvingTheWorkerModeAsksTheDefaultOnlyWhenNoneIsSet(t *testing.T) {
	for _, mode := range []string{"off", "local", "local-unsafe"} {
		cfg, err := Load([]string{"-cli-workers", mode}, env(nil), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.ResolveCLIWorkers(func() string { t.Fatalf("the default was asked with %s set", mode); return "" }); err != nil {
			t.Fatal(err)
		}
	}
}
