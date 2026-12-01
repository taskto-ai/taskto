package gallery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/skills"
)

type SkillInstall struct {
	Scope   skills.Scope `json:"scope"`
	SpaceID *int64       `json:"space_id,omitempty"`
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
		if selected == nil {
			http.NotFound(w, r)
			return
		}
		user, _ := auth.UserFrom(r.Context())
		member, _ := auth.MembershipFrom(r.Context())
		owner := skills.Owner{Scope: in.Scope, WorkspaceID: member.WorkspaceID}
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
		case skills.ScopeSpace:
			if in.SpaceID == nil {
				apierr.Write(w, 400, apierr.CodeBadRequest, "space required")
				return
			}
			sp, e := spaces.Check(r.Context(), user.ID, *in.SpaceID)
			if e != nil && !errors.Is(e, access.ErrNotFound) {
				apierr.Internal(w)
				return
			}
			if e != nil || sp.WorkspaceID != member.WorkspaceID || sp.Kind != access.Shared || !sp.Access.Allows(access.Read) {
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
			owner.SpaceID = sp.ID
			owner.SpaceGeneration = sp.Generation
		default:
			apierr.Write(w, 400, apierr.CodeBadRequest, "invalid scope")
			return
		}
		for n := 1; n <= skills.MaxPerOwner+1; n++ {
			name := selected.ID
			if n > 1 {
				suffix := "-" + strconv.Itoa(n)
				name = strings.TrimRight(name[:min(len(name), 40-len(suffix))], "-") + suffix
			}
			created, e := store.Create(r.Context(), owner, user.ID, skills.Input{Name: name, Title: selected.Title, Description: selected.Description, Body: selected.Body, Origin: fmt.Sprintf("gallery:%s@%d", selected.ID, selected.Version)})
			var ae *apierr.Error
			if errors.As(e, &ae) && ae.Code == apierr.CodeSkillNameTaken {
				continue
			}
			if e != nil {
				if errors.As(e, &ae) {
					apierr.WriteError(w, ae)
				} else if errors.Is(e, access.ErrNotFound) {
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
			return
		}
		apierr.Write(w, 409, apierr.CodeSkillNameTaken, "name taken")
	})))
}
