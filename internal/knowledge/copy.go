package knowledge

import (
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

// CopyRequest identifies the current private file and its new shared path.
type CopyRequest struct {
	SourceSpace     int64  `json:"source_space"`
	SourcePath      string `json:"source_path"`
	DestinationPath string `json:"destination_path"`
}

func (s *Store) handleCopy(w http.ResponseWriter, r *http.Request, c *access.Checker) {
	dst, ok := space(w, r)
	if !ok {
		return
	}
	user, ok := auth.UserFrom(r.Context())
	if !ok {
		return
	}
	who, ok := author(w, r)
	if !ok {
		return
	}
	var req CopyRequest
	if !readJSON(w, r, &req, maxBody) {
		return
	}
	if shapes.IsPath(req.SourcePath) || shapes.IsPath(req.DestinationPath) {
		fail(w, r, fmt.Errorf("%w: whiteboards cannot be copied", ErrInvalid))
		return
	}
	src, err := c.Check(r.Context(), user.ID, req.SourceSpace)
	if err != nil {
		fail(w, r, err)
		return
	}
	if src.Kind != access.Private || src.Role != access.RoleOwner || src.WorkspaceID != dst.WorkspaceID || dst.Kind != access.Shared {
		fail(w, r, access.ErrNotFound)
		return
	}
	_, stream, err := s.Stream(r.Context(), src, req.SourcePath, "")
	if err != nil {
		fail(w, r, err)
		return
	}
	defer stream.Close()
	res, err := s.putFileGuarded(r.Context(), dst, req.DestinationPath, stream, "", who, "", func() (func(), error) { return c.CopyBarrier(r.Context(), user.ID, src, dst) })
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}
