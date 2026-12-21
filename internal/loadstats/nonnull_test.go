package loadstats

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestLoadReportListsAreNeverNil(t *testing.T) {
	s := New(nil)
	nonnull.Require(t, s.Report())
	mux := http.NewServeMux()
	mux.HandleFunc("GET /x", func(http.ResponseWriter, *http.Request) {})
	s.Handler(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))
	nonnull.Require(t, s.Report())
}
