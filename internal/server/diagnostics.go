package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apitypes"
)

func diagnostics(db *sql.DB, backupDir string, agentState func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		report := apitypes.ServerDiagnostics{DatabaseReachable: db.PingContext(ctx) == nil, Agent: "off", Backup: "none"}
		if agentState != nil {
			switch state := agentState(); state {
			case "starting", "ready", "stopped", "off":
				report.Agent = state
			default:
				report.Agent = "unknown"
			}
		}
		if status, ok, err := readBackupStatus(backupDir); err != nil {
			report.Backup = "unknown"
		} else if ok {
			report.Backup = string(status.Health(time.Now()))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(report)
	})
}
