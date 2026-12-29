package conversations

import (
	"encoding/json"
	"fmt"
	"html"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/appguide"
)

const nearlyTeamSpace = 31

type linkForm struct {
	Section string `json:"section"`
	Item    string `json:"item"`
	Path    string `json:"path"`
	Names   string `json:"names"`
}

func (l linkForm) address(workspace, space int, name string, whole bool) string {
	fill := strings.NewReplacer("{workspace}", strconv.Itoa(workspace), "{space}", strconv.Itoa(space), "{path}", name, "{id}", "7", "{page}", "main")
	if l.Path != "" {
		return fill.Replace(l.Path)
	}
	route := fmt.Sprintf("/w/%d/%s", workspace, l.Section)
	if l.Item == "" {
		return route
	}
	item := fill.Replace(l.Item)
	if whole {
		item = url.PathEscape(item)
		item = strings.ReplaceAll(item, ":", "%3A")
	}
	return route + "/" + item
}

func linkForms(t testing.TB) []linkForm {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "step_links.json"))
	if err != nil {
		t.Fatal(err)
	}
	var forms struct {
		Web []linkForm `json:"web"`
		API []linkForm `json:"api"`
	}
	if err := json.Unmarshal(raw, &forms); err != nil || len(forms.Web) == 0 || len(forms.API) == 0 {
		t.Fatalf("%d and %d forms, %v", len(forms.Web), len(forms.API), err)
	}
	return append(forms.Web, forms.API...)
}

func newLinkFilter() *stepFilter {
	return &stepFilter{reader: onlyTeamSpace(), known: map[int64]readerSpace{}, at: later}
}

func TestEveryFormOfAddressIsDecidedByTheSpaceItNames(t *testing.T) {
	sections := map[string]bool{}
	for _, form := range linkForms(t) {
		sections[form.Section] = true
		for _, whole := range []bool{false, true} {
			for _, c := range []struct {
				workspace, space int
				want             bool
			}{
				{1, teamSpace, form.Names != "private"},
				{1, ownersSpace, form.Names == "nothing"},
				{1, nearlyTeamSpace, form.Names == "nothing"},
				{2, teamSpace, form.Section == "" && !strings.Contains(form.Path, "{workspace}")},
			} {
				link := form.address(c.workspace, c.space, "plan.md", whole)
				if got := newLinkFilter().linksOnlyReadable("see [it](" + link + "), please"); got != c.want {
					t.Errorf("%s shows = %v, want %v", link, got, c.want)
				}
			}
		}
	}
	for section := range webItems {
		if !sections[section] {
			t.Errorf("no form of %s is listed in step_links.json", section)
		}
	}
	for section := range sections {
		if _, known := webItems[section]; !known && section != "" {
			t.Errorf("the rule has no section %s", section)
		}
	}
}

func TestEveryScreenOfTheAppStaysInAStep(t *testing.T) {
	for _, screen := range appguide.Screens() {
		if path := screen.Path(1); !newLinkFilter().linksOnlyReadable(path) {
			t.Errorf("%s is withheld", path)
		}
	}
}

