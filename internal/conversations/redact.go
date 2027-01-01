package conversations

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

const (
	cliTool        = "cli_turn"
	compactionKind = "pi.compaction"
	noteKind       = "taskto.note"
	fileSummaryKey = "files"
)

type viewerFilter struct {
	hidden  []bool
	unknown bool
	owner   bool
	hold    int64
	steps   stepFilter
}

var failureMarks = [][]byte{[]byte(providerTextKey), []byte(failureReasonKey), []byte("runFailure"), []byte("compactionFailure"), []byte(`"retry"`)}

func redactForViewer(raw []byte) ([]byte, error) {
	return redactForReader(raw, 0, readerSpaces{})
}

func redactForReader(raw []byte, hold int64, reader readerSpaces) ([]byte, error) {
	return readerFilter(hold, reader).redact(raw)
}

func readerFilter(hold int64, reader readerSpaces) *viewerFilter {
	return &viewerFilter{hold: hold, steps: stepFilter{reader: reader}}
}

func redactForOwner(raw []byte) ([]byte, error) {
	return (&viewerFilter{owner: true}).redact(raw)
}

func mentionsFailure(raw []byte) bool {
	return slices.ContainsFunc(failureMarks, func(mark []byte) bool { return bytes.Contains(raw, mark) })
}

func (f *viewerFilter) walk() walker {
	if f.owner {
		return ownerFailures
	}
	return func(v any) bool { return scrub(v, nil, f.hold, f.steps.reader.viewer) }
}

func (f *viewerFilter) reasonOp(op any) any {
	parts, ok := op.([]any)
	if !f.owner || !ok || len(parts) != 3 || parts[0] != "s" {
		return nil
	}
	path, ok := parts[1].([]any)
	text, isText := parts[2].(string)
	if !ok || !isText || len(path) == 0 || path[len(path)-1] != providerTextKey {
		return nil
	}
	return []any{"s", append(slices.Clone(path[:len(path)-1]), failureReasonKey), failureCode(text)}
}

