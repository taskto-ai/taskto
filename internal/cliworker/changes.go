package cliworker

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	maxChangePath  = 512
	maxChangeTitle = 200
	maxJSONInt     = 1<<53 - 1
)

type Changed struct {
	Kind   string `json:"kind"`
	Change string `json:"change"`
	Space  int64  `json:"space"`
	Board  int64  `json:"board,omitempty"`
	Card   int64  `json:"card,omitempty"`
	App    int64  `json:"app,omitempty"`
	Record int64  `json:"record,omitempty"`
	Path   string `json:"path,omitempty"`
	Title  string `json:"title,omitempty"`
	From   string `json:"from,omitempty"`
}

func taskTool(name, input string) (string, bool) {
	if tool, found := strings.CutPrefix(name, "mcp__"+toolsServer+"__"); found {
		return tool, true
	}
	if tool, found := strings.CutPrefix(name, toolsServer+"__"); found {
		return tool, true
	}
	if tool, found := strings.CutPrefix(name, toolsServer+"."); found {
		return tool, true
	}
	if name != "use_tool" {
		return "", false
	}
	var call struct {
		ToolName string `json:"tool_name"`
	}
	if json.Unmarshal([]byte(input), &call) != nil {
		return "", false
	}
	tool, found := strings.CutPrefix(call.ToolName, toolsServer+"__")
	return tool, found
}

type changeBuild func(args, result map[string]any) *Changed

func changedOf(name, input, answer string, ok bool) *Changed {
	if !ok {
		return nil
	}
	tool, found := taskTool(name, input)
	if !found {
		return nil
	}
	build, known := changeBuilders[tool]
	if !known {
		return nil
	}
	args, argsOK := toolArgs(name, input)
	result, resultOK := jsonObject([]byte(answer))
	if !argsOK || !resultOK {
		return nil
	}
	return build(args, result)
}

func toolArgs(name, input string) (map[string]any, bool) {
	root, ok := jsonObject([]byte(input))
	if !ok {
		return nil, false
	}
	if name != "use_tool" {
		return root, true
	}
	args, ok := root["tool_input"].(map[string]any)
	return args, ok
}

func jsonObject(raw []byte) (map[string]any, bool) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return nil, false
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

func firstID(values ...any) (int64, bool) {
	for _, v := range values {
		n, ok := v.(json.Number)
		if !ok {
			continue
		}
		i, err := n.Int64()
		if err != nil || i <= 0 || i > maxJSONInt {
			continue
		}
		return i, true
	}
	return 0, false
}

func textValue(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok && s != ""
}

func titleText(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return cutRunes(s, maxChangeTitle)
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for range n {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i]
}

func docPath(args, result map[string]any, arg string) (string, bool) {
	if doc, ok := result["doc"].(map[string]any); ok {
		if s, ok := textValue(doc["path"]); ok {
			return boundedPath(s)
		}
	}
	s, ok := textValue(args[arg])
	if !ok {
		return "", false
	}
	return boundedPath(s)
}

func boundedPath(s string) (string, bool) {
	if s == "" || len(s) > maxChangePath {
		return "", false
	}
	return s, true
}

func optionalPath(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || s == "" {
		return "", true
	}
	return boundedPath(s)
}

func docChange(dynamic bool, pathArg, change string) changeBuild {
	return func(args, result map[string]any) *Changed {
		space, ok := firstID(args["space_id"])
		if !ok {
			return nil
		}
		path, ok := docPath(args, result, pathArg)
		if !ok {
			return nil
		}
		kind := change
		if dynamic {
			if _, edited := textValue(args["base_version"]); edited {
				kind = "edited"
			} else {
				kind = "created"
			}
		}
		out := &Changed{Kind: "doc", Change: kind, Space: space, Path: path}
		if pathArg != "to" {
			return out
		}
		from, ok := optionalPath(args["from"])
		if !ok {
			return nil
		}
		out.From = from
		return out
	}
}

func cardChange(change string) changeBuild {
	return func(args, result map[string]any) *Changed {
		space, ok := firstID(args["space_id"])
		if !ok {
			return nil
		}
		board, ok := firstID(result["board_id"], args["board_id"])
		if !ok {
			return nil
		}
		card, ok := firstID(result["id"], args["card_id"])
		if !ok {
			return nil
		}
		return &Changed{
			Kind: "card", Change: change, Space: space, Board: board, Card: card, Title: titleText(result["title"]),
		}
	}
}

func commentChange(args, result map[string]any) *Changed {
	space, ok := firstID(args["space_id"])
	if !ok {
		return nil
	}
	board, ok := firstID(args["board_id"])
	if !ok {
		return nil
	}
	card, ok := firstID(result["card_id"], args["card_id"])
	if !ok {
		return nil
	}
	return &Changed{Kind: "card", Change: "commented", Space: space, Board: board, Card: card}
}

func boardChange(change string) changeBuild {
	return func(args, result map[string]any) *Changed {
		space, ok := firstID(result["space_id"], args["space_id"])
		if !ok {
			return nil
		}
		board, ok := firstID(result["id"])
		if !ok {
			return nil
		}
		return &Changed{Kind: "board", Change: change, Space: space, Board: board, Title: titleText(result["name"])}
	}
}

func appChange(change string) changeBuild {
	return func(args, result map[string]any) *Changed {
		space, ok := firstID(result["space_id"], args["space_id"])
		if !ok {
			return nil
		}
		app, ok := firstID(result["id"])
		if !ok {
			return nil
		}
		return &Changed{Kind: "app", Change: change, Space: space, App: app, Title: titleText(result["name"])}
	}
}

var recordChanges = map[string]string{"insert": "created", "update": "edited", "delete": "deleted"}

func recordChange(args, result map[string]any) *Changed {
	space, ok := firstID(args["space_id"])
	if !ok {
		return nil
	}
	app, ok := firstID(args["app_id"])
	if !ok {
		return nil
	}
	record, ok := firstID(result["id"])
	if !ok {
		return nil
	}
	kind, ok := result["kind"].(string)
	if !ok {
		return nil
	}
	change, ok := recordChanges[kind]
	if !ok || result["changed"] != true {
		return nil
	}
	return &Changed{Kind: "record", Change: change, Space: space, App: app, Record: record}
}

var changeBuilders = map[string]changeBuild{
	"write_doc":            docChange(true, "path", ""),
	"move_doc":             docChange(false, "to", "moved"),
	"delete_doc":           docChange(false, "path", "deleted"),
	"restore_doc":          docChange(false, "path", "restored"),
	"create_card":          cardChange("created"),
	"update_card":          cardChange("edited"),
	"move_card":            cardChange("moved"),
	"archive_card":         cardChange("archived"),
	"restore_card":         cardChange("restored"),
	"set_blocked":          cardChange("edited"),
	"comment_card":         commentChange,
	"create_board":         boardChange("created"),
	"update_board":         boardChange("edited"),
	"create_app":           appChange("created"),
	"update_app":           appChange("edited"),
	"install_app_template": appChange("created"),
	"duplicate_app":        appChange("created"),
	"run_app_action":       recordChange,
}
