package main

import (
	"context"
	"database/sql"
	"io"
	"log/slog"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/config"
)

func startAuditMirror(ctx context.Context, cfg config.Config, sqlDB *sql.DB, out io.Writer) (func(), error) {
	if !cfg.AuditLogStdout {
		return func() {}, nil
	}
	mirror, err := audit.StartMirror(ctx, sqlDB, out)
	if err != nil {
		return nil, err
	}
	slog.Info("every audit event is also written to standard output (audit_log_stdout)")
	return mirror.Close, nil
}
