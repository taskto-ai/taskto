package nodes

import (
	"strconv"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

type addressedBrowsers struct {
	tunnelBrowsers
	own atomic.Pointer[browser.Own]
}

func (b *addressedBrowsers) SetOwn(own browser.Own) { b.own.Store(&own) }

func TestABrowserOnAComputerIsToldTheServersAddress(t *testing.T) {
	s, d := setup(t)
	s.SetOwnAddresses(browser.PublicAddress("https://tasks.example.com"))
	n := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	fake := &addressedBrowsers{}
	joinBrowserTunnel(t, s, d, 1, n, fake)
	if _, err := remoteOf(t, s, 1, 1, n).Do(t.Context(), cliowner.Account{User: 1}, snapshot); err != nil {
		t.Fatal(err)
	}
	if own := fake.own.Load(); own == nil || !own.Covers("tasks.example.com", "443") {
		t.Fatalf("the computer was told %v", own)
	}
}

func TestARoutedBrowserCannotReachTheServerThroughTheComputer(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	e.s.SetOwnAddresses(browser.Own{"127.0.0.1:" + strconv.Itoa(e.origin.port())})
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusRefused) || e.asked.Load() != 0 {
		t.Fatalf("status %d after asking the computer %d times", status, e.asked.Load())
	}
	e.s.SetOwnAddresses(browser.PublicAddress("https://tasks.example.com"))
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("another address: status %d", status)
	}
}
