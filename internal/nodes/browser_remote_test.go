package nodes

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

type tunnelBrowsers struct {
	mu       sync.Mutex
	users    []int64
	calls    int
	entered  chan struct{}
	proceed  chan struct{}
	holdOnce sync.Once
}

func (b *tunnelBrowsers) seen() (int, []int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls, append([]int64(nil), b.users...)
}

func (b *tunnelBrowsers) Availability(context.Context) map[browser.Kind]bool { return nil }

func (b *tunnelBrowsers) Status(_ context.Context, a cliowner.Account) (map[browser.Kind]browser.State, error) {
	b.mu.Lock()
	b.calls++
	b.users = append(b.users, a.User)
	b.mu.Unlock()
	return map[browser.Kind]browser.State{browser.Personal: {Available: true}, browser.Testing: {Available: true}}, nil
}

func (b *tunnelBrowsers) Start(context.Context, cliowner.Account, browser.Kind, ...browser.StartOption) error {
	return nil
}

func (b *tunnelBrowsers) RouteUID(context.Context, cliowner.Account) (int, error) { return 0, nil }

func (b *tunnelBrowsers) Stop(context.Context, cliowner.Account, browser.Kind) error { return nil }

func (b *tunnelBrowsers) Do(ctx context.Context, a cliowner.Account, _ browser.Action, _ ...browser.StartOption) (browser.Result, error) {
	b.mu.Lock()
	b.calls++
	b.users = append(b.users, a.User)
	b.mu.Unlock()
	if b.entered != nil {
		b.holdOnce.Do(func() { close(b.entered) })
		select {
		case <-b.proceed:
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
	return browser.Result{Snapshot: "Title: from the computer"}, nil
}

func (b *tunnelBrowsers) OpenLive(context.Context, cliowner.Account, ...browser.StartOption) (io.ReadWriteCloser, error) {
	return nil, errors.New("no live view")
}

func (b *tunnelBrowsers) Forget(context.Context, cliowner.Account) error { return nil }

func userIdentity(t *testing.T, d *sql.DB, user int64) string {
	t.Helper()
	var identity string
	if err := d.QueryRow(`SELECT cli_identity FROM users WHERE id=?`, user).Scan(&identity); err != nil {
		t.Fatal(err)
	}
	return identity
}

func joinBrowserTunnel(t *testing.T, s *Service, d *sql.DB, user, node int64, b browser.Browsers) *Reservation {
	t.Helper()
	identity := userIdentity(t, d, user)
	h, err := browser.NewNodeHandler(b, cliowner.Account{User: user, Identity: identity}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/browser/", h)
	gate, nodeSide := tcpPair(t)
	go func() { _ = serveNodeLink(nodeSide, mux) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := s.reg.ReserveFor(node, user, identity, s.reg.Current(node))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Join(gate) || !res.SetClient(client) {
		t.Fatal("the reservation refused the tunnel")
	}
	return res
}

func remoteOf(t *testing.T, s *Service, user, workspace, node int64) browser.Browsers {
	t.Helper()
	r, err := s.BrowserRemote(t.Context(), user, workspace, node)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var snapshot = browser.Action{Op: browser.OpSnapshot, Browser: browser.Personal, Tab: "T1"}

func TestBrowserRemoteReachesTheSelectedComputerWithThePinnedAccount(t *testing.T) {
	s, d := setup(t)
	n := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, n); err != nil {
		t.Fatal(err)
	}
	fake := &tunnelBrowsers{}
	joinBrowserTunnel(t, s, d, 1, n, fake)
	r := remoteOf(t, s, 1, 1, n)
	res, err := r.Do(t.Context(), cliowner.Account{User: 1}, snapshot)
	if err != nil || res.Snapshot != "Title: from the computer" {
		t.Fatalf("%+v %v", res, err)
	}
	if calls, users := fake.seen(); calls != 1 || users[0] != 1 {
		t.Fatalf("calls %d for %v", calls, users)
	}
}

func TestAnotherPersonsComputerIsNeverReached(t *testing.T) {
	s, d := setup(t)
	mine := confirmed(t, s, 1, 1).ID
	theirs := confirmed(t, s, 2, 2).ID
	if err := choose(t, s, 1, mine); err != nil {
		t.Fatal(err)
	}
	mineFake, theirFake := &tunnelBrowsers{}, &tunnelBrowsers{}
	joinBrowserTunnel(t, s, d, 1, mine, mineFake)
	joinBrowserTunnel(t, s, d, 2, theirs, theirFake)
	if _, err := s.BrowserRemote(t.Context(), 1, 1, theirs); !errors.Is(err, errNodeOffline) {
		t.Fatalf("user 1 with user 2's node: %v", err)
	}
	if _, err := s.BrowserRemote(t.Context(), 2, 2, mine); !errors.Is(err, errNodeOffline) {
		t.Fatalf("user 2 with user 1's node: %v", err)
	}
	if _, chosen, err := s.BrowserNode(t.Context(), 2, 2); chosen || err != nil {
		t.Fatalf("user 2 has no choice: %v %v", chosen, err)
	}
	r := remoteOf(t, s, 1, 1, mine)
	if _, err := r.Do(t.Context(), cliowner.Account{User: 1}, snapshot); err != nil {
		t.Fatal(err)
	}
	if calls, _ := theirFake.seen(); calls != 0 {
		t.Fatal("another person's computer was asked")
	}
}

func TestAChoiceThatMovedBeforeTheSendSendsNothing(t *testing.T) {
	cases := map[string]func(s *Service, d *sql.DB, a, b int64){
		"another computer chosen": func(s *Service, _ *sql.DB, _, b int64) { _ = choose(t, s, 1, b) },
		"the grant removed": func(_ *Service, d *sql.DB, a, _ int64) {
			mustExec(t, d, `DELETE FROM node_workspaces WHERE node_id=?`, a)
		},
		"the server chosen":    func(s *Service, _ *sql.DB, _, _ int64) { _ = s.ChooseBrowserServer(t.Context(), 1) },
		"the computer removed": func(s *Service, _ *sql.DB, a, _ int64) { _ = s.Revoke(t.Context(), 1, a) },
	}
	for name, move := range cases {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			a := confirmed(t, s, 1, 1).ID
			b := confirmed(t, s, 1, 1).ID
			if err := choose(t, s, 1, a); err != nil {
				t.Fatal(err)
			}
			fake := &tunnelBrowsers{}
			joinBrowserTunnel(t, s, d, 1, a, fake)
			r := remoteOf(t, s, 1, 1, a)
			move(s, d, a, b)
			_, err := r.Do(t.Context(), cliowner.Account{User: 1}, snapshot)
			var w *browser.Withdrawn
			if !errors.As(err, &w) || w.Sent {
				t.Errorf("%v", err)
			}
			if calls, _ := fake.seen(); calls != 0 {
				t.Error("the computer was asked")
			}
		})
	}
}

var recoveryCodes = map[string]apierr.Code{
	"the grant removed":                               apierr.CodeNodeWorkspaceRemoved,
	"the person disabled":                             apierr.CodeNodeNotFound,
	"another computer chosen":                         apierr.CodeBrowserLocationMoved,
	"the server chosen and the computer chosen again": apierr.CodeBrowserLocationMoved,
	"another computer and back":                       apierr.CodeBrowserLocationMoved,
}

func TestAReplyAfterTheSelectionChangedIsDropped(t *testing.T) {
	cases := map[string]func(t *testing.T, s *Service, d *sql.DB, a, b int64){
		"the grant removed": func(t *testing.T, _ *Service, d *sql.DB, a, _ int64) {
			mustExec(t, d, `DELETE FROM node_workspaces WHERE node_id=?`, a)
		},
		"the computer removed": func(t *testing.T, s *Service, _ *sql.DB, a, _ int64) { _ = s.Revoke(t.Context(), 1, a) },
		"the person disabled": func(t *testing.T, _ *Service, d *sql.DB, _, _ int64) {
			mustExec(t, d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
		},
		"another computer chosen": func(t *testing.T, s *Service, _ *sql.DB, _, b int64) {
			if err := choose(t, s, 1, b); err != nil {
				t.Fatal(err)
			}
		},
		"the server chosen and the computer chosen again": func(t *testing.T, s *Service, _ *sql.DB, a, _ int64) {
			if err := s.ChooseBrowserServer(t.Context(), 1); err != nil {
				t.Fatal(err)
			}
			if err := choose(t, s, 1, a); err != nil {
				t.Fatal(err)
			}
		},
		"another computer and back": func(t *testing.T, s *Service, _ *sql.DB, a, b int64) {
			if err := choose(t, s, 1, b); err != nil {
				t.Fatal(err)
			}
			if err := choose(t, s, 1, a); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, move := range cases {
		t.Run(name, func(t *testing.T) {
			s, d := setup(t)
			a := confirmed(t, s, 1, 1).ID
			b := confirmed(t, s, 1, 1).ID
			if err := choose(t, s, 1, a); err != nil {
				t.Fatal(err)
			}
			fake := &tunnelBrowsers{entered: make(chan struct{}), proceed: make(chan struct{})}
			joinBrowserTunnel(t, s, d, 1, a, fake)
			r := remoteOf(t, s, 1, 1, a)
			type outcome struct {
				res browser.Result
				err error
			}
			done := make(chan outcome, 1)
			go func() {
				res, err := r.Do(context.Background(), cliowner.Account{User: 1}, snapshot)
				done <- outcome{res, err}
			}()
			select {
			case <-fake.entered:
			case early := <-done:
				t.Fatalf("the call ended before it reached the computer: %+v", early)
			case <-time.After(10 * time.Second):
				t.Fatal("the call never reached the computer")
			}
			move(t, s, d, a, b)
			close(fake.proceed)
			got := <-done
			var w *browser.Withdrawn
			endsTheTunnel := name == "the computer removed"
			var coded *apierr.Error
			if want, ok := recoveryCodes[name]; ok && (!errors.As(got.err, &coded) || coded.Code != want) {
				t.Errorf("recovery code: %v, want %s", got.err, want)
			}
			if endsTheTunnel && !errors.Is(got.err, browser.ErrNodeOffline) {
				t.Errorf("a closed tunnel: %v, want offline", got.err)
			}
			if got.err == nil || got.res.Snapshot != "" || (!endsTheTunnel && (!errors.As(got.err, &w) || !w.Sent)) {
				t.Fatalf("the reply was released: %+v %v", got.res, got.err)
			}
		})
	}
}

func TestAnUnrelatedGrantDoesNotStopTheCall(t *testing.T) {
	s, d := setup(t)
	a := confirmed(t, s, 1, 1, 3).ID
	if err := choose(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	fake := &tunnelBrowsers{}
	joinBrowserTunnel(t, s, d, 1, a, fake)
	r := remoteOf(t, s, 1, 1, a)
	mustExec(t, d, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=3`, a)
	if _, err := r.Do(t.Context(), cliowner.Account{User: 1}, snapshot); err != nil {
		t.Fatalf("revoking another workspace stopped this one: %v", err)
	}
	gone := remoteOf(t, s, 1, 3, a)
	if _, err := gone.Do(t.Context(), cliowner.Account{User: 1}, snapshot); err == nil {
		t.Fatal("the revoked workspace still works")
	}
}

func TestTheSameTunnelIsTheOneThatAnswers(t *testing.T) {
	s, d := setup(t)
	a := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	joinBrowserTunnel(t, s, d, 1, a, &tunnelBrowsers{})
	client := s.reg.Client(1, a)
	epoch := s.choices.of(1).Load()
	if err := s.selectionHolds(t.Context(), 1, 1, a, epoch, client); err != nil {
		t.Fatal(err)
	}
	joinBrowserTunnel(t, s, d, 1, a, &tunnelBrowsers{})
	if err := s.selectionHolds(t.Context(), 1, 1, a, epoch, client); !errors.Is(err, errNodeOffline) {
		t.Fatalf("a replaced tunnel: %v", err)
	}
	client = s.reg.Client(1, a)
	res := s.reg.Current(a)
	res.registry.mu.Lock()
	res.closing = true
	res.registry.mu.Unlock()
	if err := s.selectionHolds(t.Context(), 1, 1, a, epoch, client); !errors.Is(err, errNodeOffline) {
		t.Fatalf("a closing tunnel: %v", err)
	}
}

func TestACallWhoseGrantWentAwayWhileItWaitedForASlotIsNeverSent(t *testing.T) {
	s, d := setup(t)
	a := confirmed(t, s, 1, 1).ID
	if err := choose(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	fake := &tunnelBrowsers{}
	joinBrowserTunnel(t, s, d, 1, a, fake)
	checks := 0
	check := func(context.Context) error {
		if checks++; checks > 1 {
			return errWorkspaceNotKept
		}
		return nil
	}
	r := browser.NewRemoteWith(&http.Client{Transport: checkedTransport{check: check, to: s.reg.Client(1, a)}})
	_, err := r.Do(t.Context(), cliowner.Account{User: 1}, snapshot)
	var w *browser.Withdrawn
	var coded *apierr.Error
	if !errors.As(err, &w) || w.Sent || !errors.As(err, &coded) || coded.Code != apierr.CodeNodeWorkspaceRemoved {
		t.Fatalf("a call refused after its wait: %v", err)
	}
	if calls, _ := fake.seen(); calls != 0 || checks != 2 {
		t.Errorf("the computer was asked %d times after %d checks", calls, checks)
	}
}

type slotHolder struct {
	*tunnelBrowsers
	active  atomic.Int32
	release chan struct{}
	once    sync.Once
}

func (h *slotHolder) free() { h.once.Do(func() { close(h.release) }) }

func (h *slotHolder) Do(ctx context.Context, a cliowner.Account, act browser.Action, opts ...browser.StartOption) (browser.Result, error) {
	h.active.Add(1)
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return h.tunnelBrowsers.Do(ctx, a, act, opts...)
}

func saturatedTunnel(t *testing.T) (*Service, *sql.DB, int64, *slotHolder, chan error) {
	t.Helper()
	s, d := setup(t)
	a := confirmed(t, s, 1, 1, 3).ID
	if err := choose(t, s, 1, a); err != nil {
		t.Fatal(err)
	}
	h := &slotHolder{tunnelBrowsers: &tunnelBrowsers{}, release: make(chan struct{})}
	var running sync.WaitGroup
	t.Cleanup(func() {
		h.free()
		running.Wait()
	})
	joinBrowserTunnel(t, s, d, 1, a, h)
	holders := remoteOf(t, s, 1, 3, a)
	for range nodeMaxStreams {
		running.Go(func() { _, _ = holders.Do(context.Background(), cliowner.Account{User: 1}, snapshot) })
	}
	deadline := time.Now().Add(10 * time.Second)
	for h.active.Load() < nodeMaxStreams {
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d streams are held", h.active.Load(), nodeMaxStreams)
		}
		time.Sleep(10 * time.Millisecond)
	}
	waiting := make(chan error, 1)
	r := remoteOf(t, s, 1, 1, a)
	running.Go(func() {
		_, err := r.Do(context.Background(), cliowner.Account{User: 1}, snapshot)
		waiting <- err
	})
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-waiting:
		t.Fatalf("the call did not wait for a slot: %v", err)
	default:
	}
	return s, d, a, h, waiting
}

func TestACallThatWaitedForASlotIsCheckedAgainBeforeItIsSent(t *testing.T) {
	_, d, a, h, waiting := saturatedTunnel(t)
	mustExec(t, d, `DELETE FROM node_workspaces WHERE node_id=? AND workspace_id=1`, a)
	h.free()
	var w *browser.Withdrawn
	var coded *apierr.Error
	err := <-waiting
	if !errors.As(err, &w) || w.Sent || !errors.As(err, &coded) || coded.Code != apierr.CodeNodeWorkspaceRemoved {
		t.Fatalf("a call that waited: %v", err)
	}
	if entered := h.active.Load(); entered != nodeMaxStreams {
		t.Errorf("the computer took %d calls, want only the %d that held the slots", entered, nodeMaxStreams)
	}
}

func TestACallThatLostTheTunnelWhileItWaitedForASlotWasNeverSent(t *testing.T) {
	s, _, a, h, waiting := saturatedTunnel(t)
	if err := s.Revoke(t.Context(), 1, a); err != nil {
		t.Fatal(err)
	}
	var w *browser.Withdrawn
	err := <-waiting
	if !errors.As(err, &w) || w.Sent || !errors.Is(err, browser.ErrNodeOffline) {
		t.Fatalf("a call that lost the tunnel while it waited: %v", err)
	}
	if entered := h.active.Load(); entered > nodeMaxStreams {
		t.Errorf("the computer took %d calls", entered)
	}
}
