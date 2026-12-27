package main

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheServerBinaryDoesNotMountThePairingRoutes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done := startRunIn(t, ctx, filepath.Join(t.TempDir(), "data"))
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/node/pair", http.StatusMethodNotAllowed},
		{http.MethodPost, "/node/pair/account", http.StatusMethodNotAllowed},
		{http.MethodPost, "/node/connect", http.StatusMethodNotAllowed},
		{http.MethodGet, "/node/tunnel", http.StatusOK},
		{http.MethodPost, "/api/me/nodes/pairing", http.StatusNotFound},
		{http.MethodGet, "/api/me/nodes", http.StatusNotFound},
	} {
		req, err := http.NewRequestWithContext(ctx, c.method, "http://"+addr.String()+c.path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != c.want {
			t.Errorf("%s %s answered %d, not %d", c.method, c.path, res.StatusCode, c.want)
		}
		if kind := res.Header.Get("Content-Type"); c.path == "/node/tunnel" && !strings.HasPrefix(kind, "text/html") {
			t.Errorf("the desktop app knows this server by its web page, not %q", kind)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
