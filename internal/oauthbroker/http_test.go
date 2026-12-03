package oauthbroker

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthhandoff"
)

type fakeProvider struct {
	mu               sync.Mutex
	state, challenge string
	calls            int
	fail             bool
	invalidURL       bool
}

func (f *fakeProvider) AuthorizationURL(state, challenge string) string {
	f.state, f.challenge = state, challenge
	if f.invalidURL {
		return "http://provider.example/authorize"
	}
	return "https://provider.example/authorize?state=" + state
}
func (f *fakeProvider) Exchange(_ context.Context, code, verifier string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	sum := sha256.Sum256([]byte(verifier))
	if code != "code" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge || f.fail {
		return nil, errors.New("private provider error")
	}
	return []byte(`{"access_token":"token"}`), nil
}
func request(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newRequest(method, path, strings.NewReader(body)))
	return w
}
func setup(t *testing.T) (*Handler, *fakeProvider, string) {
	t.Helper()
	s, err := oauthhandoff.New(10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{}
	h := NewWithOptions(s, p, Options{Instances: testInstances()})
	w := request(h, "POST", "/start", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var v struct {
		Poll             string `json:"poll"`
		AuthorizationURL string `json:"authorization_url"`
	}
	if json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Poll == "" || !strings.HasPrefix(v.AuthorizationURL, "https://") {
		t.Fatal(w.Body.String())
	}
	return h, p, v.Poll
}
func TestHandoff(t *testing.T) {
	h, p, poll := setup(t)
	body := `{"poll":"` + poll + `"}`
	if w := request(h, "POST", "/result", body); w.Code != 202 {
		t.Fatal(w.Code)
	}
	w := request(h, "GET", "/callback?state="+url.QueryEscape(p.state)+"&code=code", "")
	if w.Code != 200 || strings.Contains(w.Body.String(), "token") || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request(h, "GET", "/callback?state="+p.state+"&code=code", ""); w.Code != 400 || p.calls != 1 {
		t.Fatal(w.Code, p.calls)
	}
	if w = request(h, "POST", "/result", body); w.Code != 200 || w.Body.String() != `{"access_token":"token"}` {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = request(h, "POST", "/result", body); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
func TestFailureAndBounds(t *testing.T) {
	h, p, poll := setup(t)
	p.fail = true
	w := request(h, "GET", "/callback?state="+p.state+"&code=code", "")
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	w = request(h, "POST", "/result", `{"poll":"`+poll+`"}`)
	if w.Body.String() != `{"error":"authorization_failed"}` {
		t.Fatal(w.Body.String())
	}
	for _, tc := range []struct{ method, path, body string }{{"POST", "/start?redirect=https://evil.example", ""}, {"POST", "/start", "x"}, {"GET", "/callback?state=x&state=y&code=code", ""}, {"POST", "/result", strings.Repeat("x", 300)}, {"POST", "/result", `{"poll":"x","redirect":"x"}`}, {"GET", "/other", ""}} {
		if w = request(h, tc.method, tc.path, tc.body); w.Code < 400 {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
func TestConcurrentCallbackClaimsOnce(t *testing.T) {
	h, p, _ := setup(t)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); request(h, "GET", "/callback?state="+p.state+"&code=code", "") }()
	}
	wg.Wait()
	if p.calls != 1 {
		t.Fatal(p.calls)
	}
}

func TestStartRejectsUnknownLength(t *testing.T) {
	store, err := oauthhandoff.New(1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := NewWithOptions(store, &fakeProvider{}, Options{Instances: testInstances()})
	req := newRequest(http.MethodPost, "/start", strings.NewReader("data"))
	req.ContentLength = -1
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("unknown length accepted: %d", response.Code)
	}
	if w := request(h, http.MethodPost, "/start", ""); w.Code != http.StatusOK {
		t.Fatalf("empty start: %d", w.Code)
	}
}

func TestInvalidProviderURLReleasesTheHandoff(t *testing.T) {
	store, err := oauthhandoff.New(1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	provider := &fakeProvider{invalidURL: true}
	h := NewWithOptions(store, provider, Options{Instances: testInstances()})
	if w := request(h, http.MethodPost, "/start", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("invalid provider URL: %d", w.Code)
	}
	if w := request(h, http.MethodGet, "/callback?state="+provider.state+"&code=code", ""); w.Code != http.StatusBadRequest || provider.calls != 0 {
		t.Fatalf("discarded state accepted: %d, provider calls %d", w.Code, provider.calls)
	}
	provider.invalidURL = false
	if w := request(h, http.MethodPost, "/start", ""); w.Code != http.StatusOK {
		t.Fatalf("valid start after provider error: %d", w.Code)
	}
}

func TestOversizedCodeDoesNotReachProvider(t *testing.T) {
	h, p, poll := setup(t)
	w := request(h, "GET", "/callback?state="+p.state+"&code="+strings.Repeat("x", 4097), "")
	if w.Code != 200 || p.calls != 0 {
		t.Fatal(w.Code, p.calls)
	}
	w = request(h, "POST", "/result", `{"poll":"`+poll+`"}`)
	if w.Body.String() != `{"error":"authorization_failed"}` {
		t.Fatal(w.Body.String())
	}
}
