//go:build linux

package nodes

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestTheHomeRouteReadsThePeerUIDOfARealUnixSocketAndAdmitsOnlyTheGrantsUID(t *testing.T) {
	e := newHomeEnv(t)
	e.s.home.peerUID = homePeerUID
	dir, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = e.s.ServeHome(ln, e.tracker) }()
	node := e.node(1, 1)
	e.tunnel(1, node)
	own := uint32(os.Getuid() & 0x7fffffff)
	other, err := e.s.HomeGrant(t.Context(), 1, node, own+1)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write(homePreface(other.Secret, e.origin.port(), "127.0.0.1"))
	if status := readStatus(t, c); status != int(homeStatusOff) {
		t.Fatalf("a grant for another uid admitted this one: %d", status)
	}
	if own == 0 {
		if _, err := e.s.HomeRenew(t.Context(), 1, node, own); err == nil {
			t.Fatal("a grant for uid 0 was issued")
		}
		t.Skip("a peer of uid 0 is never admitted, so the admission half needs an unprivileged user")
	}
	mine, err := e.s.HomeRenew(t.Context(), 1, node, own)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := net.Dial("unix", filepath.Join(dir, "home.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	_, _ = c2.Write(homePreface(mine.Secret, e.origin.port(), "127.0.0.1"))
	if status := readStatus(t, c2); status != 0 {
		t.Fatalf("the grant's own uid was refused: %d", status)
	}
	uid, err := homePeerUID(c2)
	if err != nil || uid != own {
		t.Fatalf("peer uid %d: %v", uid, err)
	}
}
