package nodes

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"

	"taskto.ai/taskto/internal/cliowner"
)

var errHomeSites = errors.New("home internet requires distinct, exact DNS names")

func homeForSites(pin cliowner.Account, sites []string) (*homeConnection, error) {
	if !pin.Valid() {
		return nil, errPinFrame
	}
	if len(sites) == 0 {
		return nil, nil
	}
	h, err := newHomeConnection(pin.Identity, homeConnectionSettings{})
	if err != nil {
		return nil, err
	}
	h.sites = make(map[string]bool, len(sites))
	for _, site := range sites {
		if len(site) > homeMaxHostLength || !homeDNSName(site) || strings.Contains(site, "_") {
			return nil, errHomeSites
		}
		name := strings.TrimSuffix(strings.ToLower(site), ".")
		if !strings.Contains(name, ".") || strings.HasSuffix(name, ".localhost") || strings.HasSuffix(name, ".local") || h.sites[name] {
			return nil, errHomeSites
		}
		for label := range strings.SplitSeq(name, ".") {
			if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return nil, errHomeSites
			}
		}
		h.sites[name] = true
	}
	return h, nil
}

func nodeBrowserAPI(pin cliowner.Account, home *homeConnection, browsers, next http.Handler, stop func()) (http.Handler, func()) {
	lifetime, cancel := context.WithCancel(context.Background())
	api := home.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect || !cleanNodePath(r.URL.Path) {
			writeNodeNotFound(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/browser/") {
			browsers.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	}))
	handler := requireIdentity(pin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, end := context.WithCancel(r.Context())
		defer end()
		defer context.AfterFunc(lifetime, end)()
		if lifetime.Err() != nil {
			writeNodeNotFound(w, r)
			return
		}
		api.ServeHTTP(w, r.WithContext(ctx))
	}))
	return handler, sync.OnceFunc(func() {
		cancel()
		stop()
	})
}
