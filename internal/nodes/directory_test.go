package nodes

import (
	"errors"
	"net/http"
	"testing"
)

func TestAComputerIsOnlineOnlyOnceItsTunnelIsJoinedAndNotClosing(t *testing.T) {
	s, _ := setup(t)
	n := confirmed(t, s, 1, 1).ID
	if s.Online(n) {
		t.Fatal("online with no tunnel")
	}
	e, _, err := s.reg.Reserve(n, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.Online(n) {
		t.Fatal("an unjoined reservation is online")
	}
	if _, err := s.Remote(1, n); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("a remote for an unjoined reservation: %v", err)
	}
	if !e.Join(&tunnelCloser{}) || !e.SetClient(&http.ClientConn{}) {
		t.Fatal("could not join")
	}
	if !s.Online(n) {
		t.Fatal("a joined tunnel is offline")
	}
	remote, err := s.Remote(1, n)
	if err != nil || remote == nil {
		t.Fatalf("a remote for a joined tunnel: %v %v", remote, err)
	}
	e.registry.mu.Lock()
	e.closing = true
	e.registry.mu.Unlock()
	if s.Online(n) {
		t.Fatal("a closing tunnel is online")
	}
	if _, err := s.Remote(1, n); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("a remote for a closing tunnel: %v", err)
	}
}

func TestAnotherPersonsComputerGivesNoRemote(t *testing.T) {
	s, _ := setup(t)
	n := confirmed(t, s, 1, 1).ID
	e, _, err := s.reg.Reserve(n, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Join(&tunnelCloser{}) || !e.SetClient(&http.ClientConn{}) {
		t.Fatal("could not join")
	}
	if remote, err := s.Remote(1, n); !errors.Is(err, ErrNotConnected) || remote != nil {
		t.Fatalf("a person got a remote for a tunnel of another's: %v %v", remote, err)
	}
	if remote, err := s.Remote(2, n); err != nil || remote == nil {
		t.Fatalf("the tunnel's own person was refused: %v %v", remote, err)
	}
}
