package conversations

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLinkedConversationsInAMessage(t *testing.T) {
	s := New(nil, nil)
	s.SetPublicURL("https://taskto.example")
	cases := []struct {
		name    string
		content string
		want    []int64
	}{
		{"relative", "continue from /w/1/conversations/42 please", []int64{42}},
		{"relative at the start", "/w/1/conversations/42", []int64{42}},
		{"absolute on the public URL", "see https://taskto.example/w/1/conversations/42", []int64{42}},
		{"absolute in different case", "see HTTPS://TASKTO.EXAMPLE/w/1/conversations/42", []int64{42}},
		{"in a Markdown link", "[that](https://taskto.example/w/1/conversations/42) one", []int64{42}},
		{"with a query and an anchor", "https://taskto.example/w/1/conversations/42?x=1#top", []int64{42}},
		{"another host", "see https://evil.example/w/1/conversations/42", nil},
		{"the host with a login in front of another", "https://taskto.example@evil.example/w/1/conversations/42", nil},
		{"the pattern in another site's path", "https://evil.example/a/w/1/conversations/42", nil},
		{"the pattern inside a longer path", "see docs/w/1/conversations/42", nil},
		{"the public host as a prefix of another", "https://taskto.example.evil.example/w/1/conversations/42", nil},
		{"another port", "https://taskto.example:8443/w/1/conversations/42", nil},
		{"another scheme", "http://taskto.example/w/1/conversations/42", nil},
		{"another host with the path in its query", "https://other.example/x?u=/w/1/conversations/42", nil},
		{"another host with the path in parentheses in its query", "https://other.example/?next=(/w/1/conversations/42)", nil},
		{"another host with the path in its anchor", "https://other.example/#/w/1/conversations/42", nil},
		{"the public host with the path only in its query", "https://taskto.example/a?u=/w/1/conversations/42", nil},
		{"another scheme carrying the public URL in its query", "ftp://other.example/?next=https://taskto.example/w/1/conversations/42", nil},
		{"the public URL after letters in the same word", "xhttps://taskto.example/w/1/conversations/42", nil},
		{"the public URL after a colon in the same word", "see:https://taskto.example/w/1/conversations/42", nil},
		{"the public URL after a foreign URL in the same word", "https://other.example/?u=https://taskto.example/w/1/conversations/42", nil},
		{"the public URL in parentheses", "(https://taskto.example/w/1/conversations/42)", []int64{42}},
		{"the public URL in angle brackets", "<https://taskto.example/w/1/conversations/42>", []int64{42}},
		{"a relative link in parentheses", "(/w/1/conversations/42)", []int64{42}},
		{"a relative Markdown link", "[that](/w/1/conversations/42)", []int64{42}},
		{"a relative link after a foreign URL", "https://other.example/x /w/1/conversations/42", []int64{42}},
		{"another workspace", "/w/2/conversations/42", nil},
		{"the conversation itself", "/w/1/conversations/7", nil},
		{"duplicates collapse", "/w/1/conversations/42 and /w/1/conversations/042 and /w/1/conversations/42", []int64{42}},
		{"at most three, in order", "/w/1/conversations/5 /w/1/conversations/4 /w/1/conversations/3 /w/1/conversations/2", []int64{5, 4, 3}},
		{"an id with letters after it", "/w/1/conversations/42abc", nil},
		{"an id too large for a number", "/w/1/conversations/99999999999999999999", nil},
		{"another section", "/w/1/documents/42", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.linkedIn(c.content, 1, 7); !slices.Equal(got, c.want) {
				t.Fatalf("linkedIn(%q) = %v, want %v", c.content, got, c.want)
			}
		})
	}
}

