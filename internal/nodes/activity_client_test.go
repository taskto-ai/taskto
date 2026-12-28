package nodes

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

type watchedComputer struct {
	*fixture
	node  int64
	asked atomic.Int32
}

func newWatchedComputer(t *testing.T) *watchedComputer {
	t.Helper()
	f := newFixture(t)
	n := f.pair(1, "192.0.2.2:1")
	if w := f.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		t.Fatalf("confirm: %d", w.Code)
	}
	return &watchedComputer{fixture: f, node: n.NodeID}
}

func (c *watchedComputer) runs(handler http.Handler) {
	c.t.Helper()
	joinTunnel(c.t, c.s, c.raw, 1, c.node, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.asked.Add(1)
		handler.ServeHTTP(w, r)
	}))
}

func (c *watchedComputer) replies(status int, body string) {
	c.runs(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
}

func (c *watchedComputer) get(user int, headers ...string) *httptest.ResponseRecorder {
	return c.request("GET", fmt.Sprintf("/api/me/nodes/%d/activity", c.node), "", user, "192.0.2.1:1", headers...)
}

func (c *watchedComputer) shows(want string) {
	c.t.Helper()
	if w := c.get(1); w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		c.t.Fatalf("got %d %s\nwant %s", w.Code, w.Body, want)
	}
}

func TestTheServerShowsWhatTheNodesOwnRouteReports(t *testing.T) {
	c := newWatchedComputer(t)
	account := cliowner.Account{User: 1, Identity: userIdentity(t, c.raw, 1)}
	board := &activityBoard{app: true}
	board.set("turns", func() []nodeactivity.Item {
		return []nodeactivity.Item{nodeactivity.At(nodeactivity.Turn, "claude", time.UnixMilli(1_800_000_000_000))}
	})
	board.set("browser", func() []nodeactivity.Item {
		return []nodeactivity.Item{{Kind: nodeactivity.Browser, Name: "personal"}}
	})
	c.runs(requireIdentity(account, nodeWorkerAPI(nil, board.mount(account, nodeactivity.Paused.While(func() bool { return true })))))
	c.shows(`{"state":"reported","report":{"paused":true,"refuses":false,"restricted":false,"app":true,"version":"` + NodeVersion + `","running":[{"kind":"turn","name":"claude","since":"2027-01-15T08:00:00Z"},{"kind":"browser","name":"personal","since":null}]}}`)
}

func TestTheServerShowsARefusalAndNeverAsAPause(t *testing.T) {
	c := newWatchedComputer(t)
	account := cliowner.Account{User: 1, Identity: userIdentity(t, c.raw, 1)}
	unsafe := nodeactivity.UnsafeAccount.While(func() bool { return true })
	c.runs(requireIdentity(account, nodeWorkerAPI(nil, (&activityBoard{}).mount(account, unsafe))))
	c.shows(`{"state":"reported","report":{"paused":false,"refuses":true,"restricted":false,"app":false,"version":"` + NodeVersion + `","running":[]}}`)
}

func TestAnOlderNodeIsNotReportedAndNeverIdle(t *testing.T) {
	c := newWatchedComputer(t)
	account := cliowner.Account{User: 1, Identity: userIdentity(t, c.raw, 1)}
	c.runs(requireIdentity(account, nodeWorkerAPI(nil)))
	c.shows(`{"state":"not_reported","report":null}`)
}

func TestAComputerThatIsNotConnectedIsNoError(t *testing.T) {
	newWatchedComputer(t).shows(`{"state":"offline","report":null}`)
}

