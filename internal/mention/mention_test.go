package mention

import (
	"slices"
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
