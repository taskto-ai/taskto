package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	privateStep = "private_step"
	pendingStep = "pending_step"
	unnamedStep = "step"
)

var errFreshSnapshot = errors.New("conversations: a reader needs a fresh snapshot")

type sharedSpace struct {
	generation int64
	created    int64
}

type sharedSpaces struct {
	workspace int64
	among     func(ids []int64) (map[int64]sharedSpace, error)
}

func (s *Service) sharedSpacesIn(ctx context.Context, workspace int64) sharedSpaces {
	return sharedSpaces{workspace: workspace, among: func(ids []int64) (map[int64]sharedSpace, error) {
		asked, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		rows, err := s.db.QueryContext(ctx, `SELECT id, generation, created_at FROM spaces
			WHERE id IN (SELECT value FROM json_each(?)) AND workspace_id = ? AND kind = 'shared'`, string(asked), workspace)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		found := map[int64]sharedSpace{}
		for rows.Next() {
			var id int64
			var space sharedSpace
			var created string
			if err := rows.Scan(&id, &space.generation, &created); err != nil {
				return nil, err
			}
			at, err := time.Parse(time.RFC3339Nano, created)
			if err != nil {
				return nil, err
			}
			space.created = at.UnixMilli()
			found[id] = space
		}
		return found, rows.Err()
	}}
}

type stepCall struct {
	id, step string
	shown    bool
}

type entrySteps struct {
	calls   []stepCall
	answers []int
}

type stepFilter struct {
	shared  sharedSpaces
	known   map[int64]sharedSpace
	at      int64
	first   int
	entries []*entrySteps
	parts   []bool
	slots   []bool
	changed bool
	err     error
}

func (f *stepFilter) redact(doc any) (bool, error) {
	f.changed, f.err = false, nil
	root, ok := doc.(map[string]any)
	if !ok {
		return false, nil
	}
	switch {
	case root["type"] == "value":
		f.snapshot(root["value"])
	case root["type"] == "ops":
		if err := f.stillCurrent(); err != nil {
			return false, err
		}
		if ops, ok := root["ops"].([]any); ok {
			root["ops"] = f.patch(ops)
		}
	case root["model"] != nil:
		f.snapshot(map[string]any{"entries": []any{root}})
	default:
		f.snapshot(root)
	}
	return f.changed, f.err
}

func (f *stepFilter) isShared(id int64) bool {
	space, ok := f.known[id]
	if !ok {
		if f.shared.among == nil || f.err != nil {
			return false
		}
		found, err := f.shared.among([]int64{id})
		if err != nil {
			f.err = err
			return false
		}
		space = found[id]
		f.known[id] = space
	}
	return space.generation > 0 && f.at >= space.created
}

func (f *stepFilter) stillCurrent() error {
	if len(f.known) == 0 || f.shared.among == nil {
		return nil
	}
	now, err := f.shared.among(slices.Collect(maps.Keys(f.known)))
	if err != nil {
		return err
	}
	for id, space := range f.known {
		if now[id] != space {
			return errFreshSnapshot
		}
	}
	return nil
}

func (f *stepFilter) snapshot(root any) {
	f.known = map[int64]sharedSpace{}
	f.first, f.entries, f.parts, f.slots = 0, nil, nil, nil
	doc, _ := root.(map[string]any)
	f.addEntries(doc["entries"])
	f.docs(doc["docs"])
}

func (f *stepFilter) addEntries(entries any) {
	list, _ := entries.([]any)
	for _, entry := range list {
		f.addEntry(entry)
	}
}

func (f *stepFilter) addEntry(v any) {
	steps := &entrySteps{}
	f.entries = append(f.entries, steps)
	entry, _ := v.(map[string]any)
	model, _ := entry["model"].([]any)
	for i, item := range model {
		message, _ := item.(map[string]any)
		f.at = -1
		if said, ok := message["timestamp"].(json.Number); ok {
			if at, err := said.Int64(); err == nil {
				f.at = at
			}
		}
		content, _ := message["content"].([]any)
		for j, item := range content {
			part, _ := item.(map[string]any)
			if part["type"] != "toolCall" {
				continue
			}
			id, _ := part["id"].(string)
			call := stepCall{id: id, step: fmt.Sprintf("%s-%v-%d-%d", unnamedStep, entry["id"], i, j), shown: f.showsCall(part)}
			steps.calls = append(steps.calls, call)
			if !call.shown {
				content[j] = f.callPlaceholder(call.step, privateStep)
			}
		}
		if message["role"] == "toolResult" {
			f.answer(steps, entry, message)
		}
	}
}

