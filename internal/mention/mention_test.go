package mention

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestParseMarkdownMentions(t *testing.T) {
	cases := []struct {
		body string
		want []int64
	}{
		{"@[One](user:1) @[Again](user:1) @[Two](user:2)", []int64{1, 2}},
		{"`@[One](user:1)` and @[Two](user:2)", []int64{2}},
		{"[link](https://example.test/@[One](user:1))", nil},
		{`[visible @[Two](user:2)](/a(b(c))/@[One](user:1)) @[Three](user:3)`, []int64{2, 3}},
		{`[link](/a\(b\)/@[One](user:1)) @[Two](user:2)`, []int64{2}},
		{"[ref]: /@[One](user:1)\n\n@[Two](user:2)", []int64{2}},
		{"Thanks\n[ref]: @[One](user:1)", []int64{1}},
		{"[ref]: /café/Å/à/@[One](user:1)", nil},
		{"[ref]: /a\u2028\u3000\ufeff/@[One](user:1)", nil},
		{"[link](/café/Å/à/@[One](user:1)) @[Two](user:2)", []int64{2}},
		{"[ref]: invalid text @[One](user:1)", []int64{1}},
		{"[link](/@[One](user:1)) and @[Two](user:2)", []int64{2}},
		{"\\@[One](user:1)", nil},
		{"```bad`info\n@[One](user:1)", []int64{1}},
		{"~~~info`ok\n@[One](user:1)\n~~~\n@[Two](user:2)", []int64{2}},
		{"a | b\n--|--\n``` | code\n@[One](user:1)\n```\n@[Two](user:2)", []int64{2}},
		{"    @[One](user:1)\n\ntext\n    @[Two](user:2)", []int64{2}},
		{"    - @[One](user:1)\n    1. @[One](user:1)\n  \t- @[One](user:1)\n\n@[Two](user:2)", []int64{2}},
		{"text\n    - @[One](user:1)\n    1. @[Two](user:2)", []int64{1, 2}},
		{"~~~info\u2028more\u2029info\n@[One](user:1)\n~~~\n@[Two](user:2)", []int64{2}},
		{"`code `` @[One](user:1) ` @[Two](user:2)", []int64{2}},
	}
	for _, c := range cases {
		if got := Parse(c.body); !slices.Equal(got, c.want) {
			t.Errorf("Parse(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestFencesInItemsAreReadAsTheWebAppReadsThem(t *testing.T) {
	raw, err := os.ReadFile("testdata/item_fences.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string
		Body     string
		Mentions []string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		got := []string{}
		for _, id := range Parse(c.Body) {
			got = append(got, strconv.FormatInt(id, 10))
		}
		if !slices.Equal(got, c.Mentions) {
			t.Errorf("%s: mentions = %v, want %v", c.Name, got, c.Mentions)
		}
	}
}

func TestReferenceLinkTargetLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		padding string
		want    []int64
	}{
		{"over limit", strings.Repeat("x", 4096), []int64{1}},
		{"within UTF-16 limit", strings.Repeat("界", 2000) + strings.Repeat("🌿", 1000), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "[ref]: /x \"@[One](user:1) " + tc.padding + "\""
			if got := Parse(body); !slices.Equal(got, tc.want) {
				t.Fatalf("mentions = %v, want %v", got, tc.want)
			}
		})
	}
}
