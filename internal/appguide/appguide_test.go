package appguide

import (
	"encoding/json"
	"io/fs"
	"os"
	"regexp"
	"strings"
	"testing"
)

func englishText(t *testing.T) func(key string) string {
	t.Helper()
	merged := map[string]any{}
	words := os.DirFS("../../web/src/i18n/locales/en")
	err := fs.WalkDir(words, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}
		raw, err := fs.ReadFile(words, path)
		if err != nil {
			return err
		}
		var part map[string]any
		if err := json.Unmarshal(raw, &part); err != nil {
			return err
		}
		merge(merged, part)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(key string) string {
		var at any = merged
		for _, part := range strings.Split(key, ".") {
			next, ok := at.(map[string]any)
			if !ok {
				return ""
			}
			at = next[part]
		}
		text, _ := at.(string)
		return text
	}
}

func merge(into, from map[string]any) {
	for key, value := range from {
		child, isMap := value.(map[string]any)
		held, heldMap := into[key].(map[string]any)
		if isMap && heldMap {
			merge(held, child)
			continue
		}
		into[key] = value
	}
}

var tabEntry = regexp.MustCompile(`\{\s*tab: '([^']+)',\s*label: '([^']+)',\s*area: '([^']+)',\s*group: '([^']+)',?([^}]*)\}`)

func TestTheSettingsScreensAreTheWebAppsTabs(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/settings/areas.ts")
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)
	from, to := strings.Index(source, "export const TABS"), strings.Index(source, "const MOVED")
	if from < 0 || to < from {
		t.Fatal("web/src/settings/areas.ts no longer has TABS before MOVED")
	}
	table := source[from:to]
	text := englishText(t)
	want := map[string]Screen{}
	for _, m := range tabEntry.FindAllStringSubmatch(table, -1) {
		screen := Screen{ID: m[3] + "/" + m[1], Area: m[3], Section: m[3], Item: m[1], Title: text(m[2]), Label: m[2], Group: text(m[4])}
		if strings.Contains(m[5], "computers: true") {
			screen.Needs = NeedsComputers
		}
		if strings.Contains(m[5], "orgAdmin: true") {
			screen.Needs = NeedsOrgAdmin
		}
		want[screen.ID] = screen
	}
	if len(want) != strings.Count(table, "tab: '") || len(want) < 40 {
		t.Fatalf("read %d tabs of %d in web/src/settings/areas.ts", len(want), strings.Count(table, "tab: '"))
	}
	seen := 0
	for _, screen := range Screens() {
		if screen.Area == AreaMain {
			continue
		}
		seen++
		if tab, ok := want[screen.ID]; !ok || tab != screen {
			t.Errorf("screens.json has %+v, the web app's tab is %+v (found %v)", screen, tab, ok)
		}
	}
	if seen != len(want) {
		t.Errorf("screens.json has %d settings screens, the web app has %d tabs", seen, len(want))
	}
}

func TestTheMainScreensAreRoutesOfTheWebAppWithItsWords(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/routePath.ts")
	if err != nil {
		t.Fatal(err)
	}
	routines, err := os.ReadFile("../../web/src/routines/RoutinesPage.tsx")
	if err != nil {
		t.Fatal(err)
	}
	text := englishText(t)
	ids := map[string]bool{}
	for _, screen := range Screens() {
		if ids[screen.ID] {
			t.Errorf("%s is listed twice", screen.ID)
		}
		ids[screen.ID] = true
		if screen.Title == "" || text(screen.Label) != screen.Title {
			t.Errorf("%s: title %q, the web app says %q for %s", screen.ID, screen.Title, text(screen.Label), screen.Label)
		}
		if !strings.Contains(string(raw), "'"+screen.Section+"'") {
			t.Errorf("%s: %q is not a page of web/src/routePath.ts", screen.ID, screen.Section)
		}
		if screen.Area == AreaMain && screen.Item != "" && !strings.Contains(string(routines), "'"+screen.Item+"'") {
			t.Errorf("%s: the item %q is not the routines page's", screen.ID, screen.Item)
		}
	}
	for _, id := range []string{"home", "conversations", "routines", "boards", "apps", "knowledge", "files", "notifications"} {
		if !ids[id] {
			t.Errorf("the main screen %s is missing", id)
		}
	}
}

