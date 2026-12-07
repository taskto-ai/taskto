package nodes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestThePrefaceBytesAreFixedAndTheHostIsBare(t *testing.T) {
	secret := bytes.Repeat([]byte{7}, 32)
	want := append([]byte("TTHR\x01"), secret...)
	want = append(want, 0x01, 0xbb, 11)
	want = append(want, "example.com"...)
	if got := homePreface(secret, 443, "example.com"); !bytes.Equal(got, want) {
		t.Fatalf("fixture drifted: %x", got)
	}
	for _, tc := range []struct{ host, target string }{{"example.com", "example.com:443"}, {"2001:db8::1", "[2001:db8::1]:443"}, {"192.0.2.7", "192.0.2.7:443"}} {
		a, b := net.Pipe()
		go func() {
			_, _ = a.Write(append([]byte("TTHR\x01"), append(secret, append([]byte{0x01, 0xbb, byte(len(tc.host) & 0xff)}, tc.host...)...)...))
			_ = a.Close()
		}()
		hash, target, ok := readHomePreface(b)
		if !ok || target != tc.target || hash != sha256.Sum256(secret) {
			t.Errorf("%s: %v %q", tc.host, ok, target)
		}
	}
	a, b := net.Pipe()
	go func() { _, _ = a.Write(homePreface(secret, 443, "[2001:db8::1]")); _ = a.Close() }()
	if _, _, ok := readHomePreface(b); ok {
		t.Error("a bracketed host was accepted")
	}
}

func TestAMalformedPrefaceIsOffAndOpensNothing(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	good := homePreface(g.Secret, e.origin.port(), "127.0.0.1")
	flip := func(i int, v byte) []byte { b := append([]byte(nil), good...); b[i] = v; return b }
	port := func(p int) []byte { return homePreface(g.Secret, p, "127.0.0.1") }
	for name, data := range map[string][]byte{
		"short":         good[:20],
		"magic":         flip(0, 'X'),
		"version":       flip(4, 2),
		"host length 0": flip(39, 0),
		"host short":    flip(39, 120),
		"port 0":        port(0),
		"bad host":      homePreface(g.Secret, 443, "a b"),
		"bracketed":     homePreface(g.Secret, 443, "[::1]"),
		"long host":     homePreface(g.Secret, 443, strings.Repeat("a", 254)),
	} {
		c := e.dial()
		_, _ = c.Write(data)
		if name == "short" || name == "host short" {
			_ = c.(*net.TCPConn).CloseWrite()
		}
		if got := readStatus(t, c); got != int(homeStatusOff) {
			t.Errorf("%s: status %d", name, got)
		}
	}
	e.origin.seesNothing(t)
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked")
	}
}

func TestEarlyBytesAfterThePrefaceAreNotReadBeforeTheStatus(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	c := e.dial()
	_, _ = c.Write(append(homePreface(g.Secret, e.origin.port(), "127.0.0.1"), "early"...))
	if readStatus(t, c) != 0 {
		t.Fatal("not opened")
	}
	o := e.origin.next(t)
	_ = o.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	buf := make([]byte, 16)
	n, _ := o.Read(buf)
	if string(buf[:n]) != "early" {
		t.Fatalf("the origin read %q", buf[:n])
	}
}

func TestWithNoGrantOrAnUnknownSecretEveryoneIsOffAndTheDatabaseIsNotRead(t *testing.T) {
	e := newHomeEnv(t)
	var reads atomic.Int64
	e.s.home.row = func(context.Context, int64, int64) (string, lossEpochs, error) {
		reads.Add(1)
		return "", lossEpochs{}, ErrRefused
	}
	for _, secret := range [][]byte{bytes.Repeat([]byte{1}, 32), make([]byte, 32)} {
		if _, status := e.openOrigin(secret); status != int(homeStatusOff) {
			t.Fatalf("status %d", status)
		}
	}
	if reads.Load() != 0 || e.asked.Load() != 0 {
		t.Fatalf("reads %d asked %d", reads.Load(), e.asked.Load())
	}
}

func TestARoutedStreamCarriesBytesBothWaysAndHalfCloses(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	c, origin := e.stream(g.Secret)
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, origin, 4); got != "ping" {
		t.Fatalf("origin read %q", got)
	}
	if _, err := origin.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, c, 4); got != "pong" {
		t.Fatalf("browser read %q", got)
	}
	_ = c.(*net.TCPConn).CloseWrite()
	_ = origin.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := origin.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the origin did not see the half-close: %v", err)
	}
	if _, err := origin.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	if got := readN(t, c, 4); got != "tail" {
		t.Fatalf("browser read %q after its half-close", got)
	}
	_ = origin.Close()
	if !ended(t, c) {
		t.Fatal("the stream did not end when both directions were done")
	}
	eventually(t, "the stream to leave", func() bool { return e.s.home.openCount(1) == 0 })
}

