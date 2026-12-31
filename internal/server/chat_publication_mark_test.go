package server

import (
	"strconv"
	"strings"
	"testing"
)

func conversationOfPublicationURL(t *testing.T, url string) int64 {
	t.Helper()
	parts := strings.Split(url, "/")
	id, err := strconv.ParseInt(parts[len(parts)-2], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAPreviewIsRefusedWhenTheConversationIsMarkedWhileItsHistoryIsRead(t *testing.T) {
	s, h, url := chatStack(t)
	id := conversationOfPublicationURL(t, url)
	h.during = func() { s.exec("UPDATE conversations SET owner_only_content = 1 WHERE id = ?", id) }

	code, body := s.browser(s.alice.cookie, "POST", url+"/preview", map[string]any{"version": 0})
	if code != 409 || body["code"] != "conversation_private_attachments" {
		t.Fatalf("a preview of a conversation marked while its history was read = %d %v, want 409 conversation_private_attachments", code, body)
	}
	if body["proof"] != nil {
		t.Fatalf("a proof was issued for a marked conversation: %v", body)
	}
}

func TestASnapshotIsNotSavedWhenTheConversationIsMarkedWhileItsHistoryIsRead(t *testing.T) {
	s, h, url := chatStack(t)
	id := conversationOfPublicationURL(t, url)
	proof := s.chatProof(url, 0)
	h.during = func() { s.exec("UPDATE conversations SET owner_only_content = 1 WHERE id = ?", id) }

	code, body := s.browser(s.alice.cookie, "PUT", url, proof)
	if code != 409 || body["code"] != "conversation_private_attachments" {
		t.Fatalf("saving a snapshot of a conversation marked while its history was read = %d %v, want 409 conversation_private_attachments", code, body)
	}
	if n := s.scalar("SELECT count(*) FROM conversation_publications WHERE messages IS NOT NULL OR token_hash IS NOT NULL"); n != 0 {
		t.Fatalf("%d snapshots were saved for a marked conversation", n)
	}
	if n := s.scalar("SELECT count(*) FROM audit_events WHERE action IN ('conversation_published','conversation_republished')"); n != 0 {
		t.Fatalf("%d publish events were recorded for a refused snapshot", n)
	}
}

func TestAMarkedConversationCanStillBeWithdrawn(t *testing.T) {
	s, _, url := chatStack(t)
	id := conversationOfPublicationURL(t, url)
	s.chatCall("PUT", url, s.chatProof(url, 0), 204)
	s.exec("UPDATE conversations SET owner_only_content = 1 WHERE id = ?", id)
	s.chatCall("DELETE", url, map[string]int{"version": 1}, 204)
}

func TestAnExistingLinkIsServedOnlyWhileItsConversationIsClassifiedAndUnmarked(t *testing.T) {
	s, _, url := chatStack(t)
	id := conversationOfPublicationURL(t, url)
	s.chatCall("PUT", url, s.chatProof(url, 0), 204)
	link := s.chatCall("GET", url, nil, 200)
	token := strings.TrimPrefix(link["url"].(string), publicOrigin+"/p/")
	if rec := s.read(token); rec.Code != 200 {
		t.Fatalf("a link to a classified, unmarked conversation = %d, want 200", rec.Code)
	}

	s.exec("UPDATE conversations SET owner_only_scan = 1 WHERE id = ?", id)
	s.gone(token)

	s.exec("UPDATE conversations SET owner_only_scan = 0, owner_only_content = 1 WHERE id = ?", id)
	s.gone(token)

	s.exec("UPDATE conversations SET owner_only_content = 0 WHERE id = ?", id)
	if rec := s.read(token); rec.Code != 200 || !strings.Contains(rec.Body.String(), "question") {
		t.Fatalf("a link after a clean classification = %d %s, want it served again", rec.Code, rec.Body.String())
	}
}

func TestASnapshotIsRefusedUntilTheOwnerHasSeenWhatTheAgentRead(t *testing.T) {
	s, h, url := chatStack(t)
	id := conversationOfPublicationURL(t, url)
	read := func() { s.exec("UPDATE conversation_private_reads SET was_read = 1 WHERE conversation_id = ?", id) }
	put := func(proof map[string]any, seen string, status int) {
		t.Helper()
		if seen != "" {
			proof["private_reads"] = seen
		}
		if got := s.chatCall("PUT", url, proof, status); status == 409 && got["code"] != "conversation_private_reads_unseen" {
			t.Fatalf("refused with %v", got["code"])
		}
	}
	proof := s.chatProof(url, 0)
	h.during = read
	put(proof, "none", 409)
	put(s.chatProof(url, 0), "", 409)
	put(s.chatProof(url, 0), "possible", 409)
	put(s.chatProof(url, 0), "seen", 400)
	if n := s.scalar("SELECT count(*) FROM conversation_publications") + s.scalar("SELECT count(*) FROM audit_events WHERE action = 'conversation_published'"); n != 0 {
		t.Fatalf("a refused snapshot left %d rows", n)
	}
	put(s.chatProof(url, 0), "read", 204)
	put(s.chatProof(url, 1), "", 409)
	put(s.chatProof(url, 1), "read", 204)
	s.exec("UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?", s.one, s.bob.id)
	if code, body := s.browser(s.bob.cookie, "PUT", url, map[string]any{"version": 2}); code != 404 {
		t.Fatalf("a participant learned %d %v", code, body)
	}
}
