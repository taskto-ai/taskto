package nodes

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

func TestNodeMountedLoginRoutesAnswerTheStrictClient(t *testing.T) {
	account := cliowner.Account{User: 7, Identity: nodeTestIdentity}
	for name := range turnOptionVariants(nil) {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			w, err := cliworker.New(cliworker.Config{
				Bins: map[cliworker.CLI]string{}, Path: "/usr/bin:/bin", StopGrace: time.Second,
				Node: &cliworker.NodeMode{StateDir: filepath.Join(dir, "state"), WorkDir: filepath.Join(dir, "work")},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(w.Close)
			handler, err := cliworker.NewNodeHandler(w, account)
			if err != nil {
				t.Fatal(err)
			}
			link, _ := serveOptions(t, turnOptionVariants(handler)[name])
			remote := cliworker.NewRemoteWith(&http.Client{Transport: link.client})
			ctx := t.Context()
			steps := map[string]error{
				"status": func() error { _, err := remote.NodeStatus(ctx, account, cliworker.Claude, ""); return err }(),
				"start":  func() error { _, err := remote.NodeStartLogin(ctx, account, cliworker.Claude, "2"); return err }(),
			}
			for step, err := range steps {
				if !errors.Is(err, cliworker.ErrNotOnComputer) {
					t.Errorf("%s: %v", step, err)
				}
			}
			if _, err := remote.NodeLogin(ctx, account, cliworker.Claude, "2", 0); !errors.Is(err, cliworker.ErrNoLogin) {
				t.Errorf("poll: %v", err)
			}
			if err := remote.NodeSubmitLoginCode(ctx, account, cliworker.Claude, "2", 5, "abc"); !errors.Is(err, cliworker.ErrNoLogin) {
				t.Errorf("code: %v", err)
			}
			if err := remote.NodeCancelLogin(ctx, account, cliworker.Claude, "2", 5); !errors.Is(err, cliworker.ErrNoLogin) {
				t.Errorf("cancel: %v", err)
			}
			if err := remote.NodeLogout(ctx, account, cliworker.Claude, "2"); err != nil {
				t.Errorf("logout: %v", err)
			}
			stranger := cliowner.Account{User: 7, Identity: "fedcba9876543210fedcba9876543210"}
			if err := remote.NodeLogout(ctx, stranger, cliworker.Claude, "2"); err == nil {
				t.Error("another identity logged out")
			}
			for _, path := range []string{"/status", "/logins/", "/logout/", "/status/7"} {
				status, body := link.doWith(t, http.MethodGet, path, "", pairedHeaders)
				if status != http.StatusNotFound || !strings.Contains(body, `"code":"not_found"`) {
					t.Errorf("GET %s: %d %q", path, status, body)
				}
			}
		})
	}
}

func TestNodeMountedLoginRoutesNeverReachTheWorkerForAnotherIdentity(t *testing.T) {
	paths := []struct{ method, path string }{
		{http.MethodPost, "/logins"},
		{http.MethodGet, "/logins/7/claude"},
		{http.MethodDelete, "/logins/7/claude"},
		{http.MethodPost, "/logins/7/claude/code"},
		{http.MethodGet, "/status/7/claude"},
		{http.MethodPost, "/logout"},
	}
	stranger := map[string]string{"X-Taskto-Identity": "fedcba9876543210fedcba9876543210"}
	for name := range turnOptionVariants(nil) {
		t.Run(name, func(t *testing.T) {
			turns := &recordingTurns{}
			link, _ := serveOptions(t, turnOptionVariants(turns)[name])
			for _, p := range paths {
				for who, headers := range map[string]map[string]string{"another identity": stranger, "no identity": nil} {
					if status, _ := link.doWith(t, p.method, p.path, "", headers); status == http.StatusNoContent || turns.count() != 0 {
						t.Errorf("%s %s with %s: %d, reached the worker %d times", p.method, p.path, who, status, turns.count())
					}
				}
			}
			if status, _ := link.doWith(t, http.MethodPost, "/logout", "", pairedHeaders); status != http.StatusNoContent || turns.count() != 1 {
				t.Errorf("the paired identity: %d, reached the worker %d times", status, turns.count())
			}
		})
	}
}
