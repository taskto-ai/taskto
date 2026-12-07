package nodes

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestAnIssueThatSpansALossAndItsRestoreIsNotHandedOutStale(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	step := e.pause("home-issue-row-read")
	type result struct {
		secret []byte
		err    error
	}
	done := make(chan result, 1)
	go func() {
		g, err := e.s.BrowserRouteGrant(t.Context(), 1, node, homeTestUID, false)
		done <- result{g.Secret, err}
	}()
	e.wait(step)
	e.loseLastWorkspace(node)
	e.restoreWorkspace(node, 1)
	e.s.Recheck(1)
	e.s.Recheck(1)
	e.tunnel(1, node)
	e.resume("home-issue-row-read", step)
	r := <-done
	if r.err != nil {
		t.Fatal(r.err)
	}
	if _, status := e.openOrigin(r.secret); status != int(homeStatusOK) {
		t.Fatalf("the grant an issue spanning a loss returned was refused at its first open: %d", status)
	}
	e.origin.next(t)
}

func TestAMembershipRecheckWaitsForTheStreamsOfTheGrantItEnds(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	st := e.holdStream(1, nil)
	e.loseLastWorkspace(node)
	done := make(chan struct{})
	go func() { e.s.Recheck(1); close(done) }()
	eventually(t, "the grant to end", func() bool { _, ok := e.s.home.nodeOf(1); return !ok })
	select {
	case <-done:
		t.Fatal("the recheck returned while a stream of the grant it ended was still registered")
	case <-time.After(200 * time.Millisecond):
	}
	e.s.home.leave(st)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the recheck did not return after the stream left")
	}
}

func TestAGrantWhoseOnlyUserCountMovedIsRefusedAtTheOpen(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	g := e.grant(1, node)
	mustExec(t, e.d, `UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=1`)
	if _, status := e.openOrigin(g.Secret); status != int(homeStatusOff) {
		t.Fatalf("a grant from before the user's count moved was not refused: %d", status)
	}
}

func TestAGrantWhoseOnlyUserCountMovedIsEndedByTheRecheck(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	mustExec(t, e.d, `UPDATE users SET node_loss_epoch=node_loss_epoch+1 WHERE id=1`)
	e.s.Recheck(1)
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("a grant from before the user's count moved survived the recheck")
	}
}

func TestARestoredLiveRowAtNewerCountsEndsTheGrantAtTheRecheck(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	e.loseLastWorkspace(node)
	e.restoreWorkspace(node, 1)
	e.s.Recheck(1)
	if _, ok := e.s.home.nodeOf(1); ok {
		t.Fatal("a grant survived a loss that was restored before the recheck read the row")
	}
}

func TestThePeriodicCheckEndsAStreamWhoseRowCameBackAtNewerCounts(t *testing.T) {
	e := newHomeEnv(t)
	e.s.home.recheck = 10 * time.Millisecond
	g, node, rs := e.routed(1)
	e.loseLastWorkspace(node)
	e.restoreWorkspace(node, 1)
	e.wentOff(g, rs)
}

func TestARenewalInstalledWhileTheOldGrantsCheckIsInFlightSurvivesIt(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	e.loseLastWorkspace(node)
	e.restoreWorkspace(node, 1)
	var hold atomic.Bool
	inCheck, releaseCheck := make(chan struct{}), make(chan struct{})
	e.s.home.row = func(_ context.Context, n, u int64) (string, lossEpochs, error) {
		identity, epochs := e.identity(u), e.epochs(n, u)
		if hold.CompareAndSwap(true, false) {
			close(inCheck)
			<-releaseCheck
		}
		return identity, epochs, nil
	}
	hold.Store(true)
	done := make(chan struct{})
	go func() { e.s.Recheck(1); close(done) }()
	<-inCheck
	renewed, err := e.s.HomeRenew(t.Context(), 1, node, homeTestUID)
	if err != nil {
		t.Fatal(err)
	}
	close(releaseCheck)
	<-done
	e.tunnel(1, node)
	if _, status := e.openOrigin(renewed.Secret); status != int(homeStatusOK) {
		t.Fatalf("a recheck of the grant it had read ended the renewal installed meanwhile: %d", status)
	}
}

func TestAStreamThatPassedItsRowCheckDoesNotUseATunnelPublishedAfterTheRestore(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g := e.grant(1, node)
	step := e.pause("home-row-checked")
	c := e.dial()
	_, _ = c.Write(homePreface(g.Secret, e.origin.port(), "127.0.0.1"))
	e.wait(step)
	e.loseLastWorkspace(node)
	e.s.EndNodes([]int64{node})
	e.restoreWorkspace(node, 1)
	e.tunnel(1, node)
	e.resume("home-row-checked", step)
	if status := readStatus(t, c); status == int(homeStatusOK) {
		t.Fatal("a stream from before the loss was routed through a tunnel published after the restore")
	}
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked for a stream whose grant was from before the loss")
	}
}

func TestAReuseThatSpansALossAndItsRestoreIsNotReportedReusable(t *testing.T) {
	e := newHomeEnv(t)
	node := e.node(1, 1)
	e.grant(1, node)
	step := e.pause("home-issue-row-read")
	done := make(chan error, 1)
	go func() { _, err := e.s.HomeGrant(t.Context(), 1, node, homeTestUID); done <- err }()
	e.wait(step)
	e.loseLastWorkspace(node)
	e.restoreWorkspace(node, 1)
	e.resume("home-issue-row-read", step)
	if err := <-done; err == nil {
		t.Fatal("a grant from before the loss was reported reusable after the access came back")
	}
}
