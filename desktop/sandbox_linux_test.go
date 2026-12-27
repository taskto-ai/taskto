//go:build linux && gtk3

package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTheWindowNeedsAWorkingSandbox(t *testing.T) {
	for name, c := range map[string]struct {
		programs map[string]string
		want     error
	}{
		"both work":                   {map[string]string{"bwrap": "exit 0", "xdg-dbus-proxy": "exit 0"}, nil},
		"bubblewrap is refused":       {map[string]string{"bwrap": "exit 1", "xdg-dbus-proxy": "exit 0"}, errSandbox},
		"bubblewrap is not installed": {map[string]string{"xdg-dbus-proxy": "exit 0"}, errSandbox},
		"the proxy is not installed":  {map[string]string{"bwrap": "exit 0"}, errSandbox},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for program, body := range c.programs {
				if err := os.WriteFile(filepath.Join(dir, program), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			if err := sandboxStarts(); !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if c.want == nil {
				return
			}
			if err := hostWindow(windowPolicy{"https://a.example"}, dir, frameControl{}); !errors.Is(err, errSandbox) {
				t.Fatalf("the window went on without a sandbox: %v", err)
			}
		})
	}
}

func TestTheEnvironmentCannotSwitchTheSandboxOff(t *testing.T) {
	t.Setenv(sandboxOffSwitch, "1")
	t.Setenv("PATH", t.TempDir())
	_ = sandboxStarts()
	if value, set := os.LookupEnv(sandboxOffSwitch); set {
		t.Fatalf("WebKit would still read %q", value)
	}
}
