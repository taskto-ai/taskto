package oauthbrokerclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/oauthbroker"
	"taskto.ai/taskto/internal/oauthhandoff"
)

type wireProvider struct {
	refresh func(string) ([]byte, error)
}

func (wireProvider) AuthorizationURL(string, string) string { return "https://accounts.google.com/x" }
func (wireProvider) Exchange(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("unused")
}
func (p wireProvider) Refresh(_ context.Context, token string) ([]byte, error) {
	return p.refresh(token)
}

func clientToHandler(t *testing.T, p wireProvider) *Client {
	t.Helper()
	store, err := oauthhandoff.New(4, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	h := oauthbroker.New(store, p)
	c, err := New("https://broker.example", egress.Any)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result(), nil
	})
	return c
}

func TestClientAndBrokerAgreeOnRefresh(t *testing.T) {
	var got string
	c := clientToHandler(t, wireProvider{refresh: func(token string) ([]byte, error) {
		got = token
		return []byte(`{"access_token":"access","refresh_token":"` + token + `","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`), nil
	}})
	tokens, err := c.Refresh(context.Background(), refreshCredential)
	if err != nil || got != refreshCredential || tokens.AccessToken != "access" || tokens.RefreshToken != refreshCredential {
		t.Fatalf("refresh: %v", err)
	}
}

func TestClientSeesARefusedGrantFromTheBroker(t *testing.T) {
	c := clientToHandler(t, wireProvider{refresh: func(string) ([]byte, error) { return nil, oauthbroker.ErrGoogleGrantRefused }})
	if _, err := c.Refresh(context.Background(), refreshCredential); !errors.Is(err, ErrGrantRefused) {
		t.Fatal(err)
	}
	c = clientToHandler(t, wireProvider{refresh: func(string) ([]byte, error) { return nil, errors.New("upstream") }})
	if _, err := c.Refresh(context.Background(), refreshCredential); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}
