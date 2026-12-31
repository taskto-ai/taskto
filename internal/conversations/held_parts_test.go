package conversations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	afterReply = "the reply written after the page was read"
	otherReply = "the second reply written after the page was read"
)

func heldEntries() []string {
	return []string{legacyQuestion(1), legacyReply(2, earlyAnswer),
		browserCall(3, "b1", map[string]any{"browser": "personal"}), resultEntry(4, "b1", "browser_snapshot"), legacyReply(5, afterReply)}
}

func (l legacyEnv) addReader(email string) *client {
	l.t.Helper()
	reader := l.invite(l.owner, l.ws, email)
	if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 0 WHERE id = ?`, l.current.ID); err != nil {
		l.t.Fatal(err)
	}
	l.addViewer(l.current, reader)
	if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, l.current.ID); err != nil {
		l.t.Fatal(err)
	}
	return reader
}

func (l legacyEnv) choose(status int, who *client, choice string) {
	l.t.Helper()
	who.expect(status, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/held-parts", l.current.ID)), map[string]any{"choice": choice})
}

func (l legacyEnv) chooseRefused(status int, code string, who *client, choice string) {
	l.t.Helper()
	who.expectCode(status, code, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/held-parts", l.current.ID)), map[string]any{"choice": choice})
}

func (l legacyEnv) pending(who *client) bool {
	l.t.Helper()
	got := decode[Conversation](l.t, who.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d", l.current.ID)), nil))
	return got.HeldPartsPending
}

func (l legacyEnv) count(query string, args ...any) int {
	l.t.Helper()
	var n int
	if err := l.db.QueryRow(query, args...).Scan(&n); err != nil {
		l.t.Fatal(err)
	}
	return n
}

func (l legacyEnv) shown() bool {
	l.t.Helper()
	return l.count(`SELECT reader_parts_shown_at IS NOT NULL FROM conversations WHERE id = ?`, l.current.ID) == 1
}

func (l legacyEnv) audited() int {
	return l.count(`SELECT count(*) FROM audit_events WHERE action = 'conversation_held_parts_shown'`)
}

func (l legacyEnv) readerSeesReply(search string) (messages, entries, transcript, found string) {
	l.t.Helper()
	messages = l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/messages", l.current.ID)), nil).Body.String()
	entries = l.reader.expect(http.StatusOK, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil).Body.String()
	text, err := l.svc.SharedTranscript(l.t.Context(), l.ws, l.reader.id, l.current.ID)
	if err != nil {
		l.t.Fatal(err)
	}
	found = l.reader.expect(http.StatusOK, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/conversations/search-shared", l.ws), map[string]any{"q": search}).Body.String()
	return messages, entries, text, found
}

func (l legacyEnv) spoken() (string, error) {
	return l.svc.ReplyText(l.t.Context(), l.ws, l.reader.id, l.current.ID, 5, 0)
}

func TestAReaderSeesNothingHeldWhileTheOwnerHasNotChosen(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()

	if !l.pending(l.owner) {
		t.Fatal("the owner's conversation does not say a choice is waiting")
	}
	if l.pending(l.reader) {
		t.Fatal("a reader is told about the owner's choice")
	}
	l.eachView(func(where, body string) {
		if strings.Contains(body, afterReply) {
			t.Fatalf("the reader's %s carries the held reply before any choice: %s", where, body)
		}
	})
	if got, err := l.spoken(); err == nil {
		t.Fatalf("the speech route gave a reader the held reply %q before any choice", got)
	}
}

func TestShowingTheHeldPartsGivesTheReadersTheRepliesButNotTheResults(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	l.choose(http.StatusOK, l.owner, "show")

	messages, entries, transcript, found := l.readerSeesReply("reply")
	for where, body := range map[string]string{"messages": messages, "entries": entries, "transcript": transcript, "search": found} {
		if !strings.Contains(body, strings.TrimPrefix(afterReply, "the reply")) {
			t.Fatalf("the reader's %s still lacks the shown reply: %s", where, body)
		}
		if strings.Contains(body, quotedPage) {
			t.Fatalf("the reader's %s carries the page's own text: %s", where, body)
		}
	}
	if got, err := l.spoken(); err != nil || got != afterReply {
		t.Fatalf("the speech route after the choice = %q, %v; want the reply", got, err)
	}
	if l.pending(l.owner) {
		t.Fatal("the owner is still asked after choosing")
	}
	if n := l.audited(); n != 1 {
		t.Fatalf("%d audit rows for the choice, want 1", n)
	}
}

func TestAnOpenStreamOfAReaderEndsWhenTheHeldPartsAreShown(t *testing.T) {
	e, srv, owner, ws, conv := newStreamEnv(t)
	reader := e.invite(owner, ws, "reader@example.com")
	e.shareWith(owner, ws, conv.ID, reader)
	if _, err := e.db.Exec(`UPDATE conversations SET owner_only_content = 1, reader_hold_from = 3 WHERE id = ?`, conv.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.heartbeat = time.Hour
	e.svc.heartbeatTicks = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	var entry map[string]any
	if err := json.Unmarshal([]byte(legacyReply(4, afterReply)), &entry); err != nil {
		t.Fatal(err)
	}
	snapshot := line(map[string]any{"type": "value", "value": map[string]any{"entries": []any{entry}}})

	before := reader.openEvents(srv, ws, conv.ID)
	watch := e.rt.watch(t, 0)
	watch.send(t, snapshot)
	if got := before.next().data; strings.Contains(got, afterReply) {
		t.Fatalf("the held reply reached a stream before the choice: %s", got)
	}
	owner.expect(http.StatusOK, http.MethodPost, path(ws, fmt.Sprintf("/%d/held-parts", conv.ID)), map[string]any{"choice": "show"})
	before.expectEnd(interruptedLine)

	after := reader.openEvents(srv, ws, conv.ID)
	watch = e.rt.watch(t, 1)
	watch.send(t, snapshot)
	if got := after.next().data; !strings.Contains(got, afterReply) {
		t.Fatalf("the shown reply did not reach a new stream: %s", got)
	}
}

func TestStoppingTheSharingRemovesEveryReaderAndAuditsEachRemoval(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	second := l.addReader("second@example.com")
	l.classify()
	l.choose(http.StatusOK, l.owner, "stop_sharing")

	if n := l.memberCount(l.current); n != 0 {
		t.Fatalf("%d readers remain after stopping the sharing", n)
	}
	for _, who := range []*client{l.reader, second} {
		who.expect(http.StatusNotFound, http.MethodGet, path(l.ws, fmt.Sprintf("/%d/entries", l.current.ID)), nil)
	}
	if n := l.count(`SELECT count(*) FROM audit_events WHERE action = 'conversation_unshared'`); n != 2 {
		t.Fatalf("%d unshare audit rows, want one for each reader", n)
	}
	if l.shown() || l.audited() != 0 {
		t.Fatal("stopping the sharing recorded a showing")
	}
	if l.pending(l.owner) {
		t.Fatal("the owner is still asked with nobody left to read")
	}
}

func TestOnlyTheOwnerCanChooseWhatTheReadersSee(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	outsider := l.invite(l.owner, l.ws, "outsider@example.com")
	l.classify()

	for _, choice := range []string{"show", "stop_sharing"} {
		l.chooseRefused(http.StatusForbidden, "conversation_read_only", l.reader, choice)
		l.chooseRefused(http.StatusNotFound, "conversation_not_found", outsider, choice)
	}
	if l.shown() || l.audited() != 0 {
		t.Fatal("a person who is not the owner changed what readers see")
	}
	if n := l.memberCount(l.current); n != 1 {
		t.Fatalf("%d readers after a refused choice, want 1", n)
	}
	messages, _, _, _ := l.readerSees()
	if strings.Contains(messages, afterReply) {
		t.Fatalf("the reader's messages carry the held reply after a refused choice: %s", messages)
	}
}

func TestAParticipantCannotChooseEither(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	if _, err := l.db.Exec(`UPDATE conversation_members SET role = 'participant' WHERE conversation_id = ?`, l.current.ID); err != nil {
		t.Fatal(err)
	}
	l.chooseRefused(http.StatusForbidden, "conversation_read_only", l.reader, "show")
	if l.shown() {
		t.Fatal("a participant showed the held parts")
	}
}

func TestAChoiceNeedsAHeldConversationAndAKnownChoice(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.chooseRefused(http.StatusConflict, "conversation_no_held_parts", l.owner, "show")
	l.classify()
	l.chooseRefused(http.StatusBadRequest, "bad_request", l.owner, "everything")
	l.choose(http.StatusOK, l.owner, "show")
	l.chooseRefused(http.StatusConflict, "conversation_no_held_parts", l.owner, "show")
	l.chooseRefused(http.StatusConflict, "conversation_no_held_parts", l.owner, "stop_sharing")
	if n := l.audited(); n != 1 {
		t.Fatalf("%d audit rows after a repeated choice, want 1", n)
	}
	if n := l.memberCount(l.current); n != 1 {
		t.Fatalf("a refused stop removed readers: %d left", n)
	}
}

func TestACleanConversationHasNothingToChoose(t *testing.T) {
	l := newLegacyEnv(t, legacyQuestion(1), legacyReply(2, earlyAnswer))
	l.classify()
	l.chooseRefused(http.StatusConflict, "conversation_no_held_parts", l.owner, "show")
	if l.pending(l.owner) {
		t.Fatal("a clean conversation asks for a choice")
	}
	if n := l.count(`SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notifications for a clean conversation", n)
	}
}

