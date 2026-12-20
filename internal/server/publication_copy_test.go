package server

import (
	"fmt"
	"net/http"
	"testing"
)

func (s *stack) copiesSaying(text string) int64 {
	s.t.Helper()
	return s.scalar(`SELECT count(*) FROM publication_snapshots WHERE content LIKE '%' || ? || '%'`, text)
}

func (s *stack) withdraw(p published) {
	s.t.Helper()
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil); code >= 300 {
		s.t.Fatalf("withdraw = %d %v", code, body)
	}
}

func TestWithdrawingALinkDeletesItsCopyOfTheText(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "the quarterly figures")
	s.put(s.bob.cookie, s.one, s.team, "b.md", "kept elsewhere")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	other := s.mustPublish(s.bob.cookie, s.one, s.team, "b.md")
	if n := s.copiesSaying("quarterly figures"); n != 1 {
		t.Fatalf("%d copies of the published text, want 1", n)
	}
	s.withdraw(p)
	if n := s.copiesSaying("quarterly figures"); n != 0 {
		t.Fatalf("%d copies of a withdrawn link's text remain", n)
	}
	if got := s.content(other.token); got != "kept elsewhere" {
		t.Fatalf("another link's copy = %q", got)
	}
	if n := s.scalar(`SELECT count(*) FROM publication_snapshots`); n != 1 {
		t.Fatalf("%d copies are kept, want the other link's", n)
	}
}

func TestAnUpdateReplacesTheCopyAndKeepsNothingOfTheOldText(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "the first draft")
	p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.edit(s.bob.cookie, s.one, s.team, "a.md", "the second draft")
	if got := s.content(p.token); got != "the first draft" {
		t.Fatalf("before the update the link shows %q", got)
	}
	if code := s.update(p); code != http.StatusNoContent {
		t.Fatalf("update = %d", code)
	}
	if n := s.copiesSaying("first draft"); n != 0 {
		t.Fatalf("%d copies of the old text remain after an update", n)
	}
	if n := s.scalar(`SELECT count(*) FROM publication_snapshots WHERE publication_id = ?`, p.id); n != 1 {
		t.Fatalf("%d copies of the link, want 1", n)
	}
	if got := s.content(p.token); got != "the second draft" {
		t.Fatalf("after the update the link shows %q", got)
	}
}

func TestADocumentRemovedFromItsPathEndsTheViewAndAWithdrawalThenDeletesTheCopy(t *testing.T) {
	removals := map[string]func(s *stack){
		"deleted": func(s *stack) { s.remove(s.bob.cookie, s.one, s.team, "a.md") },
		"moved": func(s *stack) {
			if code, body := s.browser(s.bob.cookie, http.MethodPatch, s.docs(s.one, s.team)+"/a.md", map[string]any{"to": "archive/a.md", "base_version": s.version(s.bob.cookie, s.one, s.team, "a.md")}); code != http.StatusOK {
				s.t.Fatalf("move = %d %v", code, body)
			}
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "the quarterly figures")
			p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
			remove(s)
			s.wantSameAnswerAsAnUnknownLink(p.token)
			s.put(s.bob.cookie, s.one, s.team, "a.md", "another document at the path")
			s.wantSameAnswerAsAnUnknownLink(p.token)
			if n := s.copiesSaying("another document"); n != 0 {
				t.Fatalf("a document written later was copied into %d publications", n)
			}
			s.withdraw(p)
			if n := s.copiesSaying("quarterly figures"); n != 0 {
				t.Fatalf("%d copies remain after the ended link was withdrawn", n)
			}
			s.wantSameAnswerAsAnUnknownLink(p.token)
		})
	}
}
