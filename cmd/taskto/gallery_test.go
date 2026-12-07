package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/gallery"
)

func TestTheGalleryStartsOnlyWhenTheOperatorConfiguredIt(t *testing.T) {
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := db.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}

	svc, stop, err := startGallery(ctx, config.Default(), sqlDB, gallery.NewClient)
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
	svc, stop, err = startGallery(ctx, cfg, sqlDB, gallery.NewClient)
	if err != nil {
		t.Fatal(err)
	}
	if svc == nil {
		t.Fatal("a configured gallery has no service")
	}
	stop()

	cfg.AppGalleryKey = ""
	if _, _, err := startGallery(ctx, cfg, sqlDB, gallery.NewClient); err == nil {
		t.Fatal("a gallery with no key started")
	}
}

func TestStartingTheGalleryKeepsOnlyTheCatalogStagedForTheGalleryItRuns(t *testing.T) {
	ctx := context.Background()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{"-app-gallery-url", "https://127.0.0.1:1", "-app-gallery-key", base64.StdEncoding.EncodeToString(pub), "-app-gallery-egress", "any"},
		func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	verified := gallery.Verified{Sequence: 3, SHA256: strings.Repeat("b", 64), ExpiresAt: time.Now().Add(time.Hour)}
	for name, tt := range map[string]struct {
		staged gallery.Triple
		kept   int
	}{
		"the gallery that runs":                   {gallery.TripleOf(cfg), 1},
		"a gallery the host replaced":             {gallery.Triple{URL: "https://127.0.0.1:2", Keys: cfg.AppGalleryKey, Egress: gallery.TripleOf(cfg).Egress}, 0},
		"the same gallery, another egress policy": {gallery.Triple{URL: cfg.AppGalleryURL, Keys: cfg.AppGalleryKey, Egress: "public"}, 0},
		"the same gallery, another key":           {gallery.Triple{URL: cfg.AppGalleryURL, Keys: "another", Egress: gallery.TripleOf(cfg).Egress}, 0},
	} {
		sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sqlDB.Close() })
		if _, err := db.Migrate(ctx, sqlDB); err != nil {
			t.Fatal(err)
		}
		if err := gallery.StagePending(ctx, sqlDB, tt.staged, verified, time.Now()); err != nil {
			t.Fatal(err)
		}
		_, stop, err := startGallery(ctx, cfg, sqlDB, gallery.NewClient)
		if err != nil {
			t.Fatal(err)
		}
		stop()
		var kept int
		if err := sqlDB.QueryRow(`SELECT count(*) FROM gallery_pending`).Scan(&kept); err != nil || kept != tt.kept {
			t.Errorf("%s: %d staged after the start, want %d (%v)", name, kept, tt.kept, err)
		}
	}
}