func TestShowingTheHeldPartsDoesNotRestoreThePublicLinkOrAddReaders(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	l.choose(http.StatusOK, l.owner, "show")
	l.refusePublication(l.current)
	other := l.invite(l.owner, l.ws, "other@example.com")
	l.refuseShare(l.current, other)
}

func TestAConversationCopiedBeforeTheUpgradeHasTheSameChoice(t *testing.T) {
	copied := entryLine(map[string]any{"id": 2, "kind": copyKind, "data": map[string]any{}, "model": []any{
		map[string]any{"role": "assistant", "stopReason": "stop", "content": []any{textPart(afterReply)}},
	}})
	l := newLegacyEnv(t, legacyQuestion(1), copied, legacyReply(3, otherReply))
	l.exec(`UPDATE conversations SET unchecked_copy = 1 WHERE id = ?`, l.current.ID)
	l.classify()
	if hold := l.count(`SELECT reader_hold_from FROM conversations WHERE id = ?`, l.current.ID); hold != 2 {
		t.Fatalf("hold = %d, want the copy's entry", hold)
	}
	if !l.pending(l.owner) {
		t.Fatal("the owner of a legacy copy is not asked")
	}
	if messages, _, _, _ := l.readerSees(); strings.Contains(messages, otherReply) {
		t.Fatalf("the reader sees a reply of a legacy copy before the choice: %s", messages)
	}
	l.choose(http.StatusOK, l.owner, "show")
	if messages, _, _, _ := l.readerSees(); !strings.Contains(messages, otherReply) {
		t.Fatalf("the reader's messages after the choice = %s", messages)
	}
}

