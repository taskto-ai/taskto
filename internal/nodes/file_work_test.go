//go:build linux || darwin || windows

package nodes

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTheAppsHoldWaitsForATransferBetweenItsChunks(t *testing.T) {
	now := time.Now()
	board := &activityBoard{files: fileWork{clock: func() time.Time { return now }}}
	inside := false
	files := board.watchFiles(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		now = now.Add(fileWorkRests)
		inside = board.busy()
	}))
	ask := func(method string) {
		files.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, "/folders/users/1/f/read", nil))
	}
	if ask(http.MethodGet); inside || board.busy() {
		t.Fatal("reading the list of folders counts as a transfer")
	}
	ask(http.MethodPut)
	if !inside {
		t.Error("a chunk that takes long doesn't count")
	}
	now = now.Add(fileWorkRests - time.Second)
	if !board.busy() {
		t.Error("the app may stop the node between two chunks")
	}
	if len(board.running()) != 0 {
		t.Error("a transfer is in the report, where the server knows no such kind")
	}
	now = now.Add(time.Second)
	if board.busy() {
		t.Error("a transfer that ended keeps the update waiting")
	}
}
