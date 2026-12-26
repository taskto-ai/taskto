package main

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

const panelPolicy = `<meta http-equiv="Content-Security-Policy" content="default-src 'self'; style-src 'self'; script-src 'self'" />`

func TestTheAppShowsThePlaceholderUntilThePanelIsBuilt(t *testing.T) {
	placeholder := fstest.MapFS{"index.html": {Data: []byte("placeholder")}}
	for name, built := range map[string]fstest.MapFS{
		"placeholder": {".gitkeep": {}},
		"panel":       {"index.html": {Data: []byte("panel")}},
	} {
		got, err := fs.ReadFile(pickPanel(built, placeholder), "index.html")
		if err != nil || string(got) != name {
			t.Errorf("%q, %v, want %q", got, err, name)
		}
	}
}

func TestThePanelHasTheStrictPolicyAndNothingInline(t *testing.T) {
	assets, err := panelAssets()
	if err != nil {
		t.Fatal(err)
	}
	page, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	if strings.Count(text, "Content-Security-Policy") != 1 || !strings.Contains(text, panelPolicy) {
		t.Errorf("the page's policy is not the strict one:\n%s", text)
	}
	if found := regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=|<script(?:\s[^>]*)?>[^<]`).FindString(text); found != "" {
		t.Errorf("the page has something inline, which its policy refuses: %q", found)
	}
}

func TestTheBuiltPanelLoadsOnlyItsOwnFiles(t *testing.T) {
	built, err := fs.Sub(panelBuild, "panel/dist")
	if err != nil {
		t.Fatal(err)
	}
	page, err := fs.ReadFile(built, "index.html")
	if err != nil {
		t.Skip("the panel is not built: make desktop-panel")
	}
	links := regexp.MustCompile(`(?:src|href)="([^"]*)"`).FindAllStringSubmatch(string(page), -1)
	if len(links) == 0 {
		t.Error("the page loads no file")
	}
	for _, link := range links {
		if _, err := fs.Stat(built, path.Clean(link[1])); err != nil {
			t.Errorf("the page loads %q, which is not in the panel", link[1])
		}
	}
}
