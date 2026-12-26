package appguide

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

//go:embed screens.json
var screensJSON []byte

//go:embed topics/*.md
var topicFiles embed.FS

const (
	AreaMain     = "main"
	AreaSettings = "settings"
	AreaAdmin    = "admin"
	AreaServer   = "server"

	NeedsComputers = "computers"
	NeedsOrgAdmin  = "org_admin"
)

type Screen struct {
	ID      string `json:"id"`
	Area    string `json:"area"`
	Section string `json:"section"`
	Item    string `json:"item,omitempty"`
	Title   string `json:"title"`
	Label   string `json:"label"`
	Group   string `json:"group,omitempty"`
	Needs   string `json:"needs,omitempty"`
}

type Viewer struct {
	Admin     bool
	Operator  bool
	OrgAdmin  bool
	Computers bool
}

func (s Screen) Offered(v Viewer) bool {
	switch s.Area {
	case AreaAdmin:
		if !v.Admin {
			return false
		}
	case AreaServer:
		if !v.Admin || !v.Operator {
			return false
		}
	}
	switch s.Needs {
	case NeedsComputers:
		return v.Computers
	case NeedsOrgAdmin:
		return v.OrgAdmin
	}
	return true
}

func (s Screen) Path(workspace int64) string {
	path := "/w/" + strconv.FormatInt(workspace, 10) + "/" + s.Section
	if s.Item == "" {
		return path
	}
	return path + "/" + url.PathEscape(s.Item)
}

var loadScreens = sync.OnceValue(func() []Screen {
	var screens []Screen
	if err := json.Unmarshal(screensJSON, &screens); err != nil {
		panic("appguide: screens.json: " + err.Error())
	}
	return screens
})

func Screens() []Screen {
	return append([]Screen(nil), loadScreens()...)
}

func ScreensFor(v Viewer) []Screen {
	var out []Screen
	for _, s := range loadScreens() {
		if s.Offered(v) {
			out = append(out, s)
		}
	}
	return out
}

func FindScreen(id string) (Screen, bool) {
	for _, s := range loadScreens() {
		if s.ID == id {
			return s, true
		}
	}
	return Screen{}, false
}

type Command struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Palette string `json:"-"`
}

var commands = []Command{
	{ID: "new_conversation", Title: "New conversation", Palette: "newConversation"},
	{ID: "build_app", Title: "Build an app", Palette: "buildApp"},
	{ID: "browse_templates", Title: "Browse templates", Palette: "browseTemplates"},
	{ID: "theme_light", Title: "Light theme", Palette: "themeLight"},
	{ID: "theme_dark", Title: "Dark theme", Palette: "themeDark"},
	{ID: "theme_system", Title: "System theme", Palette: "themeSystem"},
}

func Commands() []Command {
	return append([]Command(nil), commands...)
}

func FindCommand(id string) (Command, bool) {
	for _, c := range commands {
		if c.ID == id {
			return c, true
		}
	}
	return Command{}, false
}

type Topic struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Screens []string `json:"screens,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	Body    string   `json:"body,omitempty"`
}

var order = []string{
	"overview",
	"conversations",
	"files-and-docs",
	"boards",
	"apps",
	"search",
	"routines",
	"skills",
	"desk",
	"notifications",
	"settings",
	"workspace-admin",
	"agents-and-mcp",
}

var loadTopics = sync.OnceValue(func() []Topic {
	names, err := fs.Glob(topicFiles, "topics/*.md")
	if err != nil {
		panic("appguide: " + err.Error())
	}
	if len(names) != len(order) {
		panic(fmt.Sprintf("appguide: %d topic files, %d in the order", len(names), len(order)))
	}
	topics := make([]Topic, 0, len(order))
	for _, id := range order {
		raw, err := topicFiles.ReadFile("topics/" + id + ".md")
		if err != nil {
			panic("appguide: " + err.Error())
		}
		topic, err := parseTopic(id, string(raw))
		if err != nil {
			panic("appguide: topics/" + id + ".md: " + err.Error())
		}
		topics = append(topics, topic)
	}
	return topics
})

func parseTopic(id, raw string) (Topic, error) {
	head, body, found := strings.Cut(strings.ReplaceAll(raw, "\r\n", "\n"), "\n\n")
	if !found {
		return Topic{}, fmt.Errorf("no blank line after the header")
	}
	topic := Topic{ID: id, Body: strings.TrimSpace(body)}
	for _, line := range strings.Split(head, "\n") {
		key, value, ok := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		if !ok || value == "" {
			return Topic{}, fmt.Errorf("header line %q", line)
		}
		switch key {
		case "title":
			topic.Title = value
		case "summary":
			topic.Summary = value
		case "screens":
			topic.Screens = list(value)
		case "tools":
			topic.Tools = list(value)
		default:
			return Topic{}, fmt.Errorf("unknown header %q", key)
		}
	}
	if topic.Title == "" || topic.Summary == "" || topic.Body == "" {
		return Topic{}, fmt.Errorf("title, summary and a body are required")
	}
	return topic, nil
}

func list(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func Topics() []Topic {
	return append([]Topic(nil), loadTopics()...)
}

func FindTopic(id string) (Topic, bool) {
	for _, t := range loadTopics() {
		if t.ID == id {
			return t, true
		}
	}
	return Topic{}, false
}

func Search(query string) []Topic {
	words := strings.Fields(strings.ToLower(query))
	var out []Topic
	for _, t := range loadTopics() {
		text := strings.ToLower(t.ID + " " + t.Title + " " + t.Summary + " " + t.Body)
		matches := true
		for _, word := range words {
			if !strings.Contains(text, word) {
				matches = false
				break
			}
		}
		if matches {
			out = append(out, t)
		}
	}
	return out
}