func (f *stepFilter) callPlaceholder(id, name string) map[string]any {
	f.changed = true
	return map[string]any{"type": "toolCall", "id": id, "name": name, "arguments": map[string]any{}}
}

func (f *stepFilter) showsCall(part map[string]any) bool {
	name, _ := part["name"].(string)
	rule := stepRules[name]
	if rule == stepWithheld || rule == stepReply {
		return rule == stepReply
	}
	named, ok := f.onlyShared(part["arguments"], toolSpaceKeys)
	return ok && part["argumentsError"] == nil && (rule == stepOpen || named > 0)
}

func (f *stepFilter) callOf(id string) (stepCall, int, bool) {
	for i, entry := range slices.Backward(f.entries) {
		var found *stepCall
		for _, call := range entry.calls {
			if call.id == id && (found == nil || found.shown) {
				found = &call
			}
		}
		if found != nil {
			return *found, f.first + i, true
		}
	}
	return stepCall{}, 0, false
}

func (f *stepFilter) answer(steps *entrySteps, entry, message map[string]any) {
	id, _ := message["toolCallId"].(string)
	name, _ := message["toolName"].(string)
	call, at, found := f.callOf(id)
	rule := stepRules[name]
	if found {
		steps.answers = append(steps.answers, at)
	}
	switch {
	case found && !call.shown, !found && rule != stepOpen && rule != stepReply:
		if !found {
			call.step = unnamedStep
		}
		f.changed = true
		timestamp, timed := message["timestamp"]
		clear(message)
		message["role"], message["toolCallId"], message["toolName"] = "toolResult", call.step, privateStep
		message["content"], message["isError"] = []any{}, false
		if timed {
			message["timestamp"] = timestamp
		}
		delete(entry, "data")
		return
	case rule != stepReply && !f.showsAnswer(message, rule):
		f.changed = true
		message["content"] = []any{}
		delete(entry, "data")
	}
	f.details(name, message)
}

func (f *stepFilter) details(tool string, holder map[string]any) {
	details, has := holder["details"]
	if !has {
		return
	}
	f.changed = true
	if tool != cliTool {
		delete(holder, "details")
		return
	}
	holder["details"] = f.cliDetails(details)
}

func (f *stepFilter) showsAnswer(message map[string]any, rule stepRule) bool {
	content, ok := message["content"].([]any)
	if !ok || rule != stepOpen && message["isError"] == true {
		return false
	}
	for _, item := range content {
		part, _ := item.(map[string]any)
		if part["type"] == "image" {
			continue
		}
		text, _ := part["text"].(string)
		if rule == stepOpen {
			if !f.linksOnlyShared(text) {
				return false
			}
			continue
		}
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		var said any
		if part["type"] != "text" || dec.Decode(&said) != nil {
			return false
		}
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
			return false
		}
		if _, ok := f.onlyShared(said, toolSpaceKeys); !ok {
			return false
		}
	}
	return true
}

func (f *stepFilter) linksOnlyShared(text string) bool {
	texts := []string{text}
	if strings.Contains(text, "%") {
		tokens := linkBreak.Split(text, -1)
		for i, token := range tokens {
			if decoded, err := url.PathUnescape(token); err == nil {
				tokens[i] = decoded
			}
		}
		texts = append(texts, strings.Join(tokens, " "))
	}
	for _, text := range texts {
		if flat := urlSpaces.Replace(text); !strings.Contains(flat, "knowledge") && !strings.Contains(flat, "files") {
			continue
		}
		spaces, files := citedPlaces(f.shared.workspace, text)
		if files || slices.ContainsFunc(spaces, func(id int64) bool { return !f.isShared(id) }) {
			return false
		}
	}
	return true
}

func (f *stepFilter) onlyShared(v any, spaceKeys []string) (named int, ok bool) {
	switch v := v.(type) {
	case string:
		return 0, f.linksOnlyShared(v)
	case map[string]any:
		for key, child := range v {
			if slices.Contains(spaceKeys, strings.ToLower(strings.ToUpper(key))) {
				if child == nil {
					continue
				}
				id, isNumber := child.(json.Number)
				space, err := id.Int64()
				if !isNumber || err != nil || !f.isShared(space) {
					return 0, false
				}
				named++
				continue
			}
			n, ok := f.onlyShared(child, spaceKeys)
			if !ok || !f.linksOnlyShared(key) {
				return 0, false
			}
			named += n
		}
	case []any:
		for _, child := range v {
			n, ok := f.onlyShared(child, spaceKeys)
			if !ok {
				return 0, false
			}
			named += n
		}
	}
	return named, true
}

