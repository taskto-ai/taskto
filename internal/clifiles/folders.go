package clifiles

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
)

const fallbackFolder = "Space"

func usableFolder(name string) bool {
	return utf8.ValidString(name) && !strings.Contains(name, "/") && len(name) <= knowledge.MaxNameLen-8 && access.CheckName(name) == nil
}

func folderFor(sp access.Space, taken map[string]bool) string {
	base := sp.Name
	if sp.Kind == access.Private {
		base = MyFiles
	}
	if !usableFolder(base) {
		base = fallbackFolder
	}
	name := base
	for n := 2; taken[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s (%d)", base, n)
	}
	taken[strings.ToLower(name)] = true
	return name
}
