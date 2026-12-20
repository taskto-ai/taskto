package toolapprovaltest

import "strings"

type WholeCase struct {
	Name  string
	Args  map[string]any
	Shown bool
}

func WholeCases() []WholeCase {
	prefix := strings.Repeat("p", 300)
	return []WholeCase{
		{Name: "a move whose paths are cut", Args: map[string]any{"space_id": 1, "from": prefix + "one.md", "to": prefix + "two.md", "base_version": "v"}},
		{Name: "a path that is cut", Args: map[string]any{"space_id": 1, "path": prefix + "one.md", "base_version": "v"}},
		{Name: "a path that fits with a long content", Args: map[string]any{"space_id": 1, "path": prefix[:100] + "one.md", "content": strings.Repeat("c", 5000)}, Shown: true},
		{Name: "a path that fits with a long Content", Args: map[string]any{"space_id": 1, "path": prefix[:100] + "one.md", "Content": strings.Repeat("c", 5000)}, Shown: true},
		{Name: "a short call", Args: map[string]any{"space_id": 1, "path": "a.md", "content": "x"}, Shown: true},
	}
}
