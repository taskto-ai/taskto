package browser

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const chromeSawAnErrorStatus = "net::ERR_HTTP_RESPONSE_CODE_FAILURE"

type refusals struct {
	mu      sync.Mutex
	targets map[string]int
}

func (r *refusals) add(u *url.URL) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.targets == nil {
		r.targets = map[string]int{}
	}
	r.targets[u.Host]++
}

func (r *refusals) of(target string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.targets[target]
}

func notRefusedByTheFilter(tab *Tab, err error, refused int) string {
	switch {
	case err == nil && tab != nil:
		return "the page opened with the title " + tab.Title
	case err == nil:
		return "no error and no tab"
	case !strings.Contains(err.Error(), chromeSawAnErrorStatus):
		return "it failed for another reason: " + err.Error()
	case refused == 0:
		return "the filter refused nothing, and Chrome said " + err.Error()
	}
	return ""
}

func TestOnlyTheFiltersRefusalCountsAsOne(t *testing.T) {
	refusal := errors.New("the page didn't load: " + chromeSawAnErrorStatus)
	for name, tt := range map[string]struct {
		tab     *Tab
		err     error
		refused int
		want    string
	}{
		"refused by the filter":             {nil, refusal, 1, ""},
		"the browser did not start":         {nil, errors.New("the browser could not start: the network guard: context deadline exceeded"), 0, "another reason"},
		"another error after a refusal":     {nil, errors.New("context deadline exceeded"), 1, "another reason"},
		"an error page not from the filter": {nil, refusal, 0, "refused nothing"},
		"the page opened":                   {&Tab{Title: "private"}, nil, 0, "private"},
		"nothing at all":                    {nil, nil, 0, "no tab"},
	} {
		got := notRefusedByTheFilter(tt.tab, tt.err, tt.refused)
		if (tt.want == "") != (got == "") || !strings.Contains(got, tt.want) {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

func TestFilterTellsWhatItRefusedAndNothingElse(t *testing.T) {
	echo := newEchoTarget(t)
	var seen refusals
	f := startTestFilter(t, FilterConfig{ports: []int{80, echo.port()}, refused: seen.add})
	get := func(target string) int {
		t.Helper()
		return sendToFilter(t, f, getRequest("http://"+target+"/", f.credentials())).status
	}
	if status := get(echo.addr()); status != http.StatusForbidden || seen.of(echo.addr()) != 1 {
		t.Errorf("a private address: %d, told %d times", status, seen.of(echo.addr()))
	}
	if status := get(f.Addr()); status != http.StatusOK || seen.of(f.Addr()) != 0 {
		t.Errorf("the filter's own address: %d, told %d times", status, seen.of(f.Addr()))
	}
}
