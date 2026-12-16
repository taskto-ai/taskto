package gallery

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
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
			if err := markUpdates(r, spaces, store, list); err != nil {
				writeFailure(w, err)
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
		owner, folderSpace, err := resolveOwner(r, spaces, in.Scope, in.SpaceID)
		if err != nil {
			writeFailure(w, err)
			return
		}
		if in.Scope == skills.ScopeSpace || in.Scope == skills.ScopeFolder {
			if !folderSpace.Access.Allows(access.Write) {
				code := apierr.CodeSpaceReadOnly
				if folderSpace.ArchivedAt != nil {
					code = apierr.CodeSpaceArchived
				}
				apierr.Write(w, 403, code, "space is read-only")
				return
			}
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
			writeFailure(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(created)
	})))
}

func writeFailure(w http.ResponseWriter, err error) {
	var ae *apierr.Error
	switch {
	case errors.As(err, &ae):
		apierr.WriteError(w, ae)
	case errors.Is(err, access.ErrNotFound):
		apierr.Write(w, 404, apierr.CodeSpaceNotFound, "space not found")
	default:
		apierr.Internal(w)
	}
}

func resolveOwner(r *http.Request, spaces *access.Checker, scope skills.Scope, spaceID *int64) (skills.Owner, access.Space, error) {
	user, _ := auth.UserFrom(r.Context())
	member, _ := auth.MembershipFrom(r.Context())
	owner := skills.Owner{Scope: scope, WorkspaceID: member.WorkspaceID}
	switch scope {
	case skills.ScopeUser, skills.ScopeWorkspace:
		if spaceID != nil {
			return owner, access.Space{}, apierr.New(400, apierr.CodeBadRequest, "unexpected space")
		}
		if scope == skills.ScopeUser {
			owner.UserID = user.ID
		}
		return owner, access.Space{}, nil
	case skills.ScopeSpace, skills.ScopeFolder:
		if spaceID == nil {
			return owner, access.Space{}, apierr.New(400, apierr.CodeBadRequest, "space required")
		}
		sp, err := spaces.Check(r.Context(), user.ID, *spaceID)
		if err != nil && !errors.Is(err, access.ErrNotFound) {
			return owner, access.Space{}, err
		}
		if err != nil || sp.WorkspaceID != member.WorkspaceID || (sp.Kind != access.Shared && scope != skills.ScopeFolder) || !sp.Access.Allows(access.Read) {
			return owner, access.Space{}, apierr.New(404, apierr.CodeSpaceNotFound, "space not found")
		}
		owner.SpaceID = sp.ID
		owner.SpaceGeneration = sp.Generation
		return owner, sp, nil
	}
	return owner, access.Space{}, apierr.New(400, apierr.CodeBadRequest, "invalid scope")
}

func markUpdates(r *http.Request, spaces *access.Checker, store *skills.Store, list []GallerySkill) error {
	scope := skills.Scope(r.URL.Query().Get("scope"))
	if scope == "" || scope == skills.ScopeFolder {
		return nil
	}
	var spaceID *int64
	if raw := r.URL.Query().Get("space_id"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return apierr.New(400, apierr.CodeBadRequest, "invalid space")
		}
		spaceID = &n
	}
	owner, _, err := resolveOwner(r, spaces, scope, spaceID)
	if err != nil {
		return err
	}
	user, _ := auth.UserFrom(r.Context())
	copies, err := store.Copies(r.Context(), owner, user.ID)
	if err != nil {
		return err
	}
	for i := range list {
		release := skills.Release{Input: skills.Input{Name: list[i].ID}, Version: list[i].Version, Source: list[i].Source}
		for _, c := range copies {
			if c.UpdatableTo(release) {
				list[i].Updates = append(list[i].Updates, c.ID)
			}
		}
	}
	return nil
}
