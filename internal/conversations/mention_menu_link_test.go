package conversations

import (
	"slices"
	"testing"
)

func TestTheLinkTheMentionMenuWritesIsFound(t *testing.T) {
	s := New(nil, nil)
	cases := []struct {
		name    string
		content string
		want    []int64
	}{
		{"a one word title", "read [Plans](/w/1/conversations/42) first", []int64{42}},
		{"a title of several words", "read [Q3 plan review](/w/1/conversations/42) first", []int64{42}},
		{"a title that is only digits", "[42](/w/1/conversations/42) ", []int64{42}},
		{"a title that held a web address", "[Docs https: example.test](/w/1/conversations/42)", []int64{42}},
		{"at the start of the message", "[Plans](/w/1/conversations/42) and then this", []int64{42}},
		{"another workspace", "[Plans](/w/2/conversations/42)", nil},
		{"the conversation itself", "[Plans](/w/1/conversations/7)", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.linkedIn(c.content, 1, 7); !slices.Equal(got, c.want) {
				t.Fatalf("linkedIn(%q) = %v, want %v", c.content, got, c.want)
			}
		})
	}
}
