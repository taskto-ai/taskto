package democompany

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

const alderfrost = "../../demo/alderfrost"

func read(t *testing.T) *Company {
	t.Helper()
	c, err := Read(os.DirFS(alderfrost))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func testWords(c *Company, today time.Time) words {
	w := words{today: today, people: map[string]person{}}
	for i, p := range c.People {
		w.people[p.Key] = person{id: int64(i + 1), name: p.Name}
	}
	return w
}

func TestEveryDocumentIsListedOnceAndFullyExpanded(t *testing.T) {
	c := read(t)
	w := testWords(c, time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC))
	for _, s := range c.Spaces {
		listed, paths := []string{}, []string{}
		for _, d := range s.Docs {
			raw, err := os.ReadFile(path.Join(alderfrost, s.Key, "docs", d.File))
			if err != nil {
				t.Fatal(err)
			}
			text, err := w.expand(string(raw))
			if err != nil {
				t.Errorf("%s/%s: %v", s.Key, d.File, err)
			}
			if strings.Contains(text, "{{") {
				t.Errorf("%s/%s still has a placeholder", s.Key, d.File)
			}
			name := d.Path
			if name == "" {
				name = d.File
			}
			if name, err = w.expand(name); err != nil {
				t.Error(err)
			}
			listed, paths = append(listed, d.File), append(paths, name)
		}
		slices.Sort(listed)
		if len(slices.Compact(slices.Clone(listed))) != len(listed) {
			t.Errorf("%s lists a file twice", s.Key)
		}
		found := []string{}
		err := fs.WalkDir(os.DirFS(path.Join(alderfrost, s.Key, "docs")), ".", func(name string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				found = append(found, name)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(found)
		if !slices.Equal(found, listed) {
			t.Errorf("%s: files %v, listed %v", s.Key, found, listed)
		}
		checkLinks(t, w, s, paths)
	}
}

var docLink = regexp.MustCompile(`\]\((?:<([^>]+)>|([^)\s]+))\)`)

func checkLinks(t *testing.T, w words, s Space, paths []string) {
	t.Helper()
	for i, d := range s.Docs {
		raw, err := os.ReadFile(path.Join(alderfrost, s.Key, "docs", d.File))
		if err != nil {
			t.Fatal(err)
		}
		text, err := w.expand(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range docLink.FindAllStringSubmatch(text, -1) {
			target := path.Join(path.Dir(paths[i]), m[1]+m[2])
			if !slices.Contains(paths, target) {
				t.Errorf("%s/%s links to %s, which isn't there", s.Key, d.File, target)
			}
		}
	}
	for _, b := range s.Boards {
		for _, card := range b.Cards {
			for _, d := range card.Docs {
				if d, err := w.expand(d); err != nil || !slices.Contains(paths, d) {
					t.Errorf("the card %q names %s, which isn't there (%v)", card.Title, d, err)
				}
			}
		}
	}
}

func TestRelativeDaysLeaveTheWeekend(t *testing.T) {
	w := words{today: time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)}
	for text, want := range map[string]string{
		"{{date:0}}":         "2026-12-31",
		"{{date:+2}}":        "2027-01-04",
		"{{date:-5}}":        "2026-12-25",
		"{{day:+14}}":        "Thursday, January 14",
		"{{at:-2 09:30}}":    "2026-12-29T09:30:00Z",
		"{{year}}":           "2026",
		"a {{date:+1}} b {}": "a 2027-01-01 b {}",
	} {
		if got, err := w.expand(text); err != nil || got != want {
			t.Errorf("%s = %q %v, want %q", text, got, err, want)
		}
	}
	for _, text := range []string{"{{date:soon}}", "{{at:-2}}", "{{mention:nobody}}", "{{other:1}}"} {
		if got, err := w.expand(text); err == nil {
			t.Errorf("%s = %q, want an error", text, got)
		}
	}
}

func TestAReachableAddressOrAHiddenMemberIsRefused(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"a real address": func(c map[string]any) {
			c["people"].([]any)[0].(map[string]any)["email"] = "maya@alderfrost.com"
		},
		"a member who should not see the space": func(c map[string]any) {
			c["hidden"] = []any{map[string]any{"person": "sam", "space": "finance"}}
		},
		"a presenter who is no admin": func(c map[string]any) { c["presenter"] = "tom" },
		"an unknown field":            func(c map[string]any) { c["surprise"] = true },
	} {
		files := fstest.MapFS{}
		for _, file := range []string{"company.json", "company/space.json", "service/space.json", "sales/space.json", "finance/space.json"} {
			raw, err := os.ReadFile(path.Join(alderfrost, file))
			if err != nil {
				t.Fatal(err)
			}
			files[file] = &fstest.MapFile{Data: raw}
		}
		var company map[string]any
		if err := json.Unmarshal(files["company.json"].Data, &company); err != nil {
			t.Fatal(err)
		}
		change(company)
		raw, err := json.Marshal(company)
		if err != nil {
			t.Fatal(err)
		}
		files["company.json"].Data = raw
		if _, err := Read(files); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestPasswordsNeverTravelInTheClear(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://taskto.example.com": true,
		"http://127.0.0.1:8080":      true,
		"http://taskto.example.com":  false,
		"taskto.example.com":         false,
	} {
		if _, err := NewClient(address); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestTheLoaderUsesNoServerPackage(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "../../cmd/taskto-demo").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range strings.Fields(string(out)) {
		if name != "taskto.ai/taskto/cmd/taskto-demo" && name != "taskto.ai/taskto/internal/democompany" {
			t.Errorf("the loader links %s: it should only speak HTTP", name)
		}
	}
}

func TestTheDemoReadsEveryGalleryFileItNeeds(t *testing.T) {
	c := Company{Skills: []string{"reply"}, Spaces: []Space{{Apps: []App{{Gallery: "quotes-1"}, {Template: "calendar"}}}}}
	source := fstest.MapFS{
		"manifest.json":      {Data: []byte(`{"skills":[{"id":"reply","version":2}]}`)},
		"skills/reply-2.md":  {Data: []byte("Write a reply.")},
		"apps/quotes-1.json": {Data: []byte(`{"name":"Quotes","definition":{}}`)},
	}
	g, err := c.ReadGallery(source)
	if err != nil || len(g.skills) != 1 || g.skills[0].text != "Write a reply." || g.apps["quotes-1"].Name != "Quotes" {
		t.Fatalf("gallery: %v, %v", g, err)
	}
	for _, name := range []string{"skills/reply-2.md", "apps/quotes-1.json"} {
		file := source[name]
		delete(source, name)
		if _, err := c.ReadGallery(source); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("missing %s: %v", name, err)
		}
		source[name] = file
	}
}
