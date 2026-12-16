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

var releaseLanguages = []string{"en", "pt-BR"}

type packagedNote struct {
	Version    string            `json:"version"`
	Highlights map[string]string `json:"highlights"`
}

func installedRelease(version string, data []byte) apitypes.ReleaseNote {
	var packaged packagedNote
	if !strings.HasPrefix(version, "v") || !updatestatus.IsVersion(version) {
		return apitypes.ReleaseNote{}
	}
	if json.Unmarshal(data, &packaged) != nil || packaged.Version != version {
		return apitypes.ReleaseNote{}
	}
	note := apitypes.ReleaseNote{Version: version, Highlights: map[string]string{}}
	for _, language := range releaseLanguages {
		if text := packaged.Highlights[language]; strings.TrimSpace(text) != "" {
			note.Highlights[language] = text
		}
	}
	if note.Highlights["en"] == "" {
		return apitypes.ReleaseNote{}
	}
	return note
}

func storeRelease(ctx context.Context, db *sql.DB, note apitypes.ReleaseNote) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `INSERT INTO installed_releases(version) VALUES (?) ON CONFLICT(version) DO NOTHING`, note.Version); err != nil {
		return err
	}
	for language, text := range note.Highlights {
		if _, err := tx.ExecContext(ctx, `INSERT INTO installed_release_texts(version, language, highlights)
            VALUES (?, ?, ?) ON CONFLICT(version, language) DO NOTHING`, note.Version, language, text); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func releaseRoutes(mux *http.ServeMux, accounts *auth.Service, db *sql.DB, version string, data []byte) error {
	const path = "/api/workspaces/{workspace}/releases"
	current := installedRelease(version, data)
	if current.Version != "" {
		if err := storeRelease(context.Background(), db, current); err != nil {
			return err
		}
	}
	mux.Handle("GET "+path, accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := auth.UserFrom(r.Context())
		member, _ := auth.MembershipFrom(r.Context())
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
                SELECT 1 FROM dismissed_releases WHERE user_id = ? AND workspace_id = ? AND version = ?)`,
				user.ID, member.WorkspaceID, current.Version).Scan(&dismissed)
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
		member, _ := auth.MembershipFrom(r.Context())
		stillMember, err := dismissRelease(r.Context(), db, user.ID, member.WorkspaceID, current.Version)
		if err != nil {
			apierr.Internal(w)
			return
		}
		if !stillMember {
			apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	return nil
}

func dismissRelease(ctx context.Context, db *sql.DB, userID, workspaceID int64, version string) (bool, error) {
	if _, err := db.ExecContext(ctx, `INSERT INTO dismissed_releases(user_id, workspace_id, version)
        SELECT user_id, workspace_id, ? FROM memberships WHERE user_id = ? AND workspace_id = ?
        ON CONFLICT DO NOTHING`, version, userID, workspaceID); err != nil {
		return false, err
	}
	var member bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memberships WHERE user_id = ? AND workspace_id = ?)`, userID, workspaceID).Scan(&member)
	return member, err
}

func releaseHistory(ctx context.Context, db *sql.DB, before string) (apitypes.ReleaseNotes, error) {
	const size = 10
	page := apitypes.ReleaseNotes{Notes: []apitypes.ReleaseNote{}}
	rows, err := db.QueryContext(ctx, `SELECT r.version, t.language, t.highlights FROM (
            SELECT id, version FROM installed_releases
            WHERE ? = '' OR id < (SELECT id FROM installed_releases WHERE version = ?)
            ORDER BY id DESC LIMIT ?) r
        JOIN installed_release_texts t ON t.version = r.version
        ORDER BY r.id DESC`, before, before, size+1)
	if err != nil {
		return page, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var version, language, text string
		if err := rows.Scan(&version, &language, &text); err != nil {
			return page, err
		}
		if len(page.Notes) == 0 || page.Notes[len(page.Notes)-1].Version != version {
			page.Notes = append(page.Notes, apitypes.ReleaseNote{Version: version, Highlights: map[string]string{}})
		}
		page.Notes[len(page.Notes)-1].Highlights[language] = text
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Notes) > size {
		page.Notes = page.Notes[:size]
		page.Before = page.Notes[size-1].Version
	}
	return page, nil
}
