//go:build unix

package browser

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestATypedAddressOfTheServerIsRefusedBeforeABrowserStarts(t *testing.T) {
	m := NewManager(Config{Host: &fakeHost{log: t.TempDir() + "/log"}})
	t.Cleanup(m.Close)
	m.SetOwn(PublicAddress("https://tasks.example.com"))
	for _, a := range []Action{
		{Op: OpOpen, Browser: Personal, URL: "https://tasks.example.com/settings"},
		{Op: OpNavigate, Browser: Testing, Tab: "T1", URL: "http://tasks.example.com"},
	} {
		if _, err := m.Do(t.Context(), acct(1), a); !errors.Is(err, ErrOwnServer) {
			t.Errorf("%s: %v", a.Op, err)
		}
	}
	if st, err := m.Status(t.Context(), acct(1)); err != nil || st[Personal].Running || st[Testing].Running {
		t.Fatalf("%v %v", st, err)
	}
}

func TestTheWorkerLearnsTheServersAddressWithEachRequest(t *testing.T) {
	m := NewManager(Config{Host: &fakeHost{log: t.TempDir() + "/log"}})
	t.Cleanup(m.Close)
	srv := httptest.NewServer(NewHandler(m))
	t.Cleanup(srv.Close)
	remote := &Remote{http: &http.Client{}}
	remote.http.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Host = srv.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(r)
	})
	remote.SetOwn(PublicAddress("https://tasks.example.com"))
	if _, err := remote.Do(t.Context(), acct(1), Action{Op: OpOpen, Browser: Personal, URL: "https://tasks.example.com"}); !errors.Is(err, ErrOwnServer) {
		t.Fatalf("%v, own %v", err, m.Own())
	}
	remote.SetOwn(nil)
	if _, err := remote.Status(t.Context(), acct(1)); err != nil || len(m.Own()) != 0 {
		t.Fatalf("%v, own %v", err, m.Own())
	}
}

func TestAComputersBrowserStartsWithAFilterThatKnowsTheServer(t *testing.T) {
	_, m := filteredFixture(t)
	if err := m.Start(t.Context(), acct(1), Testing); err != nil {
		t.Fatal(err)
	}
	s, err := m.session(t.Context(), acct(1), Testing, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.SetOwn(PublicAddress("https://tasks.example.com"))
	for _, closer := range s.closers {
		if f, ok := closer.(*Filter); ok {
			if got := sendToFilter(t, f, connectRequest("tasks.example.com:443", f.credentials())); got.status != http.StatusForbidden {
				t.Fatalf("the server's address: %d", got.status)
			}
			return
		}
	}
	t.Fatal("the browser has no filter")
}