func TestEveryRouteOfTheAPINamesItsWorkspaceSpaceAndConversationWhereTheRuleReadsThem(t *testing.T) {
	route := regexp.MustCompile(`"(?:[A-Z]+ )?(/api/[^" ]*)"`)
	files, err := filepath.Glob(filepath.Join("..", "*", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		code, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range route.FindAllStringSubmatch(string(code), -1) {
			for id, places := range map[string][]string{
				"{workspace}":    {"/api/workspaces/{workspace}", "/api/me/workspaces/{workspace}", "/api/organization/workspaces/{workspace}"},
				"{space}":        {"/api/workspaces/{workspace}/spaces/{space}"},
				"{conversation}": {"/api/workspaces/{workspace}/conversations/{conversation}"},
			} {
				before, _, named := strings.Cut(m[1], id)
				if !named {
					continue
				}
				seen++
				known := false
				for _, place := range places {
					known = known || before+id == place
				}
				if !known {
					t.Errorf("%s: the steps' rule doesn't read the %s of %s", file, id, m[1])
				}
			}
		}
	}
	if seen < 100 {
		t.Fatalf("found %d routes that name something, want them all", seen)
	}
}

func TestAnAddressWrittenAnyWayIsReadAsTheOneItOpens(t *testing.T) {
	deep := func(text string, times int) string {
		for range times {
			text = url.QueryEscape(text)
		}
		return text
	}
	private, shared := "/w/1/knowledge/1:"+hush+".md", "/w/1/knowledge/3:plan.md"
	for name, text := range map[string]string{
		"the download address":        "/api/workspaces/1/spaces/1/docs/" + hush + ".md?raw=true",
		"another workspace":           "/w/2/knowledge/3:" + hush + ".md",
		"double-encoded":              deep(private, 2),
		"encoded without an end":      deep(private, 40),
		"decimal entities":            "&#47;w&#47;1&#47;knowledge&#47;1&#58;" + hush,
		"named entities":              "&sol;w&sol;1&sol;knowledge&sol;1&colon;" + hush,
		"entities in entities":        "&amp;#x2f;w/1/knowledge/1&amp;colon;" + hush,
		"entities around percent":     "/w/1/knowledge/1&#37;3A" + hush,
		"JSON in a text":              `{"to":"\/w\/1\/knowledge\/1:` + hush + `"}`,
		"JSON's own escapes":          `\u002fw\u002f1\u002fknowledge/1:` + hush,
		"dots up from a shared one":   "/w/1/knowledge/3:a/../1:" + hush,
		"dots up from a page":         "/w/1/home/../knowledge/1:" + hush,
		"dots with a space before":    "/w/1/knowledge/3:a%20b/../../knowledge/1:" + hush,
		"dots after a quote":          "/w/1/knowledge/3:a%22b/../../knowledge/1:" + hush,
		"dots after parentheses":      "[a](/w/1/knowledge/3:a(b)/../../knowledge/1:" + hush + ")",
		"dots after an apostrophe":    "/w/1/knowledge/3:a'b/../../knowledge/1:" + hush,
		"dots after a real space":     "[a](</w/1/knowledge/3:a b/../1:" + hush + ">)",
		"dots after a line break":     "/w/1/knowledge/3:a/\n../1:" + hush,
		"dots after brackets inside":  "[a](/w/1/knowledge/3:a[b](../../1:" + hush + "))",
		"dots after a link's text":    "[a](</w/1/knowledge/3:a [b](../../1:" + hush + ">)",
		"the same, as entities":       "[a](&lt;/w/1/knowledge/3:a [b](../../1:" + hush + "&gt;)",
		"dots before a root":          shared + "\n\n[a](../.." + private + ")",
		"dots before no known form":   shared + "\n\n[a](../../w/1/archive/3:" + hush + ")",
		"dots in the root":            "/w/./1/knowledge/1:" + hush,
		"dots after another API":      "/api/v1/../workspaces/1/spaces/1/docs/" + hush,
		"backslashes":                 `\w\1\knowledge\1:` + hush,
		"two slashes":                 "/w//1//knowledge/1:" + hush,
		"a line break inside":         "/w/1/know\nledge/1:" + hush,
		"a line break in the number":  "/w/1/knowledge/3\n1:" + hush,
		"a space before the item":     "/w/1/knowledge/ 1:" + hush,
		"zero-width characters":       "/w/1/know\u200bledge/\u20601:" + hush,
		"an encoded zero-width one":   "/w/1/knowledge/%E2%80%8B1:" + hush,
		"capitals":                    "/W/1/Knowledge/1:" + hush,
		"protocol-relative":           "//taskto.example.com/w/1/knowledge/1:" + hush,
		"no first slash":              "w/1/knowledge/1:" + hush,
		"a number out of range":       "/w/1/knowledge/99999999999999999999:" + hush,
		"a number that isn't one":     "/w/1/knowledge/one:" + hush,
		"a workspace that isn't one":  "/w/{workspace}/knowledge/1:" + hush,
		"an unknown section":          "/w/1/archive/3:" + hush,
		"an unknown item":             "/w/1/apps/archive-3-" + hush,
		"a page with something after": "/w/1/home?doc=" + hush,
		"a shared one with a query":   "/w/1/knowledge/3?next=1:" + hush,
		"a shared one before it":      shared + "\n" + private,
		"a search":                    "/api/workspaces/1/search?q=" + hush,
		"plus for a space":            "/w/1/+knowledge/1:" + hush,
		"a doubled JSON escape":       `/api/workspaces/1/spaces/3\\u0031/docs/` + hush,
		"an entity with no end":       "&#47w&#47&#49&#47knowledge&#47&#49:" + hush,
		"a broken API search":         "/api/work\nspaces/1/search/cards?q=" + hush,
		"a conversation":              "[" + hush + "](/w/1/conversations/5)",
	} {
		if newLinkFilter().linksOnlyReadable(text) {
			t.Errorf("%s shows: %s", name, text)
		}
	}
	for name, text := range map[string]string{
		"no address":              "50% of a/b & c\\d, see ../notes",
		"another site":            "https://wiki.example.com/w/index.php?title=Plan and https://api.example.com/api/v1/users/5",
		"a relative path":         "import '../x' from /api/foo, see src/w/x.go",
		"a shorthand":             "coffee w/ 3/4 cup and tea w/o milk",
		"a shared document":       "[plan](" + shared + "), then **" + shared + "**.",
		"a list of links":         "- /w/1/home\n- /w/1/boards/3:2\n- /w/1/apps/3-4\n- " + shared + "\n",
		"encoded once":            "https://taskto.example.com" + strings.Replace(shared, ":", "%3A", 1),
		"encoded in a query":      "https://example.com/?to=" + deep(shared, 1),
		"the download address":    "/api/workspaces/1/spaces/3/docs/plans/my%20plan.md?raw=true&v=2",
		"a sentence":              "Open /w/1/settings/profile, or /w/1/files. Then /w/1/knowledge/3!",
		"a line that goes on":     "Open /w/1/home\nthen /w/1/conversations\nand 5 more",
		"a number after a link":   "See /w/1/boards/3 2 days before launch.",
		"a relative link after":   "[Plan](" + shared + ")\n\nThen read the [Guide](../../docs/guide.md) and [it](./b.md).",
		"a relative link before":  "Read the [Guide](../../docs/guide.md)\n\n[Plan](" + shared + ")",
		"one on the same line":    "[My plan](/w/1/knowledge/3:my%20plan.md) and [Guide](../guide.md)",
		"a name with other marks": "/w/1/knowledge/3:Ação & plano (v2) – 100%.md",
	} {
		if !newLinkFilter().linksOnlyReadable(text) {
			t.Errorf("%s is withheld: %s", name, text)
		}
	}
}

func TestALongTextIsReadInLinearTime(t *testing.T) {
	allocated := func(text string) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		newLinkFilter().linksOnlyReadable(text)
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	took := func(text string) time.Duration {
		start := time.Now()
		newLinkFilter().linksOnlyReadable(text)
		return time.Since(start)
	}
	for name, text := range map[string]struct{ start, unit string }{
		"shared links": {"", "/w/1/knowledge/3:a "}, "roots": {"", "/w/1/"}, "apis": {"", "/api/x"}, "dots": {"", "/w/x...."},
		"slashes": {"", "/"}, "percents": {"", "%25"}, "pages": {"", "/w/1/home....."}, "entities": {"", "&amp;"},
		"digits": {"", "/w/1/knowledge/3"}, "breaks": {"", "\n1 "}, "backslashes": {"", `\u002f`},
		"one long number": {"/w/", "1"}, "digits and spaces": {"/w/1", " 1"}, "a space's digits and spaces": {"/w/1/knowledge/3", " 1"},
		"encoded digits and spaces": {"/w/1", "%201"}, "API paths": {"", "/api/workspaces/1/members"}, "API paths with more": {"", "api/workspaces/1/members/w/ "}, "API paths of a person": {"", "/api/me/tokens"},
		"API paths in one": {"/api/me", "/x-api/me"}, "relative links": {"", " [a](../../b)"}, "unfinished relative links": {"", " [a](../.."},
	} {
		t.Run(name, func(t *testing.T) {
			whole := func(size int) string { return text.start + strings.Repeat(text.unit, size/len(text.unit)) }
			small, large := allocated(whole(1<<16)), allocated(whole(1<<18))
			if large > 7*small+1<<20 {
				t.Fatalf("four times the text allocated %d instead of %d", large, small)
			}
			brief, long := took(whole(1<<17)), took(whole(1<<19))
			if long > 10*brief+time.Second {
				t.Errorf("four times the text took %s instead of %s", long, brief)
			}
		})
	}
}

type linkWriter struct{ *rand.Rand }

func (r linkWriter) one(of ...string) string { return of[r.IntN(len(of))] }

func (r linkWriter) chance(in int) bool { return r.IntN(in) == 0 }

func (r linkWriter) escaped(link string, rare int) string {
	named := map[byte]string{'/': "&sol;", ':': "&colon;", '%': "&percnt;", '.': "&period;", '?': "&quest;", '#': "&num;"}
	codec := r.IntN(3)
	mark := []byte{'%', '&', '\\'}[codec]
	var out strings.Builder
	for i := range len(link) {
		b := link[i]
		if b >= 0x80 || b != mark && !r.chance(rare) {
			out.WriteByte(b)
			continue
		}
		name, ok := named[b]
		switch {
		case codec == 0:
			fmt.Fprintf(&out, r.one("%%%02X", "%%%02x"), b)
		case codec == 2:
			fmt.Fprintf(&out, `\u%04x`, b)
		case ok && r.chance(2):
			out.WriteString(name)
		default:
			fmt.Fprintf(&out, r.one("&#%d;", "&#x%x;", "&#%04d;"), b)
		}
	}
	return out.String()
}

func (r linkWriter) between(link string, rare int, marks ...string) string {
	var out strings.Builder
	for i := range len(link) {
		if link[i] < 0x80 && r.chance(rare) {
			out.WriteString(r.one(marks...))
		}
		out.WriteByte(link[i])
	}
	return out.String()
}

func (r linkWriter) disguised(link string) string {
	if r.chance(3) {
		parts := strings.Split(link, "/")
		for i := 1; i < len(parts); i++ {
			switch r.IntN(10) {
			case 0:
				parts[i] = "./" + parts[i]
			case 1:
				parts[i] = r.one("home", "x", "3:plan.md", "a b") + "/../" + parts[i]
			case 2:
				parts[i] = "/" + parts[i]
			}
		}
		link = strings.Join(parts, "/")
	}
	link = r.one("", "", "https://taskto.example.com", "//taskto.example.com", "HTTPS://user@taskto.example.com:8443", "https://example.com/?to=") + link
	if r.chance(4) {
		link = strings.ReplaceAll(link, "/", r.one(`\`, `\/`, `/\`))
	}
	if r.chance(4) {
		link = r.between(link, 6, "\u200b", "\u200d", "\u2060", "\ufeff", "\u00ad", "\ufe0f", "\u034f")
	}
	if r.chance(4) {
		link = r.between(link, 8, "\n", "\t", "\r\n")
	}
	if r.chance(5) {
		link = strings.Replace(link, "/", r.one("/ ", " /", "/\u00a0", " / "), 1+r.IntN(4))
	}
	if r.chance(4) {
		link = strings.NewReplacer("/w/", "/W/", "knowledge", "Knowledge", "api", "API", "spaces", "Spaces").Replace(link)
	}
	for range r.IntN(4) {
		switch r.IntN(4) {
		case 0:
			link = url.QueryEscape(link)
		case 1:
			link = html.EscapeString(link)
		default:
			link = r.escaped(link, 1+r.IntN(8))
		}
	}
	return link
}

func (r linkWriter) ordinary(link string) string {
	link = r.one("", "https://taskto.example.com", "//taskto.example.com") + link
	switch r.IntN(5) {
	case 0:
		link = "https://example.com/?to=" + url.QueryEscape(link)
	case 1:
		link = html.EscapeString(link)
	}
	return link
}

func (r linkWriter) around(link string) string {
	shared := "/w/1/knowledge/3:plan.md"
	return r.one("", "see ", "50% & more\n\n", "[plan]("+shared+") and ", "- "+shared+"\n- ", "/w/1/home, ", "a/b ", "é – ",
		"["+shared+"]("+shared+")\n\nthe [guide](../../docs/guide.md), ", "/w/1/boards/3 2 days before ") +
		r.one("%s", "[a name](%s)", "<%s>", `"%s"`, "**%s**", "(%s)", "`%s`", `<a href="%s">it</a>`, "| %s |") +
		r.one("", ".", " and more", "\nthen 5 things", "\n- "+shared, ", or /w/1/settings/profile", "\n\nThe [guide](../../docs/guide.md)", " 2 days before")
}

func readLinks(text string) []string {
	apart, _ := linkReading{}.plain(text)
	joined, _ := linkReading{joined: true}.plain(text)
	return []string{apart, joined}
}

func attackLinks(t *testing.T, seed uint64, forms []linkForm, rounds int) {
	r := linkWriter{rand.New(rand.NewPCG(seed, 42))}
	for range rounds {
		form := forms[r.IntN(len(forms))]
		if form.Names != "nothing" {
			workspace, space := 1, []int{ownersSpace, foreignSpace, nearlyTeamSpace, 999}[r.IntN(4)]
			if r.chance(4) {
				workspace, space = 2, teamSpace
			}
			planted := r.disguised(form.address(workspace, space, r.one("", "a/", "a%20b/")+hush+".md", r.chance(2)))
			text := strings.Replace(r.around(planted), "%s", planted, 1)
			if newLinkFilter().linksOnlyReadable(text) {
				t.Fatalf("seed %d: a private %s%s link shows: %q, read as %q", seed, form.Section, form.Path, text, readLinks(text))
			}
		}
		if form.Names != "private" {
			plain := r.ordinary(form.address(1, teamSpace, r.one("plan.md", "a/plan.md", "Plans 2030/a.md", "ação.md"), form.Section != ""))
			text := strings.Replace(r.around(plain), "%s", plain, 1)
			if !newLinkFilter().linksOnlyReadable(text) {
				t.Fatalf("seed %d: an ordinary shared %s%s link is withheld: %q, read as %q", seed, form.Section, form.Path, text, readLinks(text))
			}
		}
	}
}

func TestRandomlyWrittenLinksNeverShowAPrivateDocument(t *testing.T) {
	seeds, forms := uint64(20), linkForms(t)
	if more, err := strconv.ParseUint(os.Getenv("TASKTO_LINK_SEEDS"), 10, 64); err == nil {
		seeds = more
	}
	first, _ := strconv.ParseUint(os.Getenv("TASKTO_LINK_FIRST_SEED"), 10, 64)
	for seed := first; seed < first+seeds; seed++ {
		attackLinks(t, seed, forms, 1000)
	}
}
