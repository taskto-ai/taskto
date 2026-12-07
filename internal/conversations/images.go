package conversations

import (
	"context"
	"log/slog"
	"strings"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

const (
	MaxImages     = 5
	MaxImageTotal = 15 << 20
)

type ImageBytes struct {
	MIME string
	Data []byte
}

type ImageReader func(ctx context.Context, workspace, user int64, file FileRef) (ImageBytes, bool)

func (s *Service) SetImageReader(read ImageReader) { s.imageReader = read }

func imageName(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func (s *Service) acceptsImages(ctx context.Context, p Principal, model agentrt.ModelRef) bool {
	if strings.HasPrefix(model.Provider, providers.CLIProviderPrefix) {
		return false
	}
	choices, err := s.runnableModels(ctx, p)
	if err != nil {
		slog.WarnContext(ctx, "conversations: reading which models take images", "conversation", p.Conversation, "err", err)
		return false
	}
	for _, c := range choices {
		if c.Provider != model.Provider {
			continue
		}
		for _, list := range [][]providers.ModelChoice{c.Models, c.Listed} {
			for _, m := range list {
				if m.ID == model.ModelID {
					return m.Images
				}
			}
		}
	}
	return false
}

func (s *Service) attachedImages(ctx context.Context, p Principal, model agentrt.ModelRef, files []FileRef) []agentrt.InputImage {
	if s.imageReader == nil || len(files) == 0 {
		return nil
	}
	candidates := make([]FileRef, 0, len(files))
	for _, f := range files {
		if imageName(f.Path) {
			candidates = append(candidates, f)
		}
	}
	if len(candidates) == 0 || !s.acceptsImages(ctx, p, model) {
		return nil
	}
	var out []agentrt.InputImage
	total := 0
	for _, f := range candidates {
		if len(out) == MaxImages {
			break
		}
		img, ok := s.imageReader(ctx, p.Workspace, p.User, f)
		if !ok || total+len(img.Data) > MaxImageTotal {
			continue
		}
		total += len(img.Data)
		out = append(out, agentrt.InputImage{MIME: img.MIME, Data: img.Data})
	}
	return out
}
