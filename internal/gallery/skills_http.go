package gallery

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/skills"
)

type SkillInstall struct {
	Folder   *string      `json:"folder,omitempty"`
	Replace  int64        `json:"replace,omitempty"`
	Revision string       `json:"revision,omitempty"`
	Scope    skills.Scope `json:"scope"`
	SpaceID  *int64       `json:"space_id,omitempty"`
}

func SkillRoutes(mux *http.ServeMux, accounts *auth.Service, spaces *access.Checker, store *skills.Store, svc *Service) {
	mux.Handle("GET /api/workspaces/{workspace}/skill-gallery", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := []GallerySkill{}
		if svc != nil {
			var err error
			list, err = svc.Skills(r.Context())
			if err != nil {
				apierr.Internal(w)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(SkillGalleryList{Skills: list})
	})))
	mux.Handle("POST /api/workspaces/{workspace}/skill-gallery/{id}/install", accounts.RequireMember(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			apierr.Write(w, 404, apierr.CodeGalleryOff, "gallery unavailable")
			return
		}
		var in SkillInstall
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			apierr.Write(w, 400, apierr.CodeInvalidJSON, "invalid JSON")
			return
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			apierr.Write(w, 400, apierr.CodeInvalidJSON, "one JSON object expected")
			return
		}
		list, err := svc.Skills(r.Context())
		if err != nil {
			apierr.Internal(w)
			return
		}
		var selected *GallerySkill
		for i := range list {
			if list[i].ID == r.PathValue("id") {
				selected = &list[i]
				break
			}
		}
		if selected == nil || (in.Revision != "" && selected.Revision != in.Revision) || ((in.Replace != 0 || in.Scope == skills.ScopeFolder) && in.Revision == "") {
			apierr.WriteError(w, skills.ErrGalleryChanged)
			return
		}
		if (in.Scope == skills.ScopeFolder) != (in.Folder != nil) || in.Scope == skills.ScopeFolder && in.Replace != 0 {
			apierr.Write(w, 400, apierr.CodeBadRequest, "invalid folder")
			return
		}
		user, _ := auth.UserFrom(r.Context())
		member, _ := auth.MembershipFrom(r.Context())
		owner := skills.Owner{Scope: in.Scope, WorkspaceID: member.WorkspaceID}
		var folderSpace access.Space
		switch in.Scope {
		case skills.ScopeUser:
			if in.SpaceID != nil {
				apierr.Write(w, 400, apierr.CodeBadRequest, "unexpected space")
				return
			}
			owner.UserID = user.ID
		case skills.ScopeWorkspace:
			if in.SpaceID != nil {
				apierr.Write(w, 400, apierr.CodeBadRequest, "unexpected space")
				return
			}
		case skills.ScopeSpace, skills.ScopeFolder:
			if in.SpaceID == nil {
				apierr.Write(w, 400, apierr.CodeBadRequest, "space required")
				return
			}
			sp, e := spaces.Check(r.Context(), user.ID, *in.SpaceID)
			if e != nil && !errors.Is(e, access.ErrNotFound) {
				apierr.Internal(w)
				return
			}
			if e != nil || sp.WorkspaceID != member.WorkspaceID || (sp.Kind != access.Shared && in.Scope != skills.ScopeFolder) || !sp.Access.Allows(access.Read) {
				apierr.Write(w, 404, apierr.CodeSpaceNotFound, "space not found")
				return
			}
			if !sp.Access.Allows(access.Write) {
				code := apierr.CodeSpaceReadOnly
				if sp.ArchivedAt != nil {
					code = apierr.CodeSpaceArchived
				}
				apierr.Write(w, 403, code, "space is read-only")
				return
			}
			folderSpace = sp
			owner.SpaceID = sp.ID
			owner.SpaceGeneration = sp.Generation
		default:
			apierr.Write(w, 400, apierr.CodeBadRequest, "invalid scope")
			return
		}
		release := skills.Release{Input: skills.Input{Name: selected.ID, Title: selected.Title, Description: selected.Description, Body: selected.Body}, Version: selected.Version, Source: selected.Source}
		release.Check = func(tx *sql.Tx) error {
			var expires, address, signer string
			err := tx.QueryRowContext(r.Context(), `SELECT expires_at,gallery_url,key_id FROM gallery_state WHERE id=1 AND catalog_sha256=?`, selected.Revision).Scan(&expires, &address, &signer)
			if errors.Is(err, sql.ErrNoRows) {
				return skills.ErrGalleryChanged
			}
			if err != nil {
				return err
			}
			expiry, err := time.Parse(timeLayout, expires)
			if err != nil || !svc.now().Before(expiry) || canonicalAddress(address) != svc.base || svc.skillSource(signer) != selected.Source {
				return skills.ErrGalleryChanged
			}
			return nil
		}
		var created skills.Skill
		if in.Folder != nil {
			created, err = store.InstallFolder(r.Context(), folderSpace, user, *in.Folder, release)
		} else {
			created, err = store.Install(r.Context(), owner, user.ID, in.Replace, release)
		}
		if err != nil {
			var ae *apierr.Error
			if errors.As(err, &ae) {
				apierr.WriteError(w, ae)
			} else if errors.Is(err, access.ErrNotFound) {
				apierr.Write(w, 404, apierr.CodeSpaceNotFound, "space not found")
			} else {
				apierr.Internal(w)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(created)
	})))
}