func (f *stepFilter) cliDetails(v any) map[string]any {
	details, _ := v.(map[string]any)
	shown := map[string]any{}
	for key, value := range details {
		switch cliDetailFields[key] {
		case detailOfSpaces:
			list, _ := value.([]any)
			var kept []any
			for _, item := range list {
				if named, ok := f.onlyShared(item, cliSpaceKeys); ok && named > 0 {
					kept = append(kept, item)
				}
			}
			if len(kept) > 0 {
				shown[key] = kept
			}
			if len(kept) < len(list) {
				shown["private"] = true
			}
		case detailOfReply:
			if _, ok := f.onlyShared(value, cliSpaceKeys); ok {
				shown[key] = value
			}
		}
	}
	return shown
}

func (f *stepFilter) docs(v any) {
	docs, _ := v.(map[string]any)
	f.at = math.MaxInt64
	f.live(docs[liveDocKey])
}

func (f *stepFilter) live(v any) {
	live, _ := v.(map[string]any)
	if _, nested := live["nestedTools"]; nested {
		f.changed = true
		delete(live, "nestedTools")
	}
	f.generation(live["generation"])
	f.tools(live["tools"])
}

func (f *stepFilter) generation(v any) {
	generation, _ := v.(map[string]any)
	f.message(generation["message"])
}

func (f *stepFilter) message(v any) {
	message, _ := v.(map[string]any)
	f.content(message["content"])
}

func (f *stepFilter) content(v any) {
	list, _ := v.([]any)
	f.parts = f.each(list, 0, f.part)
}

func (f *stepFilter) tools(v any) {
	list, _ := v.([]any)
	f.slots = f.each(list, 0, f.slot)
}

func (f *stepFilter) each(list []any, from int, redact func(int, any) (any, bool)) []bool {
	hidden := make([]bool, len(list))
	for i, item := range list {
		list[i], hidden[i] = redact(from+i, item)
	}
	return hidden
}

func (f *stepFilter) part(i int, v any) (any, bool) {
	part, _ := v.(map[string]any)
	name, _ := part["name"].(string)
	if part["type"] != "toolCall" || stepRules[name] == stepReply {
		return v, false
	}
	return f.callPlaceholder(fmt.Sprintf("live-%d", i), pendingStep), true
}

func (f *stepFilter) slot(_ int, v any) (any, bool) {
	slot, _ := v.(map[string]any)
	id, _ := slot["callId"].(string)
	name, _ := slot["name"].(string)
	call, _, found := f.callOf(id)
	shown := found && call.shown
	if stepRules[name] == stepReply && (shown || !found) {
		if details, has := slot["details"]; has {
			f.changed = true
			slot["details"] = f.cliDetails(details)
		}
		return v, false
	}
	f.changed = true
	bare := map[string]any{"callId": call.step, "name": privateStep, "status": slot["status"]}
	switch {
	case shown:
		bare["callId"], bare["name"] = id, name
	case !found:
		bare["callId"] = unnamedStep
	}
	return bare, true
}

func (f *stepFilter) patch(ops []any) []any {
	dropped, replaced := make([]bool, len(ops)), false
	for _, entries := range []bool{true, false} {
		for i, op := range ops {
			parts, _ := op.([]any)
			if len(parts) == 2 && parts[0] == "r" {
				switch {
				case i > 0:
					f.refresh()
				case entries:
					f.snapshot(parts[1])
					replaced = true
				}
				continue
			}
			var path []any
			if len(parts) > 1 {
				path, _ = parts[1].([]any)
			}
			if len(path) == 0 {
				f.refresh()
				continue
			}
			switch {
			case path[0] == "entries" && replaced:
				f.refresh()
			case path[0] == "entries" && entries:
				f.entriesOp(parts, path)
			case path[0] == "docs" && !entries:
				dropped[i] = !f.docsOp(parts, path)
			}
		}
	}
	kept := make([]any, 0, len(ops))
	for i, op := range ops {
		if dropped[i] {
			f.changed = true
			continue
		}
		kept = append(kept, op)
	}
	return kept
}

func (f *stepFilter) refresh() {
	if f.err == nil {
		f.err = errFreshSnapshot
	}
}