func TestRemovingTheLastReaderUndoesTheShowing(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	second := l.addReader("second@example.com")
	l.classify()
	l.choose(http.StatusOK, l.owner, "show")

	l.owner.expect(http.StatusNoContent, http.MethodDelete, path(l.ws, fmt.Sprintf("/%d/members/%d", l.current.ID, second.id)), nil)
	if !l.shown() {
		t.Fatal("removing one of two readers undid the showing for the other")
	}
	l.owner.expect(http.StatusNoContent, http.MethodDelete, path(l.ws, fmt.Sprintf("/%d/members/%d", l.current.ID, l.reader.id)), nil)
	if l.shown() {
		t.Fatal("the showing outlived the last reader")
	}
	if hold, err := readerHold(t.Context(), l.db, l.current.ID); err != nil || hold != 4 {
		t.Fatalf("hold of a conversation with no readers = %d, %v; want it back", hold, err)
	}
	other := l.invite(l.owner, l.ws, "other@example.com")
	l.refuseShare(l.current, other)
}

func TestAChoiceRecordsNothingWhenTheAuditCannotBeWritten(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	if _, err := l.db.Exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'no audit'); END`); err != nil {
		t.Fatal(err)
	}
	l.chooseRefusedAny(http.StatusInternalServerError, l.owner, "show")
	if l.shown() {
		t.Fatal("the showing was saved without its audit row")
	}
	messages, _, _, _ := l.readerSees()
	if strings.Contains(messages, afterReply) {
		t.Fatalf("the reader saw the reply of a showing that was not recorded: %s", messages)
	}
}

func (l legacyEnv) chooseRefusedAny(status int, who *client, choice string) {
	l.t.Helper()
	who.expect(status, http.MethodPost, path(l.ws, fmt.Sprintf("/%d/held-parts", l.current.ID)), map[string]any{"choice": choice})
}

func TestTheOwnerIsToldOnceWhenClassificationHoldsASharedConversation(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	l.classify()
	if err := l.svc.noticePendingHeldParts(t.Context()); err != nil {
		t.Fatal(err)
	}
	var user int64
	var kind, ref string
	rows := l.count(`SELECT count(*) FROM notifications WHERE kind = 'conversation_held_parts'`)
	if rows != 1 {
		t.Fatalf("%d notices, want 1", rows)
	}
	if err := l.db.QueryRow(`SELECT user_id, kind, ref FROM notifications WHERE kind = 'conversation_held_parts'`).Scan(&user, &kind, &ref); err != nil {
		t.Fatal(err)
	}
	if user != l.owner.id || ref != fmt.Sprintf(`{"conversation":%d}`, l.current.ID) {
		t.Fatalf("the notice goes to %d with %s; want the owner and the conversation's number alone", user, ref)
	}
	if strings.Contains(ref, quotedPage) || strings.Contains(ref, afterReply) {
		t.Fatalf("the notice carries content: %s", ref)
	}
}

func TestConversationsHeldBeforeTheUpgradeAreToldAboutThroughTheSamePathOnce(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	if _, err := l.db.Exec(`UPDATE conversations SET owner_only_scan = 0, owner_only_content = 1, reader_hold_from = 4 WHERE id = ?`, l.current.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := l.svc.noticePendingHeldParts(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := l.count(`SELECT count(*) FROM notifications WHERE kind = 'conversation_held_parts' AND user_id = ?`, l.owner.id); n != 1 {
		t.Fatalf("%d notices for a conversation held before the upgrade, want 1", n)
	}
}

func TestNoNoticeIsMadeForAHeldConversationNobodyReadsOrThatIsAlreadyChosen(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	if _, err := l.db.Exec(`DELETE FROM notifications`); err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.Exec(`UPDATE conversations SET held_parts_notified_at = NULL WHERE id = ?`, l.current.ID); err != nil {
		t.Fatal(err)
	}
	l.choose(http.StatusOK, l.owner, "show")
	if err := l.svc.noticePendingHeldParts(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := l.count(`SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notices after the owner chose", n)
	}
}

