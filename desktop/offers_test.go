package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

const health = `{"status":"ok","version":"1.2.3","database":"ok","agent":"off","ready":true,"warming":[],"failed":[]}`

type answer struct {
	status     int
	kind, body string
}

func answering(t *testing.T, answers map[string]answer) (string, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization")+r.Header.Get("Cookie")+string(sent))
		mu.Unlock()
		reply, found := answers[r.URL.Path]
		if !found {
			reply = answers["*"]
		}
		if reply.status == http.StatusFound {
			w.Header().Set("Location", "/elsewhere")
		}
		w.Header().Set("Content-Type", reply.kind)
		w.WriteHeader(reply.status)
		_, _ = io.WriteString(w, reply.body)
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

var (
	webPage   = answer{http.StatusOK, "text/html; charset=utf-8", "<!doctype html>"}
	healthy   = answer{http.StatusOK, "application/json", health}
	noPairing = map[string]answer{"/healthz": healthy, "*": webPage}
)

func TestOnlyATasktoServerWithoutPairingIsSaidToOfferNone(t *testing.T) {
	for name, c := range map[string]struct {
		answers map[string]answer
		off     bool
	}{
		"pairing is off":           {noPairing, true},
		"pairing is on":            {map[string]answer{"/healthz": healthy, "/node/tunnel": {http.StatusNotFound, "application/json", `{"code":"not_found"}`}}, false},
		"another site":             {map[string]answer{"*": webPage}, false},
		"another site with health": {map[string]answer{"/healthz": {http.StatusOK, "application/json", `{"status":"ok"}`}, "*": webPage}, false},
		"a page that sends on":     {map[string]answer{"/healthz": healthy, "*": {http.StatusFound, "text/html", ""}}, false},
		"a proxy with no server":   {map[string]answer{"*": {http.StatusBadGateway, "text/html", ""}}, false},
	} {
		if server, _ := answering(t, c.answers); pairingIsOff(server) != c.off {
			t.Errorf("%s: want off=%v", name, c.off)
		}
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if pairingIsOff(gone.URL) {
		t.Error("a server that can't be reached is said to offer no pairing")
	}
}

func TestAskingWhetherAServerPairsSendsNothingPrivate(t *testing.T) {
	server, seen := answering(t, noPairing)
	pairingIsOff(server)
	if got := seen(); !slices.Equal(got, []string{"GET /node/tunnel ", "GET /healthz "}) {
		t.Fatalf("%q", got)
	}
}

func TestAServerThatOffersNoPairingNeverGetsTheCodeAndStillOpens(t *testing.T) {
	server, asked := answering(t, noPairing)
	panel, seen := says(t, `{"phrase":"one two three"}`)
	panel.pairingOff = pairingIsOff
	if err := panel.SetServer(server); err != nil {
		t.Fatal(err)
	}
	if off, err := panel.PairingOff(server); err != nil || !off {
		t.Fatalf("%v %v", off, err)
	}
	if _, err := panel.Pair(server, testCode); !errors.Is(err, errPairingOff) {
		t.Fatalf("%v", err)
	}
	panel.offer(pairLink{Server: server, Code: testCode})
	eventually(t, "the link was looked at", func() bool { return panel.Overview().Whose == whosePairingOff })
	if _, err := panel.AcceptPairing(panel.Overview().Offer); !errors.Is(err, errUnchecked) {
		t.Fatalf("a link: %v", err)
	}
	if seen() != "" || strings.Contains(strings.Join(asked(), "\n"), testCode) {
		t.Fatalf("the code left the app: %q %q", seen(), asked())
	}
	if panel.Overview().Server != server {
		t.Fatal("the address for the window was lost")
	}
}

func TestAnAddressThatIsNotOneIsNotAskedAboutPairing(t *testing.T) {
	panel, _ := says(t, "")
	panel.pairingOff = func(string) bool { t.Error("asked"); return true }
	if off, err := panel.PairingOff("http://a.example"); off || !errors.Is(err, errServer) {
		t.Fatalf("%v %v", off, err)
	}
}