func (m *homeRoute) openCount(user int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open[user]
}

func TestAnotherUidWithAValidSecretIsOffAndTheNodeIsNotAsked(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	var reads atomic.Int64
	e.s.home.row = func(context.Context, int64, int64) (string, lossEpochs, error) {
		reads.Add(1)
		return e.identity(1), e.epochs(node, 1), nil
	}
	e.uid.Store(homeTestUID + 1)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("status %d", status)
	}
	if reads.Load() != 0 || e.asked.Load() != 0 {
		t.Fatalf("reads %d asked %d", reads.Load(), e.asked.Load())
	}
	e.uid.Store(homeTestUID)
	if _, status := e.openOrigin(g.Secret); status != 0 {
		t.Fatalf("the right uid got %d", status)
	}
}

func TestAGrantNamesItsNodeAndItsPerson(t *testing.T) {
	e := newHomeEnv(t)
	a, b := e.node(1, 1), e.node(2, 2)
	var askedA, askedB atomic.Int64
	wrap := func(n *atomic.Int64) func(http.Handler) http.Handler {
		return func(h http.Handler) http.Handler { return countingHandler{next: h, asked: n} }
	}
	e.tunnelWith(1, a, wrap(&askedA), nil)
	e.tunnelWith(2, b, wrap(&askedB), nil)
	gb, err := e.s.HomeGrant(t.Context(), 2, b, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := e.openOrigin(gb.Secret); status != 0 {
		t.Fatalf("status %d", status)
	}
	if askedA.Load() != 0 || askedB.Load() != 1 {
		t.Fatalf("A asked %d, B asked %d", askedA.Load(), askedB.Load())
	}
}

func TestIssuingAGrantNeedsTheCallersOwnLiveNodeAndAWorkerUID(t *testing.T) {
	e := newHomeEnv(t)
	a, b := e.node(1, 1), e.node(2, 2)
	if _, err := e.s.HomeGrant(t.Context(), 1, b, homeTestUID); err == nil {
		t.Error("another person's node was granted")
	}
	if _, err := e.s.HomeGrant(t.Context(), 1, a, 0); err == nil {
		t.Error("a missing worker uid was granted")
	}
	if _, err := e.s.HomeGrant(t.Context(), 1, a+99, homeTestUID); err == nil {
		t.Error("a missing node was granted")
	}
	if _, err := e.s.HomeGrant(t.Context(), 1, a, homeTestUID); err != nil {
		t.Fatal(err)
	}
}

func TestRepeatAndConcurrentIssuesShareOneSecretAndAChangeReplacesIt(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	var wg sync.WaitGroup
	var withSecret atomic.Int64
	prints := make(chan [32]byte, 16)
	for range 16 {
		wg.Go(func() {
			g, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID)
			if err != nil {
				t.Error(err)
				return
			}
			if g.Secret != nil {
				withSecret.Add(1)
			}
			prints <- g.Fingerprint
		})
	}
	wg.Wait()
	close(prints)
	first := <-prints
	for p := range prints {
		if p != first {
			t.Fatal("two secrets for one browser")
		}
	}
	if withSecret.Load() != 1 {
		t.Fatalf("%d callers got the secret", withSecret.Load())
	}
	renewed, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID)
	if err != nil || renewed.Secret == nil || renewed.Fingerprint == first {
		t.Fatalf("renew: %v", err)
	}
	other, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID+1)
	if err != nil || other.Secret == nil || other.Fingerprint == renewed.Fingerprint {
		t.Fatalf("a different uid reused the grant: %v", err)
	}
}

