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
		{"[link](/@[One](user:1)) and @[Two](user:2)", []int64{2}},
		{"\\@[One](user:1)", nil},
	}
	for _, c := range cases {
		if got := Parse(c.body); !slices.Equal(got, c.want) {
			t.Errorf("Parse(%q) = %v, want %v", c.body, got, c.want)
		}
	}
}
