package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestARetriedSendWithTheSameRequestIDStoresOneEntry(t *testing.T) {
	l, owner := newLinkEnv(t)
	c := owner.create(l.ws, nil)
	body := map[string]any{"content": "once", "request_id": "retry-1"}
	url := path(l.ws, fmt.Sprintf("/%d/messages", c.ID))

	first := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))
	again := decode[SendReply](t, owner.expect(http.StatusAccepted, http.MethodPost, url, body))

	if first.SubmissionID == 0 || again.SubmissionID != first.SubmissionID {
		t.Fatalf("the retry got submission %d, want %d", again.SubmissionID, first.SubmissionID)
	}
	if n := l.inputsTo(c); n != 1 {
		t.Fatalf("the agent runtime stored %d entries for one request id, want 1", n)
	}
	if in := l.lastInput(c); in.Speaker != "" || in.RequestID != "retry-1" || entryOf(t, in).Author != owner.id {
		t.Fatalf("the stored input = %+v, want request id retry-1 by %d", in, owner.id)
	}

	owner.expect(http.StatusAccepted, http.MethodPost, url, map[string]any{"content": "once", "request_id": "retry-2"})
	if n := l.inputsTo(c); n != 2 {
		t.Fatalf("the agent runtime stored %d entries after a new request id, want 2", n)
	}
}

func TestAnEntrysAuthorIsTheSenderAndNotTheWorkspacesFirstMember(t *testing.T) {
	l, admin := newLinkEnv(t)
	member := l.invite(admin, l.ws, "member@example.com")
	if member.id == admin.id {
		t.Fatal("the member must be another user")
	}
	mine := member.create(l.ws, nil)

	l.send(member, mine, "from the member")

	if got := entryOf(t, l.lastInput(mine)).Author; got != member.id {
		t.Fatalf("author = %d, want the sender %d (not the administrator %d)", got, member.id, admin.id)
	}
}

func TestAnEntrysAuthorIsTheUserGivenAndNotTheConversationsOwner(t *testing.T) {
	l, owner := newLinkEnv(t)
	other := l.invite(owner, l.ws, "other@example.com")
	theirs := owner.create(l.ws, nil)
	linked := l.withTranscript(other, "Linked", "a line of the other's conversation")

	for name, typed := range map[string]string{
		"typed text only":    "plain",
		"with an attachment": "from " + l.link(linked.ID),
	} {
		_, data, _, _, err := l.svc.messageWithLinks(context.Background(), l.ws, other.id, theirs.ID, typed)
		if err != nil {
			t.Fatal(err)
		}
		var got inputEntryData
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if got.Author != other.id || got.Author == owner.id {
			t.Fatalf("%s: author = %d, want the user passed in (%d), not the conversation's owner (%d)", name, got.Author, other.id, owner.id)
		}
		if name == "with an attachment" && (len(got.Attached) != 1 || got.Attached[0].Conversation != linked.ID) {
			t.Fatalf("%s: attached = %+v, want the other user's own conversation", name, got.Attached)
		}
	}
}

func sizeOfEntry(typed string, author int64, linked Conversation) int {
	raw, err := json.Marshal(inputData{V: 1, Author: author, Text: typed, Attached: []attachedConversation{{Conversation: linked.ID, Title: linked.Title}}})
	if err != nil {
		panic(err)
	}
	return len(raw)
}

func typedForEntrySize(t *testing.T, size int, unit string, link string, author int64, linked Conversation) string {
	t.Helper()
	tail := " " + link
	base := sizeOfEntry(tail, author, linked)
	cost := sizeOfEntry(unit+tail, author, linked) - base
	room := size - base
	typed := strings.Repeat(unit, room/cost) + strings.Repeat("a", room%cost) + tail
	if got := sizeOfEntry(typed, author, linked); got != size {
		t.Fatalf("the fixture's entry is %d bytes, want %d", got, size)
	}
	return typed
}

func TestTheAttachBoundIsExactlyTheEntryLimitLessTheProviderReserveInBytes(t *testing.T) {
	bound := maxEntryData - providerRoom
	for name, unit := range map[string]string{"ascii": "a", "two-byte": "é", "four-byte": "😀", "escaped": "<"} {
		t.Run(name, func(t *testing.T) {
			l, owner := newLinkEnv(t)
			earlier := l.withTranscript(owner, "Earlier", "some line")
			link := l.link(earlier.ID)
			current := owner.create(l.ws, nil)

			exact := typedForEntrySize(t, bound, unit, link, owner.id, earlier)
			if unit == "é" && utf8.RuneCountInString(exact) >= bound {
				t.Fatalf("the multi-byte fixture has %d characters, want fewer than the bytes", utf8.RuneCountInString(exact))
			}
			content, data, skipped, _, err := l.svc.messageWithLinks(context.Background(), l.ws, owner.id, current.ID, exact)
			if err != nil {
				t.Fatal(err)
			}
			if len(skipped) != 0 || len(data) != bound || content == exact {
				t.Fatalf("at exactly %d bytes: skipped %+v, entry %d bytes, content as typed %t; want the link attached", bound, skipped, len(data), content == exact)
			}

			over := typedForEntrySize(t, bound+1, unit, link, owner.id, earlier)
			content, data, skipped, _, err = l.svc.messageWithLinks(context.Background(), l.ws, owner.id, current.ID, over)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(skipped) != fmt.Sprint([]LinkSkip{{earlier.ID, "too_large"}}) {
				t.Fatalf("at %d bytes: skipped %+v, want too_large", bound+1, skipped)
			}
			if content != over || len(entryOfData(t, data).Attached) != 0 {
				t.Fatalf("at %d bytes: want the message as typed and no attachment, got an entry of %d bytes", bound+1, len(data))
			}
		})
	}
}

func entryOfData(t *testing.T, data json.RawMessage) inputEntryData {
	t.Helper()
	var d inputEntryData
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatal(err)
	}
	return d
}
