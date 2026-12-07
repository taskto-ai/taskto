package nodes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const goodApprovalID = "na_0123456789abcdef0123456789abcdef"

type polled struct {
	node            int64
	token, approval string
}

func (f *fixture) poll(remote, credential, id string, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	all := []string{}
	if credential != "" {
		all = append(all, "Authorization", "Bearer "+credential)
	}
	return f.request("POST", "/node/mcp/approvals/"+id, "", 0, remote, append(all, headers...)...)
}

func (f *fixture) recordApprovals(state string) *[]polled {
	var mu sync.Mutex
	var seen []polled
	f.s.SetApprovals(func(_ context.Context, node int64, token, approval string) (string, error) {
		mu.Lock()
		seen = append(seen, polled{node, token, approval})
		mu.Unlock()
		return state, nil
	})
	return &seen
}

func TestEveryRefusalOfTheApprovalPollIsOneReply(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	idDigits := strings.Repeat("0123456789abcdef", 2)
	seen := f.recordApprovals("pending")
	refusal := f.poll(owner, unknownCredential(n.Credential), goodApprovalID, toolsTurnHeader, goodTurnValue)
	if refusal.Code != http.StatusNotFound {
		t.Fatalf("an unknown credential: %d %s", refusal.Code, refusal.Body)
	}
	for name, got := range map[string]*httptest.ResponseRecorder{
		"no credential":          f.poll(owner, "", goodApprovalID, toolsTurnHeader, goodTurnValue),
		"no token":               f.poll(owner, n.Credential, goodApprovalID),
		"a token with a comma":   f.poll(owner, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue+","+goodTurnValue),
		"a short id":             f.poll(owner, n.Credential, "na_abc", toolsTurnHeader, goodTurnValue),
		"another prefix":         f.poll(owner, n.Credential, "nb_"+idDigits, toolsTurnHeader, goodTurnValue),
		"capital hex":            f.poll(owner, n.Credential, "na_"+strings.ToUpper(idDigits[:16])+idDigits[16:], toolsTurnHeader, goodTurnValue),
		"an id with a NUL":       f.poll(owner, n.Credential, "na_0123456789abcdef0123456789abcde%00", toolsTurnHeader, goodTurnValue),
		"an id that is too long": f.poll(owner, n.Credential, goodApprovalID+"0", toolsTurnHeader, goodTurnValue),
	} {
		sameReply(t, name, got, refusal)
	}
	if w := f.poll(owner, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue, "Origin", "https://evil.example"); w.Code != http.StatusNotFound {
		t.Errorf("an Origin header: %d", w.Code)
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused request reached the poll: %v", *seen)
	}
}

func TestTheApprovalPollAnswersOneStateWordAndTakesOnlyAPost(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	seen := f.recordApprovals("allowed")
	if w := f.request("GET", "/node/mcp/approvals/"+goodApprovalID, "", 0, owner, "Authorization", "Bearer "+n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := f.request("POST", "/node/mcp/approvals/"+goodApprovalID, "", 1, owner, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
		t.Fatalf("a session cookie alone: %d", w.Code)
	}
	w := f.poll(owner, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"state":"allowed"}` || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if len(*seen) != 1 || (*seen)[0] != (polled{n.NodeID, goodTurnValue, goodApprovalID}) {
		t.Fatalf("seen = %v", *seen)
	}
}

func TestTheApprovalPollIsOffUntilSomethingServesIt(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	if w := f.poll(owner, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
		t.Fatalf("with no handler: %d", w.Code)
	}
	f.s.SetApprovals(func(context.Context, int64, string, string) (string, error) { return "", errors.New("no") })
	if w := f.poll(owner, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound || w.Body.Len() == 0 {
		t.Fatalf("with a refusing handler: %d %q", w.Code, w.Body)
	}
}

func TestTheToolsAndTheApprovalRoutesShareTheCallSlotsOfAComputer(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	f.s.SetTools(func(context.Context, int64, string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			entered <- struct{}{}
			<-release
			w.WriteHeader(http.StatusAccepted)
		}), nil
	})
	f.s.SetApprovals(func(ctx context.Context, _ int64, _, _ string) (string, error) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "pending", nil
	})
	var wg sync.WaitGroup
	for i := range maxToolCalls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			remote := fmt.Sprintf("192.0.2.%d:1", 10+i)
			if i%2 == 0 {
				f.toolsCall(remote, n.Credential, toolsTurnHeader, goodTurnValue)
				return
			}
			f.poll(remote, n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue)
		}()
	}
	for range maxToolCalls {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("eight mixed calls were not admitted")
		}
	}
	if w := f.poll("192.0.2.99:1", n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a poll beside eight calls: %d", w.Code)
	}
	if w := f.toolsCall("192.0.2.98:1", n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a call beside eight mixed ones: %d", w.Code)
	}
	close(release)
	wg.Wait()
	f.s.mu.Lock()
	left := len(f.s.toolCalls)
	f.s.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d slots are held", left)
	}
}

func TestAStalledApprovalPollEndsAtItsWindowAndGivesItsSlotBack(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	approvalPollWindow = 100 * time.Millisecond
	t.Cleanup(func() { approvalPollWindow = 15 * time.Second })
	f.s.SetApprovals(func(ctx context.Context, _ int64, _, _ string) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	for i := range maxToolCalls + 2 {
		if w := f.poll(fmt.Sprintf("192.0.2.%d:1", 30+i), n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
			t.Fatalf("poll %d: %d", i, w.Code)
		}
	}
}

func TestThePollAndTheToolsRouteShareOneAddressBudget(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	f.recordApprovals("pending")
	f.recordTools()
	var refused int
	for i := 0; i < 700; i++ {
		var w *httptest.ResponseRecorder
		if i%2 == 0 {
			w = f.toolsCall("192.0.2.77:1", n.Credential, toolsTurnHeader, goodTurnValue)
		} else {
			w = f.poll("192.0.2.77:1", n.Credential, goodApprovalID, toolsTurnHeader, goodTurnValue)
		}
		if w.Code == http.StatusTooManyRequests {
			refused++
		}
	}
	if refused == 0 || refused > 150 {
		t.Fatalf("%d of 700 mixed requests were limited: the two routes do not share a budget of 600", refused)
	}
}
