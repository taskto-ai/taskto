package nodes

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func serveNodeWithPin(conn net.Conn) error {
	return serveNodeWithPinHook(conn, nil, linkLimits{}, nodeWorkerAPI(nil))
}

func serveNodeWithPinHook(conn net.Conn, hook func(*NodeLink), limits linkLimits, api http.Handler) error {
	account, _, err := readPinFrame(conn, pinCompleteWithin)
	if err != nil {
		_ = conn.Close()
		return err
	}
	return serveNodeTunnels(context.Background(), conn, requireIdentity(account, api), hook, limits)
}

func writeSlowly(c net.Conn, data []byte, gap time.Duration) {
	for i := range data {
		_, _ = c.Write(data[i : i+1])
		time.Sleep(gap)
	}
}

func TestThePinFrameCarriesExactlyThePairedAccountAndNothingElseIsAccepted(t *testing.T) {
	good := encodePinFrame(testAccount, testMark)
	if len(good) != pinFrameLen {
		t.Fatalf("a frame of %d bytes", len(good))
	}
	mutate := func(f func(frame []byte)) []byte {
		frame := append([]byte(nil), good...)
		f(frame)
		return frame
	}
	for name, frame := range map[string][]byte{
		"another marker":       mutate(func(f []byte) { f[0] ^= 1 }),
		"the last marker byte": mutate(func(f []byte) { f[len(pinMarker)-1] ^= 1 }),
		"another version":      mutate(func(f []byte) { f[len(pinMarker)] = pinVersion + 1 }),
		"user zero":            mutate(func(f []byte) { clear(f[len(pinMarker)+1 : len(pinMarker)+9]) }),
		"user with the high bit": mutate(func(f []byte) {
			f[len(pinMarker)+1] = 0x80
		}),
		"identity in capitals": mutate(func(f []byte) { f[pinMark-1] = 'F' }),
		"identity not hex":     mutate(func(f []byte) { f[pinMark-1] = 'g' }),
		"identity with a zero": mutate(func(f []byte) { f[pinMark-1] = 0 }),
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			go func() { _, _ = a.Write(frame) }()
			if account, _, err := readPinFrame(b, time.Second); err == nil {
				t.Fatalf("accepted %+v", account)
			}
		})
	}
	a, b := net.Pipe()
	go func() { _, _ = a.Write(good) }()
	if account, mark, err := readPinFrame(b, time.Second); err != nil || account != testAccount || mark != testMark {
		t.Fatalf("the good frame: %+v %s %v", account, mark, err)
	}
}

func TestThePinMayBeLateAndSlowButOnceStartedItMustFinish(t *testing.T) {
	good := encodePinFrame(testAccount, testMark)
	t.Run("a late first byte", func(t *testing.T) {
		a, b := net.Pipe()
		go func() { time.Sleep(300 * time.Millisecond); _, _ = a.Write(good) }()
		if account, _, err := readPinFrame(b, 100*time.Millisecond); err != nil || account != testAccount {
			t.Fatalf("%+v %v", account, err)
		}
	})
	t.Run("one byte at a time", func(t *testing.T) {
		a, b := tcpPair(t)
		go writeSlowly(a, good, time.Millisecond)
		if account, _, err := readPinFrame(b, 5*time.Second); err != nil || account != testAccount {
			t.Fatalf("%+v %v", account, err)
		}
	})
	t.Run("a stall after the first byte", func(t *testing.T) {
		a, b := net.Pipe()
		go func() { _, _ = a.Write(good[:5]) }()
		start := time.Now()
		if _, _, err := readPinFrame(b, 150*time.Millisecond); err == nil || time.Since(start) > 3*time.Second {
			t.Fatalf("%v after %v", err, time.Since(start))
		}
	})
	t.Run("a close after part of it", func(t *testing.T) {
		a, b := net.Pipe()
		go func() { _, _ = a.Write(good[:5]); _ = a.Close() }()
		if _, _, err := readPinFrame(b, time.Second); err == nil {
			t.Fatal("a short frame was accepted")
		}
	})
	t.Run("a close before anything", func(t *testing.T) {
		a, b := net.Pipe()
		_ = a.Close()
		if _, _, err := readPinFrame(b, time.Second); err == nil {
			t.Fatal("no frame was accepted")
		}
	})
}