func (f *viewerFilter) redact(raw []byte) ([]byte, error) {
	if f.owner && !mentionsFailure(raw) {
		return raw, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	dropped := false
	rewritten := false
	if !f.owner {
		withheld, err := f.steps.redact(doc)
		if err != nil {
			return nil, err
		}
		rewritten = withheld
	}
	perOp := false
	if event, ok := doc.(map[string]any); ok {
		switch event["type"] {
		case "value":
			if !f.owner {
				f.load(event["value"])
			}
		case "ops":
			if ops, ok := event["ops"].([]any); ok {
				perOp = true
				kept := make([]any, 0, len(ops))
				for _, op := range ops {
					reason := f.reasonOp(op)
					drop, changed := scrubOp(op, f.walk())
					rewritten = rewritten || changed
					if drop || !f.owner && f.outputOp(op) {
						dropped = true
						continue
					}
					if !f.owner {
						f.apply(op)
					}
					kept = append(kept, op)
					if reason != nil {
						kept = append(kept, reason)
						rewritten = true
					}
				}
				event["ops"] = kept
			}
		}
	}
	if !perOp {
		rewritten = f.walk()(doc) || rewritten
	}
	if !dropped && !rewritten {
		return raw, nil
	}
	return json.Marshal(doc)
}

func (f *viewerFilter) outputOp(op any) bool {
	parts, ok := op.([]any)
	if !ok || len(parts) < 2 {
		return false
	}
	path, ok := parts[1].([]any)
	if !ok {
		return false
	}
	if inFileSummary(path) {
		return true
	}
	if slot, ok := liveSlotOutput(path); ok {
		return f.hold > 0 || f.unknown || slot >= len(f.hidden) || f.hidden[slot]
	}
	if f.hold > 0 && (underEntries(path) || len(path) >= len(liveGenerationPath) && slices.Equal(path[:len(liveGenerationPath)], liveGenerationPath)) {
		return true
	}
	underTools := false
	for _, step := range path {
		switch step {
		case "transcript":
			return true
		case "tools":
			underTools = true
		case "output":
			if underTools {
				return true
			}
		}
	}
	return false
}

func inFileSummary(path []any) bool {
	for i, step := range path {
		if step == fileSummaryKey && i > 0 && path[i-1] == "details" {
			return true
		}
	}
	return false
}

func underEntries(path []any) bool {
	return len(path) > 2 && path[0] == "entries"
}

var liveToolsPath = []any{"docs", "pi.live", "tools"}

var liveGenerationPath = []any{"docs", "pi.live", "generation"}

func liveSlotOutput(path []any) (int, bool) {
	if len(path) != 5 || path[4] != "output" || !slices.Equal(path[:3], liveToolsPath) {
		return 0, false
	}
	return slotIndex(path[3])
}

func slotIndex(step any) (int, bool) {
	n, ok := step.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return int(i), err == nil && i >= 0
}

func (f *viewerFilter) load(root any) {
	f.unknown = false
	f.hidden = nil
	if doc, ok := root.(map[string]any); ok {
		f.loadDocs(doc["docs"])
	}
}

func (f *viewerFilter) loadDocs(docs any) {
	m, _ := docs.(map[string]any)
	f.loadLive(m["pi.live"])
}

func (f *viewerFilter) loadLive(live any) {
	m, _ := live.(map[string]any)
	f.loadTools(m["tools"])
}

func (f *viewerFilter) loadTools(tools any) {
	f.unknown = false
	f.hidden = nil
	list, _ := tools.([]any)
	for _, slot := range list {
		f.hidden = append(f.hidden, slotHidesOutput(slot))
	}
}

func slotHidesOutput(slot any) bool {
	m, ok := slot.(map[string]any)
	name, _ := m["name"].(string)
	return !ok || name == "" || name == cliTool || IsOwnerOnlyTool(name)
}

func (f *viewerFilter) apply(op any) {
	parts, ok := op.([]any)
	if !ok || len(parts) < 1 {
		return
	}
	if parts[0] == "r" && len(parts) == 2 {
		f.load(parts[1])
		return
	}
	if len(parts) < 2 {
		return
	}
	path, ok := parts[1].([]any)
	if !ok || !touchesSlots(path) {
		return
	}
	switch {
	case parts[0] == "s" && len(parts) == 3:
		f.set(path, parts[2])
	case parts[0] == "p" && len(parts) == 5 && slices.Equal(path, liveToolsPath):
		f.splice(parts)
	default:
		f.unknown = true
	}
}

func touchesSlots(path []any) bool {
	n := min(len(path), len(liveToolsPath))
	if !slices.Equal(path[:n], liveToolsPath[:n]) {
		return false
	}
	return len(path) <= len(liveToolsPath)+1 || len(path) == len(liveToolsPath)+2 && path[len(liveToolsPath)+1] == "name"
}

func (f *viewerFilter) set(path []any, value any) {
	switch {
	case len(path) == 1:
		f.loadDocs(value)
	case len(path) == 2:
		f.loadLive(value)
	case len(path) == 3:
		f.loadTools(value)
	case len(path) == 4:
		f.setSlot(path[3], slotHidesOutput(value))
	case path[4] == "name":
		f.setSlot(path[3], slotHidesOutput(map[string]any{"name": value}))
	}
}

func (f *viewerFilter) setSlot(step any, hidden bool) {
	i, ok := slotIndex(step)
	if !ok || i > len(f.hidden) {
		f.unknown = true
		return
	}
	if i == len(f.hidden) {
		f.hidden = append(f.hidden, hidden)
		return
	}
	f.hidden[i] = hidden
}

func (f *viewerFilter) splice(parts []any) {
	at, ok := slotIndex(parts[2])
	count, countOK := slotIndex(parts[3])
	items, itemsOK := parts[4].([]any)
	if !ok || !countOK || !itemsOK || at+count > len(f.hidden) {
		f.unknown = true
		return
	}
	added := make([]bool, len(items))
	for i, item := range items {
		added[i] = slotHidesOutput(item)
	}
	f.hidden = slices.Replace(slices.Clone(f.hidden), at, at+count, added...)
}

func scrub(v any, diagnostics []any, hold, viewer int64) bool {
	changed := false
	switch v := v.(type) {
	case map[string]any:
		changed = neutralizeProviderText(v) || changed
		if live, ok := v[liveDocKey].(map[string]any); ok {
			changed = scrubLiveFailures(live) || changed
			if hold > 0 {
				changed = withholdLiveReply(live) || changed
			}
		}
		if hold > 0 {
			changed = withholdFromHold(v, hold) || changed
		}
		changed = readerInput(v, viewer) || changed
		if details, ok := v["details"].(map[string]any); ok {
			if _, kept := details[fileSummaryKey]; kept {
				delete(details, fileSummaryKey)
				changed = true
			}
		}
		if v["role"] == "toolResult" && v["toolName"] == cliTool {
			changed = keepHarnessDiagnostics(v, diagnostics) || changed
			if details, ok := v["details"].(map[string]any); ok {
				if _, kept := details["transcript"]; kept {
					delete(details, "transcript")
					changed = true
				}
			}
		}
		if v["role"] == "toolResult" {
			name, _ := v["toolName"].(string)
			if IsOwnerOnlyTool(name) {
				changed = withholdFileSourceResult(v) || changed
			}
		}
		if v["kind"] == compactionKind {
			changed = withholdCompaction(v) || changed
		}
		if _, slot := v["callId"]; slot && (hold > 0 || slotHidesOutput(v)) {
			if _, kept := v["output"]; kept {
				delete(v, "output")
				changed = true
			}
		}
		for key, child := range v {
			var own []any
			if key == "model" {
				own = entryDiagnostics(v)
			}
			changed = scrub(child, own, hold, viewer) || changed
		}
	case []any:
		for _, child := range v {
			changed = scrub(child, diagnostics, hold, viewer) || changed
		}
	}
	return changed
}

func withholdFromHold(entry map[string]any, hold int64) bool {
	model, hasModel := entry["model"].([]any)
	if !hasModel {
		return false
	}
	if id, ok := entry["id"].(json.Number); ok {
		if n, err := id.Int64(); err == nil && n < hold {
			return false
		}
	}
	changed := false
	for _, item := range model {
		if m, ok := item.(map[string]any); ok && (m["role"] == "assistant" || m["role"] == "toolResult") {
			changed = withholdMessage(m) || changed
		}
	}
	return changed
}

func readerInput(entry map[string]any, viewer int64) bool {
	if entry["kind"] != inputKind {
		return false
	}
	data, ok := entry["data"].(map[string]any)
	if !ok {
		return false
	}
	changed := false
	if _, suggested := data["suggestion"]; suggested && data["suggested_by"] != json.Number(strconv.FormatInt(viewer, 10)) {
		delete(data, "suggestion")
		changed = true
	}
	_, attached := data["attached"]
	_, files := data["files"]
	if attached || files {
		delete(data, "attached")
		delete(data, "files")
		changed = true
	}
	model, _ := entry["model"].([]any)
	private, _ := data["private"].(bool)
	text, typed := data["text"].(string)
	for _, item := range model {
		m, ok := item.(map[string]any)
		if !ok || m["role"] != "user" {
			continue
		}
		switch {
		case typed:
			if m["content"] != text {
				m["content"] = text
				changed = true
			}
		case attached || files || private:
			if content, ok := m["content"].([]any); !ok || len(content) > 0 {
				m["content"] = []any{}
				changed = true
			}
		}
	}
	return changed
}

func withholdLiveReply(live map[string]any) bool {
	generation, ok := live["generation"].(map[string]any)
	if !ok {
		return false
	}
	message, ok := generation["message"].(map[string]any)
	if !ok {
		return false
	}
	return withholdMessage(message)
}

func withholdMessage(m map[string]any) bool {
	changed := false
	if content, ok := m["content"].([]any); !ok || len(content) > 0 {
		m["content"] = []any{}
		changed = true
	}
	if _, kept := m["details"]; kept {
		delete(m, "details")
		changed = true
	}
	return changed
}

func withholdCompaction(entry map[string]any) bool {
	changed := false
	if model, ok := entry["model"].([]any); !ok || len(model) > 0 {
		entry["model"] = []any{}
		changed = true
	}
	if _, kept := entry["data"]; kept {
		delete(entry, "data")
		changed = true
	}
	return changed
}

func withholdFileSourceResult(result map[string]any) bool {
	changed := false
	if content, ok := result["content"].([]any); !ok || len(content) > 0 {
		result["content"] = []any{}
		changed = true
	}
	if _, kept := result["details"]; kept {
		delete(result, "details")
		changed = true
	}
	return changed
}

func entryDiagnostics(entry map[string]any) []any {
	data, _ := entry["data"].(map[string]any)
	list, _ := data["diagnostics"].([]any)
	return list
}

func renderDiagnostics(diagnostics []any) (string, bool) {
	lines := make([]string, 0, len(diagnostics))
	for _, item := range diagnostics {
		d, ok := item.(map[string]any)
		severity, _ := d["severity"].(string)
		message, _ := d["message"].(string)
		if !ok || severity == "" || message == "" {
			return "", false
		}
		lines = append(lines, "["+severity+"] "+message)
	}
	return "<harness>\n" + strings.Join(lines, "\n") + "\n</harness>", len(lines) > 0
}

func keepHarnessDiagnostics(result map[string]any, diagnostics []any) bool {
	if failed, known := result["isError"].(bool); known && !failed {
		return false
	}
	content, ok := result["content"].([]any)
	if !ok {
		return false
	}
	var kept []any
	if note, ok := renderDiagnostics(diagnostics); ok && len(content) > 0 {
		last, _ := content[len(content)-1].(map[string]any)
		if text, _ := last["text"].(string); last["type"] == "text" && text == note {
			kept = content[len(content)-1:]
		}
	}
	if kept == nil {
		kept = []any{}
	}
	if len(kept) == len(content) {
		return false
	}
	result["content"] = kept
	return true
}
