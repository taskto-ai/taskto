package nodes

import (
	"crypto/rand"
	"crypto/sha256"
	"net"
	"testing"

	"taskto.ai/taskto/internal/homewire"
)

func TestTheWorkersPrefaceIsTheOneTheServerReads(t *testing.T) {
	if homewire.Magic != homeMagic || homewire.Version != homeVersion || homewire.MaxHost != homeMaxHostLength || homewire.SecretSize != 32 {
		t.Fatalf("the wire's constants drifted: %q %d %d %d", homewire.Magic, homewire.Version, homewire.MaxHost, homewire.SecretSize)
	}
	statuses := map[byte]byte{
		homewire.StatusOK:          homeStatusOK,
		homewire.StatusOff:         homeStatusOff,
		homewire.StatusNodeOffline: homeStatusOffline,
		homewire.StatusRefused:     homeStatusRefused,
		homewire.StatusBusy:        homeStatusBusy,
		homewire.StatusFailed:      homeStatusFailed,
	}
	for worker, server := range statuses {
		if worker != server {
			t.Errorf("the worker's status %d is the server's %d", worker, server)
		}
	}
	var secret [homewire.SecretSize]byte
	if _, err := rand.Read(secret[:]); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		host string
		port int
		want string
	}{
		{"example.test", 443, "example.test:443"},
		{"203.0.113.9", 80, "203.0.113.9:80"},
		{"2001:db8::1", 8443, "[2001:db8::1]:8443"},
	} {
		preface, err := homewire.AppendPreface(nil, secret, c.host, c.port)
		if err != nil {
			t.Fatal(err)
		}
		server, client := net.Pipe()
		go func() {
			_, _ = client.Write(preface)
			_ = client.Close()
		}()
		hash, target, ok := readHomePreface(server)
		_ = server.Close()
		if !ok || hash != sha256.Sum256(secret[:]) || target != c.want {
			t.Errorf("%s:%d read as %q (ok %v)", c.host, c.port, target, ok)
		}
	}
}
