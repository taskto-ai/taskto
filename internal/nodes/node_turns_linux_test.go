package nodes

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

var pairedHeaders = map[string]string{"X-Taskto-Identity": nodeTestIdentity}

type recordingTurns struct {
	mu   sync.Mutex
	seen []string
}

func (r *recordingTurns) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	r.seen = append(r.seen, req.Method+" "+req.URL.Path)
	r.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (r *recordingTurns) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

func turnOptionVariants(turns http.Handler) map[string]NodeOptions {
	account := cliowner.Account{User: 7, Identity: nodeTestIdentity}
	display := func() ([]string, error) { return nil, nil }
	probe := &factoryProbe{}
	return map[string]NodeOptions{
		"without the browser": {Account: account, Turns: turns},
		"with the browser":    {Account: account, Turns: turns, Browsers: probe.factory(&countedBrowsers{}), Display: display},
	}
}

func TestNodeServesTheTurnRoutesOnlyWhenTheyAreSet(t *testing.T) {
	paths := []struct{ method, path string }{
		{http.MethodPost, "/turns"},
		{http.MethodGet, "/turns"},
		{http.MethodGet, "/turns/t1"},
		{http.MethodGet, "/turns/t1/events"},
		{http.MethodPost, "/turns/t1/stop"},
		{http.MethodGet, "/permissions"},
		{http.MethodPost, "/permissions/answer"},
		{http.MethodPost, "/logins"},
		{http.MethodGet, "/logins/7/claude"},
		{http.MethodDelete, "/logins/7/claude"},
		{http.MethodPost, "/logins/7/claude/code"},
		{http.MethodGet, "/status/7/claude"},
		{http.MethodGet, "/status"},
		{http.MethodPost, "/logout"},
	}
	for name := range turnOptionVariants(nil) {
		t.Run(name, func(t *testing.T) {
			off, _ := serveOptions(t, turnOptionVariants(nil)[name])
			for _, p := range paths {
				if status, _ := off.doWith(t, p.method, p.path, "", pairedHeaders); status != http.StatusNotFound {
					t.Errorf("%s %s with no turns handler: %d", p.method, p.path, status)
				}
			}
			turns := &recordingTurns{}
			on, _ := serveOptions(t, turnOptionVariants(turns)[name])
			for i, p := range paths {
				if status, _ := on.doWith(t, p.method, p.path, "", pairedHeaders); status != http.StatusNoContent || turns.count() != i+1 {
					t.Errorf("%s %s with the handler: %d, reached it %d times", p.method, p.path, status, turns.count())
				}
			}
			before := turns.count()
			for _, path := range []string{"/", "/browser/users/7", "/loginsx", "/logoutx", "/statusx", "/turn", "/turnsx", "/permission"} {
				if status, _ := on.doWith(t, http.MethodGet, path, "", pairedHeaders); status == http.StatusNoContent || turns.count() != before {
					t.Errorf("GET %s reached the turns handler: %d", path, status)
				}
			}
			if status, _ := on.doWith(t, http.MethodGet, "/health", "", pairedHeaders); status != http.StatusOK {
				t.Errorf("health with the handler set: %d", status)
			}
		})
	}
}

func TestNodeAnswersEveryUnservedPathWithACodedNotFound(t *testing.T) {
	for _, set := range []bool{false, true} {
		for name := range turnOptionVariants(nil) {
			t.Run(fmt.Sprintf("%s, turns set %v", name, set), func(t *testing.T) {
				turns := &recordingTurns{}
				var handler http.Handler
				if set {
					handler = turns
				}
				link, _ := serveOptions(t, turnOptionVariants(handler)[name])
				for _, path := range []string{"/turns%2Ft", "/turns%2Ft%2Fevents", "/permissions%2Fanswer", "/logins%2F7", "/status%2F7%2Fclaude", "/loginsx", "/forget", "/available", "/reconcile", "/nothing", "/healthz", "/"} {
					status, body := link.doWith(t, http.MethodGet, path, "", pairedHeaders)
					if status != http.StatusNotFound || !strings.Contains(body, `"code":"not_found"`) || turns.count() != 0 {
						t.Errorf("GET %s: %d %q, reached the handler %d times", path, status, body, turns.count())
					}
				}
			})
		}
	}
}

func TestNodeAnswersAnUncleanPathWithACoded404InsteadOfARedirect(t *testing.T) {
	account := cliowner.Account{User: 7, Identity: nodeTestIdentity}
	display := func() ([]string, error) { return nil, nil }
	withBrowser := func(turns http.Handler) NodeOptions {
		probe := &factoryProbe{}
		return NodeOptions{Account: account, Turns: turns, Browsers: probe.factory(&countedBrowsers{}), Display: display}
	}
	for name, build := range map[string]func(http.Handler) NodeOptions{
		"without the browser": func(turns http.Handler) NodeOptions { return NodeOptions{Account: account, Turns: turns} },
		"with the browser":    withBrowser,
	} {
		t.Run(name, func(t *testing.T) {
			turns := &recordingTurns{}
			link, _ := serveOptions(t, build(turns))
			for _, path := range []string{"//turns", "/turns//t", "/turns/./t", "/turns/x/../t/events", "//health", "/permissions//answer", "/turns/t//", "//logins", "/logins//7", "/status/./7/claude", "/status//", "//logout"} {
				status, body := link.doWith(t, http.MethodGet, path, "", pairedHeaders)
				if status != http.StatusNotFound || !strings.Contains(body, `"code":"not_found"`) || turns.count() != 0 {
					t.Errorf("GET %s: %d %q, reached the handler %d times", path, status, body, turns.count())
				}
			}
			if status, _ := link.doWith(t, http.MethodGet, "/turns/t/", "", pairedHeaders); status != http.StatusNoContent {
				t.Errorf("a clean path with a trailing slash does not reach the handler: %d", status)
			}
		})
	}
}

func TestNodeTurnRoutesSitBehindTheIdentityCheck(t *testing.T) {
	paths := []struct{ method, path string }{
		{http.MethodPost, "/turns"},
		{http.MethodGet, "/turns"},
		{http.MethodGet, "/turns/t1"},
		{http.MethodGet, "/turns/t1/events"},
		{http.MethodPost, "/turns/t1/stop"},
		{http.MethodGet, "/permissions"},
		{http.MethodPost, "/permissions/answer"},
		{http.MethodPost, "/logins"},
		{http.MethodGet, "/logins/7/claude"},
		{http.MethodDelete, "/logins/7/claude"},
		{http.MethodPost, "/logins/7/claude/code"},
		{http.MethodGet, "/status/7/claude"},
		{http.MethodGet, "/status"},
		{http.MethodPost, "/logout"},
	}
	other := map[string]string{"X-Taskto-Identity": "fedcba9876543210fedcba9876543210"}
	for name := range turnOptionVariants(nil) {
		t.Run(name, func(t *testing.T) {
			turns := &recordingTurns{}
			link, _ := serveOptions(t, turnOptionVariants(turns)[name])
			for _, p := range paths {
				for who, headers := range map[string]map[string]string{"no identity": nil, "another identity": other} {
					if status, _ := link.doWith(t, p.method, p.path, "", headers); status != http.StatusNotFound || turns.count() != 0 {
						t.Errorf("%s %s with %s: %d, reached the turn handler %d times", p.method, p.path, who, status, turns.count())
					}
				}
			}
			if status, _ := link.doWith(t, http.MethodGet, "/turns", "", pairedHeaders); status != http.StatusNoContent || turns.count() != 1 {
				t.Errorf("the paired identity: %d, reached the handler %d times", status, turns.count())
			}
		})
	}
}
