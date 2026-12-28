package conversations

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestAReaderGetsNoReplyAudioFromAConversationStillBeingClassified(t *testing.T) {
	r := newReplyEnv(t)
	if _, err := r.e.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, r.conv.ID); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []int64{2, 3} {
		if got, err := r.text(r.reader, entry, 0); !errors.Is(err, ErrNotFound) || got != "" {
			t.Fatalf("a reader's entry %d of a pending conversation = %q, %v, want ErrNotFound", entry, got, err)
		}
		if got, err := r.text(r.owner, entry, 0); err != nil || got == "" {
			t.Fatalf("the owner's entry %d of a pending conversation = %q, %v, want the text", entry, got, err)
		}
	}
}

func TestAReaderGetsReplyAudioOnlyBeforeTheHold(t *testing.T) {
	r := newReplyEnv(t)
	if _, err := r.e.db.Exec(`UPDATE conversations SET owner_only_content = 1, reader_hold_from = 3 WHERE id = ?`, r.conv.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := r.text(r.reader, 2, 0); err != nil || got != "Part one. Part two." {
		t.Fatalf("a reader's reply before the hold = %q, %v, want the text", got, err)
	}
	for _, entry := range []int64{3, 5} {
		if got, err := r.text(r.reader, entry, 0); !errors.Is(err, ErrNotFound) || got != "" {
			t.Fatalf("a reader's entry %d at or after the hold = %q, %v, want ErrNotFound", entry, got, err)
		}
	}
	if got, err := r.text(r.owner, 3, 0); err != nil || got != "Second reply" {
		t.Fatalf("the owner's reply after the hold = %q, %v, want the text", got, err)
	}
}

func TestAnEntryWithNoIdIsWithheldFromAReaderUnderAHold(t *testing.T) {
	entry := `{"kind":"pi.tool-result","model":[{"role":"toolResult","toolName":"app_catalog","content":[{"type":"text","text":"` + quotedPage + `"}]}]}`
	held, err := redactForReader([]byte(entry), 5, readerSpaces{})
	if err != nil || strings.Contains(string(held), quotedPage) {
		t.Fatalf("an entry with no id under a hold = %s, %v, want no text", held, err)
	}
	free, err := redactForReader([]byte(entry), 0, readerSpaces{})
	if err != nil || !strings.Contains(string(free), quotedPage) {
		t.Fatalf("an entry with no id and no hold = %s, %v, want it kept", free, err)
	}
}

func TestAConversationThatCannotBeClassifiedYetAsksToTryAgainInsteadOfSayingPrivate(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer))
	agent := l.current.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.busy = map[int64]bool{agent: true}
	l.rt.mu.Unlock()
	other := l.invite(l.owner, l.ws, "other@example.com")

	l.owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut,
		path(l.ws, fmt.Sprintf("/%d/members/%d", l.current.ID, other.id)), map[string]any{"role": "viewer"})
	l.reader.expectCode(http.StatusConflict, "conversation_busy", http.MethodPost,
		path(l.ws, fmt.Sprintf("/%d/copy", l.current.ID)), struct{}{})
	if scan, marked, _ := l.state(); !scan || marked {
		t.Fatalf("the refusals left scan %v, marked %v, want it still pending", scan, marked)
	}
}
