package nodes

import (
	"net/http"
	"sync"
	"testing"
)

type identityRecorder struct {
	mu   sync.Mutex
	seen []string
	want string
}

func (r *identityRecorder) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		values := req.Header.Values(IdentityHeader)
		r.mu.Lock()
		r.seen = append(r.seen, req.Header.Get(IdentityHeader))
		r.mu.Unlock()
		if len(values) != 1 || values[0] != r.want {
			http.NotFound(w, req)
			return
		}
		healthy().ServeHTTP(w, req)
	})
}

func (r *identityRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

func (e *tunnelEnv) identityOf(user int64) string {
	e.t.Helper()
	var identity string
	if err := e.s.db.QueryRow(`SELECT cli_identity FROM users WHERE id=?`, user).Scan(&identity); err != nil {
		e.t.Fatal(err)
	}
	return identity
}

func TestEveryRequestToANodeCarriesItsOwnersIdentity(t *testing.T) {
	e := newTunnelEnv(t)
	other := e.secondNode()
	first := &identityRecorder{want: e.identityOf(1)}
	second := &identityRecorder{want: e.identityOf(2)}
	if first.want == second.want || first.want == "" {
		t.Fatal("two people have the same identity")
	}
	e.upHealthy(1, e.node.NodeID, e.node.Credential, first.handler())
	e.upHealthy(2, other.NodeID, other.Credential, second.handler())
	if first.count() == 0 {
		t.Fatal("the first probe did not reach the node")
	}
	for _, c := range []struct {
		rec  *identityRecorder
		user int64
		node int64
	}{{first, 1, e.node.NodeID}, {second, 2, other.NodeID}} {
		req, _ := http.NewRequest(http.MethodGet, "http://node/health", nil)
		req.Header.Set(IdentityHeader, "forged")
		resp, err := e.s.Client(c.user, c.node).RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("a request through the client: %v %v", resp, err)
		}
		_ = resp.Body.Close()
		for _, got := range c.rec.seen {
			if got != c.rec.want {
				t.Fatalf("a request carried identity %q", got)
			}
		}
	}
}

func TestTheProbeOfAnOldTunnelCarriesItsIdentity(t *testing.T) {
	e := newTunnelEnv(t)
	rec := &identityRecorder{want: e.identityOf(1)}
	e.upHealthy(1, e.node.NodeID, e.node.Credential, rec.handler())
	before := rec.count()
	if got := e.post(e.node.Credential, connectBody); got.status != http.StatusConflict {
		t.Fatalf("a second connect against a healthy tunnel: %d %s", got.status, got.body)
	}
	if rec.count() <= before {
		t.Fatal("the old tunnel was not probed")
	}
	for _, got := range rec.seen {
		if got != rec.want {
			t.Fatalf("a probe carried identity %q", got)
		}
	}
}

func TestARequestWithNoHeaderMapStillCarriesTheIdentityAndDoesNotPanic(t *testing.T) {
	e := newTunnelEnv(t)
	rec := &identityRecorder{want: e.identityOf(1)}
	e.upHealthy(1, e.node.NodeID, e.node.Credential, rec.handler())
	req, _ := http.NewRequest(http.MethodGet, "http://node/health", nil)
	req.Header = nil
	resp, err := e.s.Client(1, e.node.NodeID).RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("a request with no header map: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	if got := rec.seen[len(rec.seen)-1]; got != rec.want {
		t.Fatalf("the request carried identity %q", got)
	}
}
