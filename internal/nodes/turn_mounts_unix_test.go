//go:build linux || darwin

package nodes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

func TestEveryRouteOfTheWorkerIsReachedOnTheNode(t *testing.T) {
	reached := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	api := nodeWorkerAPI(nil, NodeOptions{Account: cliowner.Account{User: 9, Identity: strings.Repeat("a", 32)}, Turns: reached}.turnMounts()...)
	for _, path := range []string{"/turns", "/turns/x", "/jobs", "/jobs/x", "/permissions", "/logins", "/status/9", "/logout", "/files/x"} {
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusTeapot {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
}
