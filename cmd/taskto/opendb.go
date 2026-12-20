package main

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/db"
)

func openDatabase(ctx context.Context, path string, observed bool, observer *db.InsertObserver) (*sql.DB, error) {
	if observed {
		return db.OpenObserved(ctx, path, observer)
	}
	return db.Open(ctx, path)
}
