package oauthbrokerclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/brokercred"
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
	instances, err := oauthbroker.ParseInstances([]byte("client-one " + brokercred.DigestHex(testSecret) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	h := oauthbroker.NewWithOptions(store, p, oauthbroker.Options{Instances: instances})
	c, err := New("https://broker.example", egress.Any, staticCredential)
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

func TestClientAndBrokerAgreeOnEveryTokenTheClientAccepts(t *testing.T) {
	for name, token := range map[string]string{
		"escaped by json html rules": strings.Repeat("&", 16<<10),
		"quotes":                     strings.Repeat(`"`, 16<<10),
		"plain":                      strings.Repeat("a", 16<<10),
	} {
		var got int
		c := clientToHandler(t, wireProvider{refresh: func(sent string) ([]byte, error) {
			got = len(sent)
			return []byte(`{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`), nil
		}})
		if _, err := c.Refresh(context.Background(), token); err != nil || got != len(token) {
			t.Fatalf("%s: %v, provider saw %d bytes", name, err, got)
		}
	}
}

func TestRefreshOfAStoredTokenIsNeverRefusedWithoutTheProvider(t *testing.T) {
	c, _ := New("https://broker.example", egress.Any, staticCredential)
	c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unreachable")
	})
	if _, err := c.Refresh(context.Background(), "not a token"); errors.Is(err, ErrGrantRefused) {
		t.Fatal("a local check was reported as a refused grant")
	}
}

const validPollForTest = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestResultRefusesATokenRefreshCouldNotSend(t *testing.T) {
	c, _ := New("https://broker.example", egress.Any, staticCredential)
	for name, refresh := range map[string]string{"space": "has space", "control": `has\nbreak`, "non ascii": "caf\u00e9", "too long": strings.Repeat("a", 16<<10+1)} {
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) {
			body := `{"access_token":"access","refresh_token":"` + refresh + `","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})
		if _, err := c.Result(context.Background(), validPollForTest); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
