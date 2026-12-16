package server

import (
	"database/sql"
	"encoding/json"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes"
	"taskto.ai/taskto/internal/auth"
)

func hostChecklistRoutes(mux *http.ServeMux, accounts *auth.Service, db *sql.DB) {
	const path = "/api/workspaces/{workspace}/host-checklist"
	mux.Handle("GET "+path, accounts.RequireOperator(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFrom(r.Context())
		rows, err := db.QueryContext(r.Context(), "SELECT step FROM host_checklist WHERE user_id = ? ORDER BY step", user.ID)
		if err != nil {
			apierr.Internal(w)
			return
		}
		defer func() { _ = rows.Close() }()
		result := apitypes.HostChecklist{Done: []string{}}
		for rows.Next() {
			var step string
			if err := rows.Scan(&step); err != nil {
				apierr.Internal(w)
				return
			}
			result.Done = append(result.Done, step)
		}
		if rows.Err() != nil {
			apierr.Internal(w)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(result)
	})))
	change := accounts.RequireOperator(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFrom(r.Context())
		step := r.PathValue("step")
		switch step {
		case "twoFactor", "console", "ssh", "watch", "backup":
		default:
			apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "unknown step")
			return
		}
		query := "INSERT INTO host_checklist (user_id,step) VALUES (?,?) ON CONFLICT DO NOTHING"
		if r.Method == http.MethodDelete {
			query = "DELETE FROM host_checklist WHERE user_id = ? AND step = ?"
		}
		if _, err := db.ExecContext(r.Context(), query, user.ID, step); err != nil {
			apierr.Internal(w)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("PUT "+path+"/{step}", change)
	mux.Handle("DELETE "+path+"/{step}", change)
}