func TestThePinIsFollowedDirectlyByTheGatesFrames(t *testing.T) {
	a, b := tcpPair(t)
	go func() { _ = serveNodeWithPin(b) }()
	if _, err := a.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	framed := newGateHarness(t, a).tunnel(1)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return framed, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cc, err := tr.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	req.Header.Set(IdentityHeader, testAccount.Identity)
	resp, err := cc.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("%v %v", resp, err)
	}
	_ = resp.Body.Close()
}

func TestTheNodeServesOnlyForThePairedIdentityOnEveryPath(t *testing.T) {
	calls := 0
	h := requireIdentity(testAccount, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	other := strings.Repeat("fedcba98", 4)
	for name, values := range map[string][]string{
		"none":                    {},
		"empty":                   {""},
		"another identity":        {other},
		"a prefix":                {testAccount.Identity[:31]},
		"a longer value":          {testAccount.Identity + "0"},
		"in capitals":             {strings.ToUpper(testAccount.Identity)},
		"with a space":            {testAccount.Identity + " "},
		"twice, the same":         {testAccount.Identity, testAccount.Identity},
		"twice, right then wrong": {testAccount.Identity, other},
		"twice, wrong then right": {other, testAccount.Identity},
	} {
		for _, path := range []string{"/health", "/turns", "/browser/users/7", "/"} {
			t.Run(name+" "+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				for _, v := range values {
					req.Header.Add(IdentityHeader, v)
				}
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)
				if rec.Code != http.StatusNotFound || rec.Body.Len() != 0 || calls != 0 {
					t.Fatalf("%d %q, %d calls", rec.Code, rec.Body, calls)
				}
			})
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set(IdentityHeader, testAccount.Identity)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if calls != 1 {
		t.Fatalf("the paired identity reached the handler %d times", calls)
	}
}

func TestTheNodesWorkerIsBehindTheIdentityOverTheLink(t *testing.T) {
	a, b := tcpPair(t)
	go func() { _ = serveNodeWithPin(b) }()
	if _, err := a.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	framed := newGateHarness(t, a).tunnel(1)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return framed, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cc, err := tr.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	for name, identity := range map[string]string{"none": "", "another": strings.Repeat("fedcba98", 4)} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
		if identity != "" {
			req.Header.Set(IdentityHeader, identity)
		}
		resp, err := cc.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: %v %v", name, resp, err)
		}
		_ = resp.Body.Close()
	}
}

func TestAWorkerWithNoValidPinnedAccountServesNothing(t *testing.T) {
	calls := 0
	for name, account := range map[string]cliowner.Account{"none": {}, "no identity": {User: 7}, "no user": {Identity: testAccount.Identity}} {
		h := requireIdentity(account, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
		for _, value := range []string{"", account.Identity} {
			req := httptest.NewRequest(http.MethodGet, "/health", nil)
			req.Header.Set(IdentityHeader, value)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound || calls != 0 {
				t.Fatalf("%s with %q: %d, %d calls", name, value, rec.Code, calls)
			}
		}
	}
}

func TestOptionsAsteriskOverTheLinkIsBehindTheIdentityLikeEveryRequest(t *testing.T) {
	a, b := tcpPair(t)
	go func() { _ = serveNodeWithPin(b) }()
	if _, err := a.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	framed := newGateHarness(t, a).tunnel(1)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return framed, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cc, err := tr.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		identity string
		want     int
	}{
		{"no identity", "", http.StatusNotFound},
		{"another identity", strings.Repeat("fedcba98", 4), http.StatusNotFound},
		{"the paired one", testAccount.Identity, http.StatusBadRequest},
	} {
		name := c.name
		req, _ := http.NewRequestWithContext(ctx, http.MethodOptions, "http://node", nil)
		req.URL.Path = "*"
		if c.identity != "" {
			req.Header.Set(IdentityHeader, c.identity)
		}
		resp, err := cc.RoundTrip(req)
		if err != nil || resp.StatusCode != c.want {
			t.Fatalf("%s: %v %v", name, resp, err)
		}
		_ = resp.Body.Close()
	}
}
