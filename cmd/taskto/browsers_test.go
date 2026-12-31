package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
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
	_, purge, stop := startBrowsers(cfg, cli, nil, nil, nil)
	t.Cleanup(stop)
	identity := strings.Repeat("cd", 16)
	if err := purge.Forget(cliowner.With(context.Background(), identity), 7); err != nil {
		t.Fatalf("purging a user's browser files with the CLI workers off: %v", err)
	}
}

func TestASavedRouteKeepsTheBrowserFromStartingDirectWhateverTheOperatorsSwitches(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) SELECT id,cli_identity,randomblob(32),'laptop','linux','1','','amber',0,1 FROM users WHERE id=1`,
		`INSERT INTO browser_routes(user_id,node_id,set_at) VALUES (1,1,1)`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	cli := cliaccounts.New(sqlDB, cliaccounts.Container, nil)
	t.Cleanup(cli.Close)
	cfg := config.Config{Browser: true, DataDir: t.TempDir(), CLIWorkerSocket: filepath.Join(t.TempDir(), "none.sock")}
	svc, _, stop := startBrowsers(cfg, cli, sqlDB, nil, nil)
	t.Cleanup(stop)
	svc.Routes(http.NewServeMux(), auth.New(sqlDB, auth.Options{}))
	open := json.RawMessage(`{"url":"https://example.com"}`)
	_, err = svc.Call(ctx, 1, 1, 1, "browser_open", open)
	var refused *agenttools.Refusal
	if !errors.As(err, &refused) || refused.Code != apierr.CodeBrowserRouteUnavailable {
		t.Fatalf("a person with a saved route: %v", err)
	}
	_, err = svc.Call(ctx, 1, 2, 1, "browser_open", open)
	if !errors.As(err, &refused) || refused.Code != apierr.CodeCLIWorkerNotReady {
		t.Fatalf("a person with no route reaches the worker, which is down here: %v", err)
	}
}

func routedFixture(t *testing.T) (*sql.DB, *nodes.Service) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'A', 'x'), (2, 'b@example.com', 'B', 'x')`,
		`INSERT INTO workspaces(id,name) VALUES (1,'w')`,
		`INSERT INTO memberships(workspace_id,user_id,role) VALUES (1,1,'member'),(1,2,'member')`,
		`INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) SELECT id,cli_identity,randomblob(32),'laptop','linux','1','','amber',0,1 FROM users WHERE id=1`,
		`INSERT INTO browser_routes(user_id,node_id,set_at) VALUES (1,1,1)`,
	} {
		if _, err := sqlDB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := nodes.New(sqlDB, key)
	t.Cleanup(func() { _ = svc.Close() })
	return sqlDB, svc
}

func TestWithPairedComputersOnTheRoutesTakeTheGuardsPlaceAndOffKeepsTheGuard(t *testing.T) {
	ctx := context.Background()
	sqlDB, paired := routedFixture(t)
	cli := cliaccounts.New(sqlDB, cliaccounts.Container, nil)
	t.Cleanup(cli.Close)
	cfg := config.Config{Browser: true, DataDir: t.TempDir(), CLIWorkerSocket: filepath.Join(t.TempDir(), "none.sock")}
	open := json.RawMessage(`{"url":"https://example.com"}`)
	var refused *agenttools.Refusal

	on, _, stopOn := startBrowsers(cfg, cli, sqlDB, paired, paired)
	t.Cleanup(stopOn)
	on.Routes(http.NewServeMux(), auth.New(sqlDB, auth.Options{}))
	if _, err := on.Call(ctx, 1, 1, 1, "browser_open", open); !errors.As(err, &refused) || refused.Code != apierr.CodeBrowserRouteNodeGone {
		t.Fatalf("with the routes wired, a saved route to a computer that has gone: %v", err)
	}
	if _, err := on.Call(ctx, 1, 2, 1, "browser_open", open); !errors.As(err, &refused) || refused.Code != apierr.CodeCLIWorkerNotReady {
		t.Fatalf("with the routes wired, a person with no route is untouched: %v", err)
	}

	off, _, stopOff := startBrowsers(cfg, cli, sqlDB, nil, nil)
	t.Cleanup(stopOff)
	off.Routes(http.NewServeMux(), auth.New(sqlDB, auth.Options{}))
	if _, err := off.Call(ctx, 1, 1, 1, "browser_open", open); !errors.As(err, &refused) || refused.Code != apierr.CodeBrowserRouteUnavailable {
		t.Fatalf("with paired computers off, a saved route is still kept: %v", err)
	}
}

