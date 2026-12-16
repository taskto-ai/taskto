package server

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/updatestatus"
)

//go:embed release.json
var packagedRelease []byte

func installedRelease(version string, data []byte) apitypes.ReleaseNote {
	var note apitypes.ReleaseNote
	if !strings.HasPrefix(version, "v") || !updatestatus.IsVersion(version) {
		return apitypes.ReleaseNote{}
	}
	if json.Unmarshal(data, &note) != nil || note.Version != version || strings.TrimSpace(note.Highlights) == "" {
		return apitypes.ReleaseNote{}
	}
	return note
}

func releaseRoutes(mux *http.ServeMux, accounts *auth.Service, db *sql.DB, version string, data []byte) error {
	const path = "/api/workspaces/{workspace}/releases"
	current := installedRelease(version, data)
	if current.Version != "" {
		_, err := db.ExecContext(context.Background(), `INSERT INTO installed_releases(version, highlights)
            VALUES (?, ?) ON CONFLICT(version) DO NOTHING`, current.Version, current.Highlights)
		if err != nil {
			return err
		}
	}
	mux.Handle("GET "+path, accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFrom(r.Context())
		result := apitypes.ReleaseNotes{Notes: []apitypes.ReleaseNote{}}
		if r.URL.Query().Has("history") {
			var err error
			result, err = releaseHistory(r.Context(), db, r.URL.Query().Get("before"))
			if err != nil {
				apierr.Internal(w)
				return
			}
		} else if current.Version != "" {
			var dismissed bool
			err := db.QueryRowContext(r.Context(), `SELECT EXISTS(
                SELECT 1 FROM dismissed_releases WHERE user_id = ? AND version = ?)`, user.ID, current.Version).Scan(&dismissed)
			if err != nil {
				apierr.Internal(w)
				return
			}
			if !dismissed {
				result.Notes = append(result.Notes, current)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(result)
	})))
	mux.Handle("POST "+path+"/{version}/dismiss", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if current.Version == "" || r.PathValue("version") != current.Version {
			apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "release not found")
			return
		}
		user, _ := auth.UserFrom(r.Context())
		_, err := db.ExecContext(r.Context(), `INSERT INTO dismissed_releases(user_id, version)
            VALUES (?, ?) ON CONFLICT DO NOTHING`, user.ID, current.Version)
		if err != nil {
			apierr.Internal(w)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	return nil
}

func releaseHistory(ctx context.Context, db *sql.DB, before string) (apitypes.ReleaseNotes, error) {
	const size = 10
	page := apitypes.ReleaseNotes{Notes: []apitypes.ReleaseNote{}}
	rows, err := db.QueryContext(ctx, `SELECT version, highlights FROM installed_releases
        WHERE ? = '' OR id < (SELECT id FROM installed_releases WHERE version = ?)
        ORDER BY id DESC LIMIT ?`, before, before, size+1)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if len(page.Notes) == size {
			page.Before = page.Notes[size-1].Version
			break
		}
		var note apitypes.ReleaseNote
		if err := rows.Scan(&note.Version, &note.Highlights); err != nil {
			return page, err
		}
		page.Notes = append(page.Notes, note)
	}
	return page, rows.Err()
}
