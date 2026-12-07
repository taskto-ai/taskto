package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
)

func startGallery(ctx context.Context, cfg config.Config, db *sql.DB, newClient func(egress.Policy) *http.Client) (svc *gallery.Service, stop func(), err error) {
	if cfg.AppGalleryURL == "" {
		return nil, func() {}, nil
	}
	policy := cfg.AppGalleryEgressPolicy()
	svc, err = gallery.New(db, gallery.Options{URL: cfg.AppGalleryURL, Keys: cfg.AppGalleryKeys(), Client: newClient(policy)})
	if err != nil {
		return nil, nil, err
	}
	if err := svc.Activate(ctx, gallery.TripleOf(cfg)); err != nil {
		return nil, nil, err
	}
	slog.Info("app gallery is on", "url", cfg.AppGalleryURL, "egress", policy.String())
	return svc, svc.Start(ctx), nil
}
