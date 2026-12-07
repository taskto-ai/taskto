package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const goodTurnValue = "tools.token_value-1"

type seenCall struct {
	node  int64
	token string
}

func (f *fixture) toolsCall(remote, credential string, headers ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	all := []string{}
	if credential != "" {
		all = append(all, "Authorization", "Bearer "+credential)
	}
	all = append(all, headers...)
	return f.request("POST", "/node/mcp", `{}`, 0, remote, all...)
}

func (f *fixture) twoTokens(credential string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest("POST", "https://taskto.example/node/mcp", strings.NewReader(`{}`))
	r.RemoteAddr = owner
	r.Header.Set("Authorization", "Bearer "+credential)
	r.Header.Add(toolsTurnHeader, goodTurnValue)
	r.Header.Add(toolsTurnHeader, goodTurnValue)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *fixture) recordTools() *[]seenCall {
	var mu sync.Mutex
	var seen []seenCall
	f.s.SetTools(func(_ context.Context, node int64, token string) (http.Handler, error) {
		mu.Lock()
		seen = append(seen, seenCall{node, token})
		mu.Unlock()
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }), nil
	})
	return &seen
}

func sameReply(t *testing.T, name string, got, want *httptest.ResponseRecorder) {
	t.Helper()
	if got.Code != want.Code || got.Body.String() != want.Body.String() || fmt.Sprint(got.Header()) != fmt.Sprint(want.Header()) {
		t.Errorf("%s: %d %q %v differs from the refusal %d %q %v", name, got.Code, got.Body, got.Header(), want.Code, want.Body, want.Header())
	}
}

func unknownCredential(credential string) string {
	first := "A"
	if strings.HasPrefix(credential, first) {
		first = "B"
	}
	return first + credential[1:]
}

func TestUnknownCredentialIsAnotherCanonicalCredential(t *testing.T) {
	for _, credential := range []string{
		base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0}, 32)),
		base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 32)),
		"x" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))[1:],
	} {
		other := unknownCredential(credential)
		if other == credential {
			t.Fatalf("%q is unchanged", credential)
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(other)
		if err != nil || len(raw) != 32 {
			t.Fatalf("%q is not a canonical credential: %v", other, err)
		}
	}
}

func credentialsOneCharacterAway(credential string) []string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var variants []string
	for i := range len(credential) {
		replacements := []byte{'A'}
		if credential[i] == 'A' {
			replacements = []byte{'B'}
		}
		if i == len(credential)-1 {
			at := strings.IndexByte(alphabet, credential[i])
			for j := range len(alphabet) {
				if j>>2 == at>>2 && j != at && alphabet[j] != replacements[0] {
					replacements = append(replacements, alphabet[j])
				}
			}
		}
		for _, c := range replacements {
			variants = append(variants, credential[:i]+string(c)+credential[i+1:])
		}
	}
	return variants
}

func TestNoCredentialOneCharacterAwayFromARealOneIsAccepted(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	seen := f.recordTools()
	polls := f.recordApprovals("pending")
	toolsRefusal := f.toolsCall(owner, unknownCredential(n.Credential), toolsTurnHeader, goodTurnValue)
	pollRefusal := f.poll(owner, unknownCredential(n.Credential), goodApprovalID, toolsTurnHeader, goodTurnValue)
	if toolsRefusal.Code != http.StatusNotFound || pollRefusal.Code != http.StatusNotFound {
		t.Fatalf("an unknown credential: %d and %d", toolsRefusal.Code, pollRefusal.Code)
	}
	variants := credentialsOneCharacterAway(n.Credential)
	if len(variants) < len(n.Credential)+2 {
		t.Fatalf("%d variants of a %d character credential", len(variants), len(n.Credential))
	}
	for _, variant := range variants {
		sameReply(t, "tools "+variant, f.toolsCall(owner, variant, toolsTurnHeader, goodTurnValue), toolsRefusal)
		sameReply(t, "poll "+variant, f.poll(owner, variant, goodApprovalID, toolsTurnHeader, goodTurnValue), pollRefusal)
	}
	if len(*seen) != 0 || len(*polls) != 0 {
		t.Fatalf("a changed credential reached the tools %v or the poll %v", *seen, *polls)
	}
	if w := f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusAccepted {
		t.Fatalf("the real credential: %d %s", w.Code, w.Body)
	}
}

func TestEveryRefusalOfTheToolsRouteIsOneReply(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	seen := f.recordTools()
	gone := f.granted(1)
	if err := f.s.Revoke(t.Context(), 1, gone.NodeID); err != nil {
		t.Fatal(err)
	}
	refusal := f.toolsCall(owner, unknownCredential(n.Credential), toolsTurnHeader, goodTurnValue)
	if refusal.Code != http.StatusNotFound {
		t.Fatalf("an unknown credential: %d %s", refusal.Code, refusal.Body)
	}
	for name, got := range map[string]*httptest.ResponseRecorder{
		"no credential":          f.toolsCall(owner, "", toolsTurnHeader, goodTurnValue),
		"no token":               f.toolsCall(owner, n.Credential),
		"two tokens":             f.twoTokens(n.Credential),
		"a token with a comma":   f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue+","+goodTurnValue),
		"a token with a space":   f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue+" x"),
		"a token that is empty":  f.toolsCall(owner, n.Credential, toolsTurnHeader, ""),
		"an oversized token":     f.toolsCall(owner, n.Credential, toolsTurnHeader, strings.Repeat("a", relayTokenMax+1)),
		"an Origin header":       f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue, "Origin", "https://evil.example"),
		"an empty Origin header": f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue, "Origin", ""),
		"a removed computer":     f.toolsCall(owner, gone.Credential, toolsTurnHeader, goodTurnValue),
	} {
		sameReply(t, name, got, refusal)
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused request reached the tools: %v", *seen)
	}
}

