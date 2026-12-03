package oauthbrokerclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/oauthbroker"
	"taskto.ai/taskto/internal/oauthhandoff"
)

type calls struct {
	n       atomic.Int32
	headers []string
	status  int
}

func recording(t *testing.T, source CredentialSource) (*Client, *calls) {
	t.Helper()
	c, err := New("https://broker.example", egress.Any, source)
	if err != nil {
		t.Fatal(err)
	}
	rec := &calls{status: 400}
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		rec.n.Add(1)
		rec.headers = append(rec.headers, r.Header.Get("Authorization"))
		return &http.Response{StatusCode: rec.status, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})
	return c, rec
}

func allThree(c *Client) map[string]error {
	poll := strings.Repeat("A", 43)
	_, start := c.Start(context.Background())
	_, result := c.Result(context.Background(), poll)
	_, refresh := c.Refresh(context.Background(), "refresh-token")
	return map[string]error{"start": start, "result": result, "refresh": refresh}
}

func TestEveryCallCarriesTheCredentialAndNoCallIsMadeWithoutOne(t *testing.T) {
	c, rec := recording(t, staticCredential)
	allThree(c)
	if rec.n.Load() != 3 {
		t.Fatalf("%d requests", rec.n.Load())
	}
	for _, h := range rec.headers {
		if h != "Bearer client-one."+testSecret {
			t.Fatalf("authorization %q", h)
		}
	}
	broken := map[string]CredentialSource{
		"no source":    nil,
		"source fails": func(context.Context) (string, error) { return "", errors.New("unavailable") },
		"source fails with a value": func(context.Context) (string, error) {
			return "client-one." + testSecret, errors.New("unavailable")
		},
		"empty":            func(context.Context) (string, error) { return "", nil },
		"no dot":           func(context.Context) (string, error) { return testSecret, nil },
		"short secret":     func(context.Context) (string, error) { return "client-one.short", nil },
		"bad id":           func(context.Context) (string, error) { return "Client." + testSecret, nil },
		"padded":           func(context.Context) (string, error) { return "client-one." + testSecret + "\n", nil },
		"header injection": func(context.Context) (string, error) { return "client-one." + testSecret + "\r\nX: y", nil },
	}
	for name, source := range broken {
		c, rec := recording(t, source)
		for route, err := range allThree(c) {
			if !errors.Is(err, ErrNoCredential) {
				t.Fatalf("%s, %s: %v", name, route, err)
			}
		}
		if rec.n.Load() != 0 {
			t.Fatalf("%s: %d requests were made", name, rec.n.Load())
		}
	}
}

func TestTheBrokersRefusalIsItsOwnErrorOnEveryCall(t *testing.T) {
	c, rec := recording(t, staticCredential)
	rec.status = http.StatusUnauthorized
	for route, err := range allThree(c) {
		if !errors.Is(err, ErrCredentialRefused) || errors.Is(err, ErrUnavailable) {
			t.Fatalf("%s: %v", route, err)
		}
	}
}

func TestTheCredentialIsReadAgainForEachCall(t *testing.T) {
	current := "first." + testSecret
	var present atomic.Bool
	present.Store(true)
	c, rec := recording(t, func(context.Context) (string, error) {
		if !present.Load() {
			return "", errors.New("removed")
		}
		return current, nil
	})
	_, _ = c.Start(context.Background())
	current = "second." + testSecret
	_, _ = c.Start(context.Background())
	present.Store(false)
	if _, err := c.Start(context.Background()); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("a removed credential: %v", err)
	}
	if rec.n.Load() != 2 || rec.headers[0] != "Bearer first."+testSecret || rec.headers[1] != "Bearer second."+testSecret {
		t.Fatalf("%d requests, headers %v", rec.n.Load(), rec.headers)
	}
}

func TestARedirectIsNeverFollowedWithTheCredential(t *testing.T) {
	var seen atomic.Int32
	var auth []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		auth = append(auth, r.Header.Get("Authorization"))
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	c, err := New("https://"+u.Host, egress.Any, staticCredential)
	if err != nil {
		t.Fatal(err)
	}
	c.http.Transport = srv.Client().Transport
	for route, err := range allThree(c) {
		if err == nil {
			t.Fatalf("%s: a redirect was taken for an answer", route)
		}
	}
	if seen.Load() != 3 {
		t.Fatalf("the server saw %d requests for 3 calls: a redirect was followed", seen.Load())
	}
}

func TestTheDocumentedIssuanceWorksAgainstTheRealBroker(t *testing.T) {
	store, err := oauthhandoff.New(4, 60_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	instances, err := oauthbroker.ParseInstances([]byte("# one\nclient-one " + brokercred.DigestHex(testSecret) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	h := oauthbroker.NewWithOptions(store, wireProvider{refresh: func(string) ([]byte, error) {
		return []byte(`{"access_token":"a","refresh_token":"r","token_type":"Bearer","expires_at":"2027-01-01T00:00:00Z"}`), nil
	}}, oauthbroker.Options{Instances: instances})
	asked := func(credential string) error {
		c, err := New("https://broker.example", egress.Any, func(context.Context) (string, error) { return credential, nil })
		if err != nil {
			t.Fatal(err)
		}
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w.Result(), nil
		})
		_, err = c.Refresh(context.Background(), "refresh-token")
		return err
	}
	if err := asked("client-one." + testSecret); err != nil {
		t.Fatalf("the credential as issued: %v", err)
	}
	for name, credential := range map[string]string{
		"the stored digest as the secret": "client-one." + brokercred.DigestHex(testSecret),
		"another id":                      "client-two." + testSecret,
		"another secret":                  "client-one." + strings.Repeat("z", 40),
	} {
		if err := asked(credential); !errors.Is(err, ErrCredentialRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
