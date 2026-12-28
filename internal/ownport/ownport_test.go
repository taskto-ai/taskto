package ownport

import (
	"net"
	"testing"
)

func TestAPortIsHeldWhileItsListenerIsOpen(t *testing.T) {
	open, err := Listen(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	port := open.Addr().(*net.TCPAddr).AddrPort().Port()
	if !Held(port) {
		t.Fatal("an open listener's port is not held")
	}
	if err := open.Close(); err != nil {
		t.Fatal(err)
	}
	if Held(port) {
		t.Fatal("a closed listener's port is still held")
	}
}