func TestTheToolsRouteTakesNothingButThePostOfAPairedComputer(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	seen := f.recordTools()
	if w := f.request("GET", "/node/mcp", "", 0, owner, "Authorization", "Bearer "+n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := f.request("POST", "/node/mcp", `{}`, 1, owner, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
		t.Fatalf("a session cookie alone: %d", w.Code)
	}
	if len(*seen) != 0 {
		t.Fatalf("reached the tools: %v", *seen)
	}
	if w := f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusAccepted {
		t.Fatalf("a paired computer: %d %s", w.Code, w.Body)
	}
	if len(*seen) != 1 || (*seen)[0] != (seenCall{n.NodeID, goodTurnValue}) {
		t.Fatalf("seen = %v", *seen)
	}
}

func TestTheToolsRouteIsOffUntilSomethingServesIt(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	if w := f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
		t.Fatalf("with no tools handler: %d %s", w.Code, w.Body)
	}
	f.s.SetTools(func(context.Context, int64, string) (http.Handler, error) { return nil, errors.New("no") })
	if w := f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusNotFound {
		t.Fatalf("with a refusing handler: %d %s", w.Code, w.Body)
	}
}

func TestTheToolsRouteAdmitsEightCallsPerComputer(t *testing.T) {
	f := newFixture(t)
	first := f.granted(1)
	second := f.granted(1)
	release := make(chan struct{})
	entered := make(chan struct{}, 16)
	f.s.SetTools(func(context.Context, int64, string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			entered <- struct{}{}
			<-release
			w.WriteHeader(http.StatusAccepted)
		}), nil
	})
	const promised = 8
	var wg sync.WaitGroup
	for i := range promised {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.toolsCall(fmt.Sprintf("192.0.2.%d:1", 10+i), first.Credential, toolsTurnHeader, goodTurnValue)
		}()
	}
	for range promised {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("eight calls were not admitted")
		}
	}
	ninth := make(chan int, 1)
	go func() { ninth <- f.toolsCall("192.0.2.99:1", first.Credential, toolsTurnHeader, goodTurnValue).Code }()
	select {
	case code := <-ninth:
		if code != http.StatusTooManyRequests {
			t.Fatalf("the ninth call: %d", code)
		}
	case <-entered:
		close(release)
		t.Fatal("a ninth call was admitted")
	case <-time.After(5 * time.Second):
		t.Fatal("the ninth call was neither refused nor admitted")
	}
	done := make(chan int, 1)
	go func() { done <- f.toolsCall("192.0.2.98:1", second.Credential, toolsTurnHeader, goodTurnValue).Code }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("another computer was held back by the first one's calls")
	}
	close(release)
	wg.Wait()
	if code := <-done; code != http.StatusAccepted {
		t.Fatalf("the other computer: %d", code)
	}
	if w := f.toolsCall("192.0.2.97:1", first.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusAccepted {
		t.Fatalf("after the calls ended: %d", w.Code)
	}
}

func TestACallThatIsRefusedOrEndedGivesItsSlotBack(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	f.s.SetTools(func(_ context.Context, _ int64, token string) (http.Handler, error) {
		if token != goodTurnValue {
			return nil, errors.New("no")
		}
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }), nil
	})
	for i := range maxToolCalls * 3 {
		if w := f.toolsCall(fmt.Sprintf("192.0.2.%d:1", 20+i%200), n.Credential, toolsTurnHeader, "other.token_value-1"); w.Code != http.StatusNotFound {
			t.Fatalf("refusal %d: %d", i, w.Code)
		}
	}
	if w := f.toolsCall(owner, n.Credential, toolsTurnHeader, goodTurnValue); w.Code != http.StatusAccepted {
		t.Fatalf("after refusals: %d %s", w.Code, w.Body)
	}
	f.s.mu.Lock()
	left := len(f.s.toolCalls)
	f.s.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d slots are still held", left)
	}
}

func TestAStalledRequestGivesItsSlotBack(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	toolsCallWindow = 150 * time.Millisecond
	t.Cleanup(func() { toolsCallWindow = 2 * time.Minute })
	f.s.SetTools(func(ctx context.Context, _ int64, _ string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			<-ctx.Done()
			w.WriteHeader(http.StatusGatewayTimeout)
		}), nil
	})
	for i := range maxToolCalls + 2 {
		w := f.toolsCall(fmt.Sprintf("192.0.2.%d:1", 30+i), n.Credential, toolsTurnHeader, goodTurnValue)
		if w.Code != http.StatusGatewayTimeout {
			t.Fatalf("call %d: %d %s", i, w.Code, w.Body)
		}
	}
}

func TestABodyThatNeverArrivesEndsAtTheReadWindow(t *testing.T) {
	f := newFixture(t)
	n := f.granted(1)
	toolsReadWindow = 150 * time.Millisecond
	t.Cleanup(func() { toolsReadWindow = 30 * time.Second })
	f.s.SetTools(func(context.Context, int64, string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, err := io.ReadAll(r.Body)
			if err == nil {
				w.WriteHeader(http.StatusAccepted)
				return
			}
			w.WriteHeader(http.StatusRequestTimeout)
		}), nil
	})
	srv := httptest.NewServer(f.h)
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /node/mcp HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n%s: %s\r\nContent-Length: 100\r\n\r\n{", n.Credential, toolsTurnHeader, goodTurnValue)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.Contains(status, "408") {
		t.Fatalf("a stalled body: %q %v", status, err)
	}
}