func (f *stepFilter) entriesOp(op, path []any) {
	if len(path) > 1 {
		if !inFileSummary(path) && !slices.Contains(path, any("transcript")) && path[len(path)-1] != providerTextKey {
			f.refresh()
		}
		return
	}
	at, count, items, ok := spliceOf(op)
	switch {
	case ok && count == 0 && at == len(f.entries):
		f.addEntries(items)
	case ok && at == 0 && len(items) == 0 && count <= len(f.entries):
		f.first += count
		f.entries = f.entries[count:]
		for _, entry := range f.entries {
			if slices.ContainsFunc(entry.answers, func(from int) bool { return from < f.first }) {
				f.refresh()
			}
		}
	default:
		f.refresh()
	}
}

func spliceOf(op []any) (at, count int, items []any, ok bool) {
	if len(op) != 5 || op[0] != "p" {
		return 0, 0, nil, false
	}
	at, atOK := slotIndex(op[2])
	count, countOK := slotIndex(op[3])
	items, itemsOK := op[4].([]any)
	return at, count, items, atOK && countOK && itemsOK
}

func (f *stepFilter) docsOp(op, path []any) bool {
	f.at = math.MaxInt64
	if len(path) > 1 && path[1] != liveDocKey {
		return true
	}
	if len(path) > 2 {
		switch path[2] {
		case "nestedTools":
			return false
		case "tools":
			return f.listOp(op, path[3:], &f.slots, f.slot, f.insideSlot)
		case "generation":
			if len(path) > 4 && path[3] == "message" && path[4] == "content" {
				return f.listOp(op, path[5:], &f.parts, f.part, f.insidePart)
			}
			if len(path) > 4 || len(path) == 4 && path[3] != "message" {
				return true
			}
		default:
			return true
		}
	}
	redact := [](func(any)){f.docs, f.live, f.generation, f.message}[len(path)-1]
	switch {
	case op[0] == "s" && len(op) == 3:
		redact(op[2])
	case op[0] == "d":
		redact(nil)
	default:
		f.refresh()
	}
	return true
}

func (f *stepFilter) listOp(op, rest []any, hidden *[]bool, redact func(int, any) (any, bool), inside func(op, rest []any, hidden bool) bool) bool {
	if len(rest) == 0 {
		if at, count, items, ok := spliceOf(op); ok && at+count <= len(*hidden) && (at+count == len(*hidden) || count == len(items) || hidden == &f.slots) {
			*hidden = slices.Replace(slices.Clone(*hidden), at, at+count, f.each(items, at, redact)...)
			return true
		}
		switch {
		case op[0] == "s" && len(op) == 3:
			list, _ := op[2].([]any)
			*hidden = f.each(list, 0, redact)
		case op[0] == "d":
			*hidden = nil
		default:
			f.refresh()
		}
		return true
	}
	i, ok := slotIndex(rest[0])
	if !ok {
		f.refresh()
		return false
	}
	if len(rest) > 1 {
		if i >= len(*hidden) {
			return rest[1] == "text" || rest[1] == "thinking"
		}
		return inside(op, rest[1:], (*hidden)[i])
	}
	switch {
	case op[0] == "s" && len(op) == 3 && i <= len(*hidden):
		if i == len(*hidden) {
			*hidden = append(*hidden, false)
		}
		op[2], (*hidden)[i] = redact(i, op[2])
	case op[0] == "d" && i < len(*hidden) && (hidden == &f.slots || i == len(*hidden)-1):
		*hidden = slices.Delete(slices.Clone(*hidden), i, i+1)
	default:
		f.refresh()
	}
	return true
}

func (f *stepFilter) insidePart(op, rest []any, hidden bool) bool {
	if rest[0] == "type" || rest[0] == "name" {
		name, _ := op[len(op)-1].(string)
		if !hidden || rest[0] == "type" || op[0] != "s" || stepRules[name] == stepReply {
			f.refresh()
		}
		return false
	}
	return !hidden
}

func (f *stepFilter) insideSlot(op, rest []any, hidden bool) bool {
	switch {
	case rest[0] == "callId" || rest[0] == "name":
		f.refresh()
		return false
	case hidden:
		return len(rest) == 1 && rest[0] == "status"
	case rest[0] != "details":
		return true
	case len(rest) > 1:
		if field, _ := rest[1].(string); cliDetailFields[field] == detailWithheld {
			return false
		}
		f.refresh()
	case op[0] == "s" && len(op) == 3:
		f.changed = true
		op[2] = f.cliDetails(op[2])
	case op[0] != "d":
		f.refresh()
	}
	return true
}
