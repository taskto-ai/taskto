package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/config"
)

type namedBrowsers struct {
	browser.Browsers
	named  []cliowner.Account
	refuse []error
}

func (n *namedBrowsers) Forget(_ context.Context, a cliowner.Account) error {
	n.named = append(n.named, a)
	if len(n.refuse) > 0 {
		err := n.refuse[0]
		n.refuse = n.refuse[1:]
		return err
	}
	return nil
}

func TestABrowserPurgeCarriesTheServersBoot(t *testing.T) {
	cli := cliaccounts.New(nil, cliaccounts.Container, nil)
	t.Cleanup(cli.Close)
	b := &namedBrowsers{}
	identity := strings.Repeat("ab", 16)
	if err := (purgeBrowsers{b: b, cli: cli}).Forget(cliowner.With(context.Background(), identity), 7); err != nil {
		t.Fatal(err)
	}
	if len(b.named) != 1 || b.named[0] != (cliowner.Account{User: 7, Identity: identity, Boot: cli.Boot()}) || cli.Boot() == "" {
		t.Errorf("the purge named %+v, want user 7, the step's identity and the boot %q", b.named, cli.Boot())
	}
}

func TestABrowserPurgeWorksWithCLIWorkersOff(t *testing.T) {
	cli := cliaccounts.New(nil, cliaccounts.Off, nil)
	t.Cleanup(cli.Close)
	cfg := config.Config{Browser: true, DataDir: t.TempDir()}
	_, purge, stop := startBrowsers(cfg, cli, nil)
	t.Cleanup(stop)
	identity := strings.Repeat("cd", 16)
	if err := purge.Forget(cliowner.With(context.Background(), identity), 7); err != nil {
		t.Fatalf("purging a user's browser files with the CLI workers off: %v", err)
	}
}

type askedComputers struct{ asked int }

func (a *askedComputers) BrowserLocation(context.Context, int64) (browser.Location, error) {
	return browser.Location{}, nil
}
func (a *askedComputers) CheckBrowserComputer(context.Context, int64, int64) error { return nil }
func (a *askedComputers) ChooseBrowserComputer(context.Context, *sql.Tx, int64, int64) error {
	return nil
}
func (a *askedComputers) ChooseBrowserServer(context.Context, int64) error { return nil }
func (a *askedComputers) BrowserNode(context.Context, int64, int64) (browser.Computer, bool, error) {
	a.asked++
	return browser.Computer{ID: 3, Name: "desk"}, true, nil
}
func (a *askedComputers) BrowserRemote(context.Context, int64, int64, int64) (browser.Browsers, error) {
	return nil, nil
}

var _ agentbrowser.Computers = (*askedComputers)(nil)

func TestTheBrowserServiceHasTheComputersWhenStartBrowsersReturnsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		computers agentbrowser.Computers
		asked     int
	}{
		"computers on":  {computers: &askedComputers{}, asked: 1},
		"computers off": {asked: 0},
	} {
		t.Run(name, func(t *testing.T) {
			cli := cliaccounts.New(nil, cliaccounts.Off, nil)
			t.Cleanup(cli.Close)
			svc, _, stop := startBrowsers(config.Config{DataDir: t.TempDir()}, cli, tc.computers)
			t.Cleanup(stop)
			_, err := svc.Call(context.Background(), 1, 1, 1, "browser_tabs", json.RawMessage(`{}`))
			if err == nil {
				t.Fatal("a tool call with no browser succeeded")
			}
			if got, _ := tc.computers.(*askedComputers); got != nil && got.asked != tc.asked {
				t.Errorf("the service asked the computers %d times, want %d", got.asked, tc.asked)
			}
		})
	}
}