func TestAScreenIsOfferedByAreaAndNeed(t *testing.T) {
	count := func(v Viewer) map[string]int {
		out := map[string]int{}
		for _, s := range ScreensFor(v) {
			out[s.Area]++
		}
		return out
	}
	member := count(Viewer{})
	if member[AreaMain] == 0 || member[AreaSettings] == 0 || member[AreaAdmin] != 0 || member[AreaServer] != 0 {
		t.Fatalf("a member is offered %v", member)
	}
	admin := count(Viewer{Admin: true})
	if admin[AreaAdmin] == 0 || admin[AreaServer] != 0 {
		t.Fatalf("an admin is offered %v", admin)
	}
	if got := count(Viewer{Operator: true}); got[AreaServer] != 0 {
		t.Fatalf("an operator who is no admin of the workspace is offered %v", got)
	}
	if got := count(Viewer{Admin: true, Operator: true}); got[AreaServer] == 0 {
		t.Fatalf("an operator is offered %v", got)
	}
	offered := func(v Viewer, id string) bool {
		for _, s := range ScreensFor(v) {
			if s.ID == id {
				return true
			}
		}
		return false
	}
	if offered(Viewer{}, "settings/computers") || !offered(Viewer{Computers: true}, "settings/computers") {
		t.Fatal("Your computers is offered only where paired computers are on")
	}
	if offered(Viewer{}, "settings/organization-members") || !offered(Viewer{OrgAdmin: true}, "settings/organization-members") {
		t.Fatal("Organization is offered only to an org admin")
	}
}

func TestAScreensPath(t *testing.T) {
	for id, want := range map[string]string{
		"home":            "/w/7/home",
		"routines":        "/w/7/conversations/routines",
		"settings/tokens": "/w/7/settings/tokens",
		"admin/members":   "/w/7/admin/members",
		"server/status":   "/w/7/server/status",
	} {
		screen, ok := FindScreen(id)
		if !ok || screen.Path(7) != want {
			t.Errorf("%s: path %q (found %v), want %q", id, screen.Path(7), ok, want)
		}
	}
}

func TestTheCommandsAreThePalettesWithItsWords(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/palette/actions.ts")
	if err != nil {
		t.Fatal(err)
	}
	text := englishText(t)
	if len(Commands()) == 0 {
		t.Fatal("no commands")
	}
	for _, c := range Commands() {
		if !strings.Contains(string(raw), "id: '"+c.Palette+"'") {
			t.Errorf("%s: the palette has no action %q", c.ID, c.Palette)
		}
		if said := text("palette.actions." + c.Palette); said == "" || said != c.Title {
			t.Errorf("%s: title %q, the palette says %q", c.ID, c.Title, said)
		}
		if found, ok := FindCommand(c.ID); !ok || found != c {
			t.Errorf("%s is not found by its id", c.ID)
		}
	}
}

func TestEveryTopicNamesScreensThatExist(t *testing.T) {
	topics := Topics()
	if len(topics) != len(order) {
		t.Fatalf("%d topics, %d in the order", len(topics), len(order))
	}
	for i, topic := range topics {
		if topic.ID != order[i] {
			t.Errorf("topic %d is %s, the order says %s", i, topic.ID, order[i])
		}
		if len(topic.Body) < 200 || len(topic.Body) > 8<<10 {
			t.Errorf("%s: a body of %d bytes", topic.ID, len(topic.Body))
		}
		for _, id := range topic.Screens {
			if _, ok := FindScreen(id); !ok {
				t.Errorf("%s names the screen %q, which doesn't exist", topic.ID, id)
			}
		}
		if found, ok := FindTopic(topic.ID); !ok || found.Body != topic.Body {
			t.Errorf("%s is not found by its id", topic.ID)
		}
	}
	if _, ok := FindTopic("nothing"); ok {
		t.Error("an unknown topic was found")
	}
}

func TestSearchFindsTopicsByEveryWord(t *testing.T) {
	ids := func(query string) []string {
		var out []string
		for _, topic := range Search(query) {
			out = append(out, topic.ID)
		}
		return out
	}
	if got := ids(""); len(got) != len(order) {
		t.Fatalf("an empty query finds %v", got)
	}
	if got := strings.Join(ids("ROUTINE paused schedule"), ","); !strings.Contains(got, "routines") {
		t.Fatalf("routine paused schedule finds %q", got)
	}
	if got := ids("zzzznotaword"); len(got) != 0 {
		t.Fatalf("a word in no topic finds %v", got)
	}
}

func TestATopicFileIsReadStrictly(t *testing.T) {
	for name, raw := range map[string]string{
		"no body":        "title: A\nsummary: B\n\n",
		"no summary":     "title: A\n\nbody",
		"unknown header": "title: A\nsummary: B\ncolour: red\n\nbody",
		"no blank line":  "title: A\nsummary: B",
		"empty value":    "title:\nsummary: B\n\nbody",
	} {
		if _, err := parseTopic("x", raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	topic, err := parseTopic("x", "title: A\nsummary: B\nscreens: home, boards\ntools: list_spaces\n\nbody")
	if err != nil || topic.Title != "A" || len(topic.Screens) != 2 || topic.Tools[0] != "list_spaces" || topic.Body != "body" {
		t.Fatalf("topic = %+v, %v", topic, err)
	}
	windows, err := parseTopic("x", "title: A\r\nsummary: B\r\nscreens: home, boards\r\n\r\nfirst\r\n\r\nsecond\r\n")
	if err != nil || windows.Title != "A" || windows.Summary != "B" || len(windows.Screens) != 2 || windows.Body != "first\n\nsecond" {
		t.Fatalf("a topic with Windows line ends = %+v, %v", windows, err)
	}
}