func TestAReplyOutsideTheClosedShapeIsNeverShown(t *testing.T) {
	item := `{"kind":"turn","name":"claude","since":5}`
	for name, body := range map[string]string{
		"an unknown field":     `{"paused":false,"running":[],"app":false,"version":"1.2.3","prompt":"x"}`,
		"no pause":             `{"running":[],"app":false,"version":"1.2.3"}`,
		"no list":              `{"paused":false,"app":false,"version":"1.2.3"}`,
		"a null list":          `{"paused":false,"running":null,"app":false,"version":"1.2.3"}`,
		"no app":               `{"paused":false,"running":[],"version":"1.2.3"}`,
		"no version":           `{"paused":false,"running":[],"app":false}`,
		"a version with text":  `{"paused":false,"running":[],"app":false,"version":"1.2.3 <b>"}`,
		"an unknown kind":      `{"paused":false,"running":[{"kind":"secret"}],"app":false,"version":"1.2.3"}`,
		"a title for a name":   `{"paused":false,"running":[{"kind":"turn","name":"Fix the salary table"}],"app":false,"version":"1.2.3"}`,
		"a time past the year": `{"paused":false,"running":[{"kind":"turn","since":999999999999999999}],"app":false,"version":"1.2.3"}`,
		"too many":             `{"paused":false,"running":[` + strings.Repeat(item+",", nodeactivity.MaxItems) + item + `],"app":false,"version":"1.2.3"}`,
		"too long":             `{"paused":false,"running":[],"app":false,"version":"1.2.3"}` + strings.Repeat(" ", activityReplyLimit),
		"something after it":   `{"paused":false,"running":[],"app":false,"version":"1.2.3"} {}`,
		"nothing":              ``,
	} {
		t.Run(name, func(t *testing.T) {
			c := newWatchedComputer(t)
			c.replies(http.StatusOK, body)
			c.shows(`{"state":"unanswered","report":null}`)
		})
	}
	t.Run("a failure", func(t *testing.T) {
		c := newWatchedComputer(t)
		c.replies(http.StatusInternalServerError, `{"paused":false,"running":[],"app":false,"version":"1.2.3"}`)
		c.shows(`{"state":"unanswered","report":null}`)
	})
}

func TestAComputerThatHangsIsNotWaitedFor(t *testing.T) {
	c := newWatchedComputer(t)
	c.runs(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	began := time.Now()
	if report, err := askActivity(t.Context(), c.s.reg.Client(1, c.node), 1, 50*time.Millisecond); err == nil || report != nil {
		t.Fatalf("a computer that hangs answered %+v", report)
	}
	if waited := time.Since(began); waited > 3*time.Second {
		t.Fatalf("waited %s", waited)
	}
}

func TestAnotherPersonNeverSeesWhatMyComputerRuns(t *testing.T) {
	c := newWatchedComputer(t)
	c.replies(http.StatusOK, `{"paused":false,"running":[],"app":false,"version":"1.2.3"}`)
	if w := c.get(2); w.Code != 404 {
		t.Errorf("another person: %d %s", w.Code, w.Body)
	}
	if w := c.get(0); w.Code != 401 {
		t.Errorf("no session: %d", w.Code)
	}
	if w := c.get(1, "Authorization", "Bearer ttp_anything"); w.Code != 403 {
		t.Errorf("an access token: %d", w.Code)
	}
	if asked := c.asked.Load(); asked != 0 {
		t.Errorf("the computer was asked %d times for someone else", asked)
	}
	c.shows(`{"state":"reported","report":{"paused":false,"refuses":false,"restricted":false,"app":false,"version":"1.2.3","running":[]}}`)
	if _, err := c.raw.Exec(`DELETE FROM node_workspaces WHERE node_id=?`, c.node); err != nil {
		t.Fatal(err)
	}
	if w := c.get(1); w.Code != 404 {
		t.Errorf("a computer that serves no workspace: %d %s", w.Code, w.Body)
	}
}

func TestWhatHoldsAComputersWorkIsToldApartFromSilence(t *testing.T) {
	c := newWatchedComputer(t)
	holding := func(wantPaused, wantRefuses, wantErr bool) {
		t.Helper()
		paused, refuses, err := c.s.Holding(t.Context(), 1, c.node)
		if paused != wantPaused || refuses != wantRefuses || (err != nil) != wantErr {
			t.Fatalf("holding = %v, %v, %v", paused, refuses, err)
		}
	}
	holding(false, false, true)
	c.replies(http.StatusOK, `{"paused":true,"running":[],"app":true,"version":"1.2.3"}`)
	holding(true, false, false)
	c.replies(http.StatusOK, `{"paused":false,"refuses":true,"running":[],"app":true,"version":"1.2.3"}`)
	holding(false, true, false)
	c.replies(http.StatusNotFound, `{}`)
	holding(false, false, false)
	c.replies(http.StatusOK, `{"paused":"yes"}`)
	holding(false, false, true)
	if _, _, err := c.s.Holding(t.Context(), 2, c.node); err == nil {
		t.Fatal("another person was told what holds my computer")
	}
}