func TestPairedComputersDoNotSwitchABrowserThatIsOffOn(t *testing.T) {
	ctx := context.Background()
	sqlDB, paired := routedFixture(t)
	cli := cliaccounts.New(sqlDB, cliaccounts.Container, nil)
	t.Cleanup(cli.Close)
	cfg := config.Config{DataDir: t.TempDir(), CLIWorkerSocket: filepath.Join(t.TempDir(), "none.sock")}
	svc, _, stop := startBrowsers(cfg, cli, sqlDB, paired, paired)
	t.Cleanup(stop)
	_, err := svc.Call(ctx, 1, 1, 1, "browser_open", json.RawMessage(`{"url":"https://example.com"}`))
	var refused *agenttools.Refusal
	if err == nil || (errors.As(err, &refused) && (refused.Code == apierr.CodeBrowserRouteNodeGone || refused.Code == apierr.CodeBrowserRouteUnavailable)) {
		t.Fatalf("a browser that is off: %v", err)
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
			svc, _, stop := startBrowsers(config.Config{DataDir: t.TempDir()}, cli, nil, tc.computers, nil)
			t.Cleanup(stop)
			if _, err := svc.Call(context.Background(), 1, 1, 1, "browser_tabs", json.RawMessage(`{}`)); err == nil {
				t.Fatal("a tool call with no browser succeeded")
			}
			if got, _ := tc.computers.(*askedComputers); got != nil && got.asked != tc.asked {
				t.Errorf("the service asked the computers %d times, want %d", got.asked, tc.asked)
			}
		})
	}
}

func TestTheServersOwnAddressesForItsAgentsBrowser(t *testing.T) {
	for name, c := range map[string]struct {
		cfg      config.Config
		own, not []string
	}{
		"behind a proxy": {config.Config{Addr: "127.0.0.1:8080", PublicURL: "https://tasks.example.com"},
			[]string{"https://tasks.example.com", "http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"},
			[]string{"http://localhost:3000", "https://example.com"}},
		"no public address": {config.Config{Addr: ":8080"}, []string{"http://localhost:8080"}, []string{"https://tasks.example.com"}},
		"no fixed port":     {config.Config{Addr: "127.0.0.1:0"}, nil, []string{"http://localhost:8080", "http://localhost"}},
	} {
		own := ownAddresses(c.cfg)
		for _, raw := range c.own {
			if !own.CoversURL(raw) {
				t.Errorf("%s: %s isn't covered by %v", name, raw, own)
			}
		}
		for _, raw := range c.not {
			if own.CoversURL(raw) {
				t.Errorf("%s: %s is covered by %v", name, raw, own)
			}
		}
	}
}

func TestTheAgentsBrowsersAreGivenTheServersAddress(t *testing.T) {
	sqlDB, _ := routedFixture(t)
	cfg := config.Config{Browser: true, Addr: "127.0.0.1:8080", PublicURL: "https://tasks.example.com", DataDir: t.TempDir()}

	local := cliaccounts.New(sqlDB, cliaccounts.LocalUnsafe, nil)
	t.Cleanup(local.Close)
	_, here, stopHere := startBrowsers(cfg, local, sqlDB, nil, nil)
	t.Cleanup(stopHere)
	if m, ok := here.b.(*browser.Manager); !ok || !m.Own().CoversURL("https://tasks.example.com") || !m.Own().CoversURL("http://localhost:8080") {
		t.Errorf("a browser in this process: %T", here.b)
	}

	dir, err := os.MkdirTemp("", "tt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	cfg.CLIWorkerSocket = filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", cfg.CLIWorkerSocket)
	if err != nil {
		t.Fatal(err)
	}
	told := make(chan []string, 1)
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		told <- r.Header.Values("X-Taskto-Own-Address")
		_, _ = w.Write([]byte("{}"))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	cli := cliaccounts.New(sqlDB, cliaccounts.Container, nil)
	t.Cleanup(cli.Close)
	_, there, stopThere := startBrowsers(cfg, cli, sqlDB, nil, nil)
	t.Cleanup(stopThere)
	if _, err := there.b.Status(t.Context(), cliowner.Account{User: 1, Identity: strings.Repeat("0", 32)}); err != nil {
		t.Fatal(err)
	}
	if own := <-told; !browser.Own(own).CoversURL("https://tasks.example.com") || browser.Own(own).CoversURL("http://localhost:8080") {
		t.Errorf("the worker was told %v", own)
	}
}