func TestLinkedConversationsOnAnIPv6PublicURL(t *testing.T) {
	s := New(nil, nil)
	s.SetPublicURL("https://[2001:db8::1]:8443")
	cases := []struct {
		name    string
		content string
		want    []int64
	}{
		{"absolute on the public URL", "see https://[2001:db8::1]:8443/w/1/conversations/42", []int64{42}},
		{"in a Markdown link", "[that](https://[2001:db8::1]:8443/w/1/conversations/42) one", []int64{42}},
		{"in parentheses", "(https://[2001:db8::1]:8443/w/1/conversations/42)", []int64{42}},
		{"in angle brackets", "<https://[2001:db8::1]:8443/w/1/conversations/42>", []int64{42}},
		{"with a query and an anchor", "https://[2001:db8::1]:8443/w/1/conversations/42?x=1#top", []int64{42}},
		{"in different case", "HTTPS://[2001:DB8::1]:8443/w/1/conversations/42", []int64{42}},
		{"relative", "/w/1/conversations/42", []int64{42}},
		{"another port", "https://[2001:db8::1]:9443/w/1/conversations/42", nil},
		{"no port", "https://[2001:db8::1]/w/1/conversations/42", nil},
		{"another address", "https://[2001:db8::2]:8443/w/1/conversations/42", nil},
		{"the loopback address", "https://[::1]:8443/w/1/conversations/42", nil},
		{"another scheme", "http://[2001:db8::1]:8443/w/1/conversations/42", nil},
		{"a login in front of the address", "https://user@[2001:db8::1]:8443/w/1/conversations/42", nil},
		{"the path only in the query", "https://[2001:db8::1]:8443/a?u=/w/1/conversations/42", nil},
		{"a foreign origin carrying the public URL in its query", "https://other.example/?next=https://[2001:db8::1]:8443/w/1/conversations/42", nil},
		{"the same address as a name", "https://2001:db8::1:8443/w/1/conversations/42", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.linkedIn(c.content, 1, 7); !slices.Equal(got, c.want) {
				t.Fatalf("linkedIn(%q) = %v, want %v", c.content, got, c.want)
			}
		})
	}
}

func TestAnIPv6PublicURLWithoutAPortOnlyMatchesItself(t *testing.T) {
	s := New(nil, nil)
	s.SetPublicURL("http://[::1]")
	cases := []struct {
		content string
		want    []int64
	}{
		{"http://[::1]/w/1/conversations/42", []int64{42}},
		{"http://[::1]:80/w/1/conversations/42", nil},
		{"http://[::1]:8080/w/1/conversations/42", nil},
		{"http://[::2]/w/1/conversations/42", nil},
	}
	for _, c := range cases {
		if got := s.linkedIn(c.content, 1, 7); !slices.Equal(got, c.want) {
			t.Errorf("linkedIn(%q) = %v, want %v", c.content, got, c.want)
		}
	}
}

func TestWithNoPublicURLOnlyRelativeLinksCount(t *testing.T) {
	s := New(nil, nil)
	for _, origin := range []string{"", "not a url", "ftp://taskto.example", "https://user@taskto.example"} {
		s.SetPublicURL(origin)
		if got := s.linkedIn("https://taskto.example/w/1/conversations/42 and /w/1/conversations/43", 1, 7); !slices.Equal(got, []int64{43}) {
			t.Fatalf("with public URL %q the links were %v, want only the relative one", origin, got)
		}
	}
}

func TestATailKeepsWholeLines(t *testing.T) {
	text := "first line\nsecond line\nthird line\n"
	cases := []struct {
		limit int
		want  string
	}{
		{100, text},
		{len("third line\n"), "third line\n"},
		{len("third line\n") + 3, "third line\n"},
		{len("second line\nthird line\n"), "second line\nthird line\n"},
	}
	for _, c := range cases {
		if got := tail(text, c.limit); got != c.want {
			t.Errorf("tail(limit %d) = %q, want %q", c.limit, got, c.want)
		}
	}
}

func TestATailNeverKeepsPartOfALineAsWhole(t *testing.T) {
	digits := fmt.Sprintf("%0100d", 0)
	cases := []struct {
		name  string
		text  string
		limit int
	}{
		{"one long line", "é" + digits, 101},
		{"a long final line after a short one", "short\n" + digits + "\n", 60},
		{"a final line that is cut inside a character", "short\n" + strings.Repeat("é", 50) + "\n", 40},
	}
	for _, c := range cases {
		got := tail(c.text, c.limit)
		if len(got) > c.limit || !utf8.ValidString(got) || !strings.HasSuffix(got, lineCutMarker) {
			t.Errorf("%s: tail = %q (%d bytes, limit %d), want valid text of at most the limit ending in the marker", c.name, got, len(got), c.limit)
		}
		if strings.Contains(got, "short") {
			t.Errorf("%s: kept an earlier line beside the cut one: %q", c.name, got)
		}
	}
}
