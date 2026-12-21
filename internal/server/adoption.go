package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"taskto.ai/taskto/internal/adoption"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const adoptionSettingsBody = 1 << 10

func adoptionRoutes(mux *http.ServeMux, accounts *auth.Service, svc *adoption.Service) {
	const path = "/api/workspaces/{workspace}/adoption/settings"
	mux.Handle("GET "+path, accounts.RequireAdmin(adoptionGetSettings(svc)))
	mux.Handle("PUT "+path, accounts.RequireAdmin(adoptionPutSettings(svc)))
	mux.Handle("POST /api/workspaces/{workspace}/adoption/report", accounts.RequireAdmin(adoptionPostReport(svc)))
	mux.Handle("POST /api/workspaces/{workspace}/adoption/report/export", accounts.RequireAdmin(adoptionPostExport(svc)))
}

func readAdoptionRange(w http.ResponseWriter, r *http.Request) (adoption.RangeInput, bool) {
	var in adoption.RangeInput
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adoptionSettingsBody))
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return in, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return in, true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return in, apierr.ReadJSON(w, r, &in, adoptionSettingsBody)
}

func adoptionPostReport(svc *adoption.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		in, ok := readAdoptionRange(w, r)
		if !ok {
			return
		}
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		out, err := svc.View(r.Context(), m.WorkspaceID, u.ID, in)
		if err != nil {
			adoptionFail(w, r, err)
			return
		}
		writeAdoptionJSON(w, http.StatusOK, out)
	})
}

func adoptionPostExport(svc *adoption.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in adoption.ExportInput
		if !apierr.ReadJSON(w, r, &in, adoptionSettingsBody) {
			return
		}
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		file, err := svc.Export(r.Context(), m.WorkspaceID, u.ID, in)
		if err != nil {
			adoptionFail(w, r, err)
			return
		}
		w.Header().Set("Content-Type", file.ContentType)
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Name}))
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(file.Body)
	})
}

func writeAdoptionJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func adoptionGetSettings(svc *adoption.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, _ := auth.MembershipFrom(r.Context())
		out, err := svc.Settings(r.Context(), m.WorkspaceID)
		if err != nil {
			adoptionFail(w, r, err)
			return
		}
		writeAdoptionJSON(w, http.StatusOK, out)
	})
}

func adoptionPutSettings(svc *adoption.Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in adoption.SettingsInput
		if !apierr.ReadJSON(w, r, &in, adoptionSettingsBody) {
			return
		}
		u, _ := auth.UserFrom(r.Context())
		m, _ := auth.MembershipFrom(r.Context())
		out, err := svc.SetSettings(r.Context(), m.WorkspaceID, u.ID, in)
		if err != nil {
			adoptionFail(w, r, err)
			return
		}
		writeAdoptionJSON(w, http.StatusOK, out)
	})
}

func adoptionFail(w http.ResponseWriter, r *http.Request, err error) {
	var changed *adoption.ChangedError
	switch {
	case errors.Is(err, adoption.ErrNotAdmin):
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	case errors.Is(err, adoption.ErrRange):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeAdoptionRange, err.Error(),
			apierr.Params{"max": adoption.MaxRangeDays, "retention": adoption.RetentionDays})
	case errors.Is(err, adoption.ErrFormat):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeAdoptionExportFormat, err.Error())
	case errors.Is(err, adoption.ErrInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeAdoptionSettingsInvalid, err.Error())
	case errors.As(err, &changed):
		writeAdoptionJSON(w, http.StatusConflict, adoption.SettingsChanged{
			Error: "the adoption settings changed since you opened them", Code: string(apierr.CodeAdoptionSettingsChanged), Current: changed.Current,
		})
	default:
		if r.Context().Err() == nil {
			slog.Error("adoption: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		apierr.Internal(w)
	}
}
