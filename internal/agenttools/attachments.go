package agenttools

import (
	"context"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/knowledge"
)

func (s *Service) AttachmentVersion(ctx context.Context, workspace, user int64, file conversations.FileRef) string {
	sp, err := s.o.Access.Check(ctx, user, file.Space)
	if err != nil || sp.WorkspaceID != workspace || sp.Role != access.RoleOwner || !knowledge.IsPersonalFile(sp, file.Path) {
		return ""
	}
	marks, err := agentprivate.Load(ctx, s.o.DB, sp)
	if err != nil {
		return ""
	}
	return s.o.Knowledge.OwnPrivateFileVersion(marks.Context(ctx), s.o.Access, workspace, user, file.Space, file.Path)
}

func (s *Service) AttachmentImage(ctx context.Context, workspace, user int64, file conversations.FileRef) (conversations.ImageBytes, bool) {
	img, ok := s.o.Knowledge.OwnPrivateImage(ctx, s.o.Access, workspace, user, file.Space, file.Path)
	return conversations.ImageBytes{MIME: img.MIME, Data: img.Data}, ok && img.Version == file.Version
}
