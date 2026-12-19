package directory

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/egress"
)

func TestTheClientRefusesEndpointsItIsNotPinnedTo(t *testing.T) {
	if _, err := NewGoogle(egress.Any, Endpoints{Token: "http://a.example.test/token", Revoke: "http://a.example.test/revoke", API: "https://b.example.test"}); err == nil {
		t.Fatal("endpoints with two schemes were accepted")
	}
	if _, err := NewGoogle(egress.Any, Endpoints{Token: "https://user:pw@a.example.test/token", Revoke: "https://a.example.test/revoke", API: "https://a.example.test"}); err == nil {
		t.Fatal("an endpoint with credentials was accepted")
	}
	g, err := NewGoogle(egress.Any, DefaultEndpoints)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"https://evil.example.test/token", "https://evil.example.test/revoke", "http://oauth2.googleapis.com/token", "http://oauth2.googleapis.com/revoke", "https://user@oauth2.googleapis.com/token"} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, target, nil)
		if _, _, err := g.do(req); err == nil {
			t.Errorf("a request to %s went out", target)
		}
	}
}

func TestTheClientDoesNotFollowARedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	t.Cleanup(api.Close)
	g, err := NewGoogle(egress.Any, Endpoints{Token: api.URL + "/token", Revoke: api.URL + "/revoke", API: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Access(context.Background(), "id", "secret-secret", "refresh-refresh"); err == nil {
		t.Fatal("a redirect answered a token request")
	}
	if _, err := g.Users(context.Background(), "token"); err == nil {
		t.Fatal("a redirect answered a directory read")
	}
	if elsewhere.Load() != 0 {
		t.Fatal("a redirect was followed")
	}
}

func TestAReplyOverTheBodyCapIsRefused(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"users":[`))
		chunk := make([]byte, 1<<20)
		for i := range chunk {
			chunk[i] = ' '
		}
		for range 9 {
			_, _ = w.Write(chunk)
		}
		_, _ = w.Write([]byte(`]}`))
	}))
	t.Cleanup(api.Close)
	g, err := NewGoogle(egress.Any, Endpoints{Token: api.URL + "/token", Revoke: api.URL + "/revoke", API: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Users(context.Background(), "token"); err == nil {
		t.Fatal("a reply over the cap was read")
	}
}

func TestAPageTokenThatRepeatsEndsThePull(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"users":[{"id":"1","primaryEmail":"a@example.test"}],"nextPageToken":"same"}`))
	}))
	t.Cleanup(api.Close)
	g, err := NewGoogle(egress.Any, Endpoints{Token: api.URL + "/token", Revoke: api.URL + "/revoke", API: api.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Users(context.Background(), "token"); err == nil {
		t.Fatal("a listing that never ends was accepted")
	}
}
