package nodes

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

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

func TestNodeServesTheTurnRoutesOnlyWhenTheyAreSet(t *testing.T) {
	account := cliowner.Account{User: 7, Identity: nodeTestIdentity}
	paths := []struct{ method, path string }{
		{http.MethodPost, "/turns"},
		{http.MethodGet, "/turns"},
		{http.MethodGet, "/turns/t1"},
		{http.MethodGet, "/turns/t1/events"},
		{http.MethodPost, "/turns/t1/stop"},
		{http.MethodGet, "/permissions"},
		{http.MethodPost, "/permissions/answer"},
	}
	off, _ := serveOptions(t, NodeOptions{Account: account})
	for _, p := range paths {
		if status, _ := off.doWith(t, p.method, p.path, "", nil); status != http.StatusNotFound {
			t.Errorf("%s %s with no turns handler: %d", p.method, p.path, status)
		}
	}
	turns := &recordingTurns{}
	on, _ := serveOptions(t, NodeOptions{Account: account, Turns: turns})
	for i, p := range paths {
		if status, _ := on.doWith(t, p.method, p.path, "", nil); status != http.StatusNoContent || turns.count() != i+1 {
			t.Errorf("%s %s with the handler: %d, reached it %d times", p.method, p.path, status, turns.count())
		}
	}
	before := turns.count()
	for _, path := range []string{"/", "/browser/users/7", "/logins", "/turn", "/turnsx", "/permission"} {
		if status, _ := on.doWith(t, http.MethodGet, path, "", nil); status == http.StatusNoContent || turns.count() != before {
			t.Errorf("GET %s reached the turns handler: %d", path, status)
		}
	}
	if status, _ := on.doWith(t, http.MethodGet, "/health", "", nil); status != http.StatusOK {
		t.Errorf("health with the handler set: %d", status)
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
			for _, path := range []string{"//turns", "/turns//t", "/turns/./t", "/turns/x/../t/events", "//health", "/permissions//answer", "/turns/t//"} {
				status, body := link.doWith(t, http.MethodGet, path, "", nil)
				if status != http.StatusNotFound || !strings.Contains(body, `"code":"not_found"`) || turns.count() != 0 {
					t.Errorf("GET %s: %d %q, reached the handler %d times", path, status, body, turns.count())
				}
			}
			if status, _ := link.doWith(t, http.MethodGet, "/turns/t/", "", nil); status != http.StatusNoContent {
				t.Errorf("a clean path with a trailing slash does not reach the handler: %d", status)
			}
		})
	}
}
