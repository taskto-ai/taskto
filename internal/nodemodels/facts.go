package nodemodels

import "slices"

const MinToolContext = 32_000

type ToolsOff string

const (
	ToolsOn             ToolsOff = ""
	ToolsUnsupported    ToolsOff = "unsupported"
	ToolsContextSmall   ToolsOff = "context_small"
	ToolsContextUnknown ToolsOff = "context_unknown"
)

func (m Model) ToolsOff() ToolsOff {
	switch {
	case m.Tools == nil || !*m.Tools:
		return ToolsUnsupported
	case m.Context != nil && *m.Context < MinToolContext, m.ContextMax != nil && *m.ContextMax < MinToolContext:
		return ToolsContextSmall
	case m.Context == nil:
		return ToolsContextUnknown
	}
	return ToolsOn
}

func (l List) Unread(model string) bool {
	return slices.ContainsFunc(l.Models, func(m Model) bool { return m.ID == model && m.Context == nil })
}

func (l List) Remembering(before List) List {
	if l.Program != before.Program || l.Program == Other {
		return l
	}
	known := map[string]int64{}
	for _, m := range before.Models {
		if m.Context != nil {
			known[m.ID] = *m.Context
		}
	}
	models := make([]Model, len(l.Models))
	for i, m := range l.Models {
		if last, found := known[m.ID]; found && m.Context == nil {
			if m.ContextMax != nil {
				last = min(last, *m.ContextMax)
			}
			m.Context = &last
		}
		models[i] = m
	}
	return List{Program: l.Program, Models: models}
}
