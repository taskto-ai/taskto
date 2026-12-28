package agenttools

import (
	"slices"

	"taskto.ai/taskto/internal/auth"
)

type Grant string

const (
	GrantWriteDocs Grant = "write_docs"
	GrantBoards    Grant = "boards"
	GrantApps      Grant = "apps"
)

func Grants() []Grant { return []Grant{GrantWriteDocs, GrantBoards, GrantApps} }

func (g Grant) Valid() bool { return slices.Contains(Grants(), g) }

func (g Grant) Held(a *auth.AssistantGrant) bool {
	if a == nil {
		return false
	}
	switch g {
	case GrantWriteDocs:
		return a.WriteDocs
	case GrantBoards:
		return a.Boards
	case GrantApps:
		return a.Apps
	}
	return false
}

func definitionOf(name string) (Definition, bool) {
	for _, d := range parsedDefinitions() {
		if d.Name == name {
			return d, true
		}
	}
	return Definition{}, false
}