func TestAGrantIssuedBeforeALossDoesNotServeAfterTheAccessCameBack(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	mustExec(t, e.d, `DELETE FROM node_workspaces WHERE node_id=?`, node)
	mustExec(t, e.d, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, node)
	mustExec(t, e.d, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,?)`, node, 1, 1)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("a grant from before the loss served after it: %d", status)
	}
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked for a stream whose grant was from before the loss")
	}
	e.tunnel(1, node)
	renewed, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := e.openOrigin(renewed.Secret); status != int(homeStatusOK) {
		t.Fatalf("a grant issued after the loss got %d", status)
	}
	e.origin.next(t)
}

func TestAGrantWhoseEpochsMovedIsReplacedRatherThanReportedReusable(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	mustExec(t, e.d, `DELETE FROM node_workspaces WHERE node_id=?`, node)
	mustExec(t, e.d, `UPDATE nodes SET loss_epoch=loss_epoch+1 WHERE id=?`, node)
	mustExec(t, e.d, `INSERT INTO node_workspaces(node_id,workspace_id,user_id) VALUES(?,?,?)`, node, 1, 1)
	again, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Secret == nil || again.Fingerprint == g.Fingerprint {
		t.Fatalf("a grant whose epochs moved was reported reusable: %+v", again)
	}
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("the old secret got %d", status)
	}
	e.tunnel(1, node)
	if _, status := e.openOrigin(again.Secret); status != int(homeStatusOK) {
		t.Fatalf("the replacement got %d", status)
	}
	e.origin.next(t)
}

func TestARevokeBetweenTheRowReadAndTheInstallRefusesTheIssue(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	p := e.pause("home-issue-row-read")
	result := make(chan error, 1)
	go func() { _, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID); result <- err }()
	e.wait(p)
	e.s.RevokeHome(1)
	e.resume("home-issue-row-read", p)
	if err := <-result; err == nil {
		t.Fatal("a secret was handed out after the revoke")
	}
	if !e.idle() {
		t.Fatal("a grant is installed")
	}
}

func TestAStaleExpiryCallbackLeavesTheReplacement(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	old := e.grant(1, node)
	e.s.home.mu.Lock()
	oldGrant := e.s.home.byUser[1]
	e.s.home.mu.Unlock()
	renewed, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	e.s.expireHome(oldGrant)
	if _, status := e.openOrigin(renewed.Secret); status != 0 {
		t.Fatalf("the replacement was removed: %d", status)
	}
	if _, status := e.openOrigin(old.Secret); status != int(homeStatusOff) {
		t.Fatalf("the old secret still works: %d", status)
	}
}

func TestAPrefaceThatArrivesAfterExpiryIsOff(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	e.s.home.mu.Lock()
	e.s.home.byUser[1].expires = e.clock.clock().now().Add(-time.Second)
	e.s.home.mu.Unlock()
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("status %d", status)
	}
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked")
	}
}

func TestAPersonsStreamCapCountsStreamsOfAGrantThatIsLeaving(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	first := e.grant(1, node)
	e.s.home.mu.Lock()
	old := e.s.home.byUser[1]
	var fakes []*homeSession
	for range homeMaxUserStreams {
		a, _ := net.Pipe()
		st := &homeSession{g: old, conn: a}
		st.ctx, st.cancel = context.WithCancel(t.Context())
		st.pr, st.pw = io.Pipe()
		old.streams[st] = struct{}{}
		fakes = append(fakes, st)
		e.s.home.open[1]++
	}
	e.s.home.mu.Unlock()
	_ = first
	t.Cleanup(func() {
		for _, st := range fakes {
			e.s.home.leave(st)
		}
	})
	e.s.home.retire(old)
	renewed, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	if _, status := e.openOrigin(renewed.Secret); status != int(homeStatusBusy) {
		t.Fatalf("a 33rd stream got status %d", status)
	}
}

func TestTheThirtyThirdStreamIsBusy(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	for range homeMaxUserStreams {
		if _, status := e.openOrigin(g.Secret); status != 0 {
			t.Fatalf("status %d", status)
		}
	}
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusBusy) {
		t.Fatalf("status %d", status)
	}
}

func TestACounterHasOnlyNumbers(t *testing.T) {
	typ := reflect.TypeOf(homeGrantCounters{})
	for i := range typ.NumField() {
		if typ.Field(i).Type != reflect.TypeOf(atomic.Uint64{}) {
			t.Errorf("%s is not a number", typ.Field(i).Name)
		}
	}
}

func TestAnExpiredGrantWhoseTimerHasNotRunIsReplacedNotReused(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	first := e.grant(1, node)
	e.s.home.mu.Lock()
	e.s.home.byUser[1].expires = e.clock.clock().now().Add(-time.Second)
	e.s.home.mu.Unlock()
	again, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID)
	if err != nil || again.Secret == nil || again.Fingerprint == first.Fingerprint {
		t.Fatalf("an expired grant was reused: %v", err)
	}
}

func TestRenewingWaitsForTheOldGrantsStreamsToLeave(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	e.s.home.mu.Lock()
	old := e.s.home.byUser[1]
	a, _ := net.Pipe()
	st := &homeSession{g: old, conn: a}
	st.ctx, st.cancel = context.WithCancel(t.Context())
	st.pr, st.pw = io.Pipe()
	old.streams[st] = struct{}{}
	e.s.home.open[1]++
	e.s.home.mu.Unlock()
	t.Cleanup(func() { e.s.home.leave(st) })
	returned := make(chan error, 1)
	go func() { _, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID); returned <- err }()
	select {
	case err := <-returned:
		t.Fatalf("the renew returned (%v) while the old stream was still there", err)
	case <-time.After(300 * time.Millisecond):
	}
	e.s.home.leave(st)
	if err := <-returned; err != nil {
		t.Fatal(err)
	}
}