func TestTheShowingChecksTheOwnerAgainInsideItsTransaction(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	current := l.current
	current.Owner.ID = l.owner.id

	if err := l.svc.showHeldParts(t.Context(), current, l.reader.id); err == nil {
		t.Fatal("a reader showed the held parts")
	}
	if _, err := l.db.Exec(`UPDATE users SET disabled_at = '2026-12-18T00:00:00.000Z' WHERE id = ?`, l.owner.id); err != nil {
		t.Fatal(err)
	}
	if err := l.svc.showHeldParts(t.Context(), current, l.owner.id); err == nil {
		t.Fatal("an owner who was disabled meanwhile showed the held parts")
	}
	if l.shown() || l.audited() != 0 {
		t.Fatal("a refused showing was stored or recorded")
	}
}

func TestAnOwnerIsNotToldAgainWhenTheirNoticeWasPurged(t *testing.T) {
	l := newLegacyEnv(t, heldEntries()...)
	l.classify()
	if _, err := l.db.Exec(`DELETE FROM notifications`); err != nil {
		t.Fatal(err)
	}
	if err := l.svc.noticePendingHeldParts(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := l.svc.noticeHeldParts(t.Context(), l.current.ID); err != nil {
		t.Fatal(err)
	}
	if n := l.count(`SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notices after the first was purged, want none: the owner is told once", n)
	}
}
