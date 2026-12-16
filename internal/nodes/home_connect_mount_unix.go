//go:build linux || darwin

package nodes

import "net/http"

func (o NodeOptions) homeConnection() (*homeConnection, error) {
	if o.HomeState == nil || !o.Account.Valid() {
		return nil, nil
	}
	settings, err := loadHomeConnectionSettings(o.HomeState)
	if err != nil {
		return nil, err
	}
	return newHomeConnection(o.Account.Identity, settings)
}

func (h *homeConnection) wrap(next http.Handler) http.Handler {
	if h == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodConnect:
			h.ServeHTTP(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/health":
			w.Header().Set(HomeConnectionHeader, "1")
			next.ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}
