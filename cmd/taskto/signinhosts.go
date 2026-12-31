package main

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/serversettings"
)

func startRefusingOtherHosts(ctx context.Context, sqlDB *sql.DB, settings *serversettings.Service) error {
	needed, err := auth.SetupNeeded(ctx, sqlDB)
	if err != nil || !needed {
		return err
	}
	return settings.RefuseOtherHosts(ctx)
}
