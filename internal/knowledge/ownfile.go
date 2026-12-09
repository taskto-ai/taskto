package knowledge

import (
	"context"

	"taskto.ai/taskto/internal/access"
)

func (s *Store) OwnPrivateFileVersion(ctx context.Context, spaces *access.Checker, workspace, user, space int64, name string) string {
	sp, err := spaces.Check(ctx, user, space)
	if err != nil || sp.WorkspaceID != workspace || sp.Role != access.RoleOwner {
		return ""
	}
	entry, f, err := s.Open(ctx, sp, name, "")
	if err != nil || f.Close() != nil {
		return ""
	}
	return entry.Version
}

func (s *Store) OwnPrivateImage(ctx context.Context, spaces *access.Checker, workspace, user, space int64, name string) (Image, bool) {
	sp, err := spaces.Check(ctx, user, space)
	if err != nil || sp.WorkspaceID != workspace || sp.Role != access.RoleOwner {
		return Image{}, false
	}
	img, err := s.ReadImage(ctx, sp, name, "")
	return img, err == nil
}
