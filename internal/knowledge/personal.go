package knowledge

import (
	"context"
	"regexp"
	"strings"

	"taskto.ai/taskto/internal/access"
)

const AttachmentsFolder = "attachments"

var attachmentDay = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

func IsPersonalFile(sp access.Space, name string) bool {
	if sp.Kind != access.Private {
		return false
	}
	rel, ok := strings.CutPrefix(name, AttachmentsFolder+"/")
	if !ok {
		return false
	}
	first, _, _ := strings.Cut(rel, "/")
	return first == ".personal" || attachmentDay.MatchString(first)
}

func WikiContext(ctx context.Context, sp access.Space) context.Context {
	if sp.Kind != access.Private {
		return ctx
	}
	return WithHidden(ctx, func(name string) bool { return IsPersonalFile(sp, name) })
}
