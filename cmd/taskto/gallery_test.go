package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
)

func TestTheGalleryStartsOnlyWhenTheOperatorConfiguredIt(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	svc, stop, err := startGallery(ctx, config.Default(), sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	if svc != nil {
		t.Fatal("a gallery nobody configured has a service")
	}
	stop()

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{"-app-gallery-url", "https://127.0.0.1:1", "-app-gallery-key", base64.StdEncoding.EncodeToString(pub), "-app-gallery-egress", "any"},
		func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	svc, stop, err = startGallery(ctx, cfg, sqlDB)
	if err != nil {
		t.Fatal(err)
	}
	if svc == nil {
		t.Fatal("a configured gallery has no service")
	}
	stop()

	cfg.AppGalleryKey = ""
	if _, _, err := startGallery(ctx, cfg, sqlDB); err == nil {
		t.Fatal("a gallery with no key started")
	}
}
