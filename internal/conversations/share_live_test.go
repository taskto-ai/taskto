package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/guidance/guidancetest"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/ratelimit"
)

type liveEnv struct {
	*env
	owner, poster, reader, outsider *client
	ws                              int64
	conv                            Conversation
}

func newLiveEnv(t *testing.T) liveEnv {
	t.Helper()
	e := newEnv(t, false)
	owner, ws := e.setup()
	l := liveEnv{env: e, owner: owner, ws: ws,
		poster:   e.invite(owner, ws, "poster@example.com"),
		reader:   e.invite(owner, ws, "reader@example.com"),
		outsider: e.invite(owner, ws, "outsider@example.com"),
	}
	l.conv = owner.create(ws, nil)
	l.grant(l.poster, "participant")
	l.grant(l.reader, "viewer")
	return l
}

func (l liveEnv) one(rest string) string {
	return path(l.ws, fmt.Sprintf("/%d%s", l.conv.ID, rest))
}

func (l liveEnv) grant(who *client, role string) {
	l.t.Helper()
	l.owner.expect(http.StatusOK, http.MethodPut, path(l.ws, fmt.Sprintf("/%d/members/%d", l.conv.ID, who.id)), map[string]any{"role": role})
}

func (l liveEnv) inputs() []agentrt.Input {
	l.rt.mu.Lock()
	defer l.rt.mu.Unlock()
	return append([]agentrt.Input(nil), l.rt.inputs[l.conv.agentIDForTest(l.t, l.env)]...)
}

func (l liveEnv) say(who *client, text string) {
	l.t.Helper()
	who.expect(http.StatusAccepted, http.MethodPost, l.one("/messages"), map[string]any{"content": text})
}

func TestAParticipantPostsAndEachEntryNamesItsAuthor(t *testing.T) {
	l := newLiveEnv(t)

	l.say(l.poster, "from the participant")
	l.say(l.owner, "from the owner")

	got := l.inputs()
	if len(got) != 2 {
		t.Fatalf("the agent got %d messages, want 2", len(got))
	}
	if got[0].Speaker != "poster@example.com" || got[1].Speaker != "Owner" {
		t.Fatalf("wrong speakers %q %q", got[0].Speaker, got[1].Speaker)
	}
	if a := entryOf(t, got[0]).Author; a != l.poster.id {
		t.Fatalf("the participant's entry names author %d, want %d", a, l.poster.id)
	}
	if a := entryOf(t, got[1]).Author; a != l.owner.id {
		t.Fatalf("the owner's entry names author %d, want %d", a, l.owner.id)
	}
}

func TestOnlyTheOwnerAndParticipantsPost(t *testing.T) {
	l := newLiveEnv(t)
	body := map[string]any{"content": "hi"}

	l.reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPost, l.one("/messages"), body)
	l.reader.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPost, l.one("/stop"), nil)
	l.outsider.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPost, l.one("/messages"), body)
	l.outsider.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPost, l.one("/stop"), nil)

	if n := len(l.inputs()); n != 0 {
		t.Fatalf("refused posts reached the agent: %d", n)
	}
	l.poster.expect(http.StatusNoContent, http.MethodPost, l.one("/stop"), nil)
	if n := l.rt.aborts[l.conv.agentIDForTest(t, l.env)]; n != 1 {
		t.Fatalf("aborts = %d, want the participant's stop", n)
	}
}

func TestAnArchivedConversationTakesNoPostFromAParticipant(t *testing.T) {
	l := newLiveEnv(t)
	l.owner.expect(http.StatusOK, http.MethodPatch, l.one(""), map[string]any{"archived": true})

	l.poster.expectCode(http.StatusConflict, "conversation_archived", http.MethodPost, l.one("/messages"), map[string]any{"content": "hi"})
}

func TestAParticipantRemovedMidwayCannotPostAndAParticipantWhoLeftIsNotOne(t *testing.T) {
	l := newLiveEnv(t)

	l.owner.expect(http.StatusNoContent, http.MethodDelete, path(l.ws, fmt.Sprintf("/%d/members/%d", l.conv.ID, l.poster.id)), nil)

	l.poster.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPost, l.one("/messages"), map[string]any{"content": "hi"})
	if n := len(l.inputs()); n != 0 {
		t.Fatalf("a removed participant's post reached the agent: %d", n)
	}
}

func TestAParticipantChangesNothingButTheirOwnShare(t *testing.T) {
	l := newLiveEnv(t)
	denied := func(method, rest string, body any) {
		t.Helper()
		l.poster.expectCode(http.StatusForbidden, "conversation_read_only", method, l.one(rest), body)
	}
	denied(http.MethodPatch, "", map[string]any{"title": "mine"})
	denied(http.MethodPatch, "", map[string]any{"archived": true})
	denied(http.MethodPatch, "", map[string]any{"cli_permissions": "allow_all"})
	denied(http.MethodPatch, "", map[string]any{"effort": "high"})
	denied(http.MethodPost, "/notes", map[string]any{"content": "n"})
	denied(http.MethodPut, "/model", map[string]any{"provider": "backup", "model_id": "b-1"})
	denied(http.MethodGet, "/continue-models", nil)
	denied(http.MethodPost, "/continue", map[string]any{"model": map[string]any{"provider": "backup", "model_id": "b-1"}, "after_entry": 1})
	denied(http.MethodGet, "/cli-permissions", nil)
	denied(http.MethodPost, "/cli-permissions/x", map[string]any{"allow": true})
	denied(http.MethodPut, fmt.Sprintf("/members/%d", l.outsider.id), map[string]any{"role": "participant"})
	denied(http.MethodDelete, fmt.Sprintf("/members/%d", l.reader.id), nil)

	if got := decode[Conversation](t, l.owner.expect(http.StatusOK, http.MethodGet, l.one(""), nil)); got.Title != l.conv.Title || got.ArchivedAt != nil || got.CLIPermissions != l.conv.CLIPermissions {
		t.Fatalf("the conversation changed: %+v", got)
	}
	if n := l.count(`SELECT count(*) FROM conversation_members WHERE conversation_id = ?`, l.conv.ID); n != 2 {
		t.Fatalf("%d members, want 2", n)
	}
	l.poster.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.poster.id)), nil)
}

func TestAParticipantCannotSwitchTheModelWithAMention(t *testing.T) {
	l := newLiveEnv(t)
	agent := l.conv.agentIDForTest(t, l.env)
	before := l.rt.models[agent]

	l.poster.expectCode(http.StatusForbidden, "conversation_read_only", http.MethodPost, l.one("/messages"),
		map[string]any{"content": "@[Backup](agent:backup/b-1) hello"})

	if after := l.rt.models[agent]; after != before || len(l.inputs()) != 0 || l.rt.sets != 0 {
		t.Fatalf("a participant's mention changed the model to %+v or reached the agent", after)
	}
	l.owner.expect(http.StatusAccepted, http.MethodPost, l.one("/messages"), map[string]any{"content": "@[Backup](agent:backup/b-1) hello"})
	if after := l.rt.models[agent]; after.Provider != "backup" {
		t.Fatalf("the owner's mention didn't switch the model: %+v", after)
	}
}

type postClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *postClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *postClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestAParticipantMaySendThirtyMessagesInTenMinutes(t *testing.T) {
	l := newLiveEnv(t)
	clock := &postClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	l.svc.postLimiter = ratelimit.New(maxParticipantPosts, participantPostWindow, clock.Now)
	second := l.another()
	l.grant(second, "participant")
	body := map[string]any{"content": "hi"}

	for i := 0; i < 30; i++ {
		l.say(l.poster, fmt.Sprintf("message %d", i))
	}
	l.poster.expectCode(http.StatusTooManyRequests, "conversation_rate_limited", http.MethodPost, l.one("/messages"), body)
	if got := l.poster.do(http.MethodPost, l.one("/messages"), body).Header().Get("Retry-After"); got != "600" {
		t.Fatalf("Retry-After = %q, want 600", got)
	}
	if n := len(l.inputs()); n != 30 {
		t.Fatalf("the agent got %d messages, want 30: the 31st must not reach it", n)
	}

	l.say(second, "another person has their own allowance")
	l.say(l.owner, "the owner isn't limited")

	clock.advance(participantPostWindow)
	l.say(l.poster, "after the window")
}

func (l liveEnv) another() *client { return l.invite(l.owner, l.ws, "second@example.com") }

func TestPrivateAttachmentOnAnOlderPagePreventsSharing(t *testing.T) {
	l, owner := newLinkEnv(t)
	reader := l.invite(owner, l.ws, "reader@example.com")
	c := owner.create(l.ws, nil)
	agentID := c.agentIDForTest(t, l.env)
	entries := []json.RawMessage{json.RawMessage(`{"id":1,"kind":"taskto.input","data":{"attached":[{"conversation":42}]}}`)}
	for id := 2; id < exportPage+3; id++ {
		entries = append(entries, json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"user"}`, id)))
	}
	l.rt.mu.Lock()
	l.rt.rawEntries = map[int64][]json.RawMessage{agentID: entries}
	l.rt.mu.Unlock()

	member := path(l.ws, fmt.Sprintf("/%d/members/%d", c.ID, reader.id))
	for _, role := range []string{"viewer", "participant"} {
		owner.expectCode(http.StatusConflict, "conversation_private_attachments", http.MethodPut, member, map[string]any{"role": role})
	}
}

func TestFirstParticipantWaitsForPrivateWorkToFinish(t *testing.T) {
	l := newLiveEnv(t)
	l.grant(l.poster, "viewer")
	l.say(l.owner, "private turn")
	agentID := l.conv.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.busy = map[int64]bool{agentID: true}
	l.rt.mu.Unlock()

	l.owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, l.one(fmt.Sprintf("/members/%d", l.poster.id)), map[string]any{
		"role": "participant",
	})
	l.rt.mu.Lock()
	l.rt.busy[agentID] = false
	l.rt.mu.Unlock()
	l.grant(l.poster, "participant")
}

func TestADefinitelyRefusedPostIsNotCountedAgainstTheParticipant(t *testing.T) {
	l := newLiveEnv(t)
	clock := &postClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	l.svc.postLimiter = ratelimit.New(maxParticipantPosts, participantPostWindow, clock.Now)
	l.rt.mu.Lock()
	l.rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "the runtime refused the post"}
	l.rt.mu.Unlock()

	for i := 0; i < 5; i++ {
		l.poster.do(http.MethodPost, l.one("/messages"), map[string]any{"content": "hi"})
	}
	l.rt.mu.Lock()
	l.rt.submitErr = nil
	l.rt.mu.Unlock()

	for i := 0; i < maxParticipantPosts; i++ {
		l.say(l.poster, fmt.Sprintf("message %d", i))
	}
	l.poster.expectCode(http.StatusTooManyRequests, "conversation_rate_limited", http.MethodPost, l.one("/messages"), map[string]any{"content": "hi"})
}

func (l liveEnv) setRuntimeModel(provider string) {
	l.rt.mu.Lock()
	defer l.rt.mu.Unlock()
	l.rt.models[l.conv.agentIDForTest(l.t, l.env)] = agentrt.ModelRef{Provider: provider, ModelID: "m-1"}
}

func (l liveEnv) cliChoice() {
	l.runnable = append(l.runnable, providers.Choice{Provider: "cli-claude", Name: "Claude Code", Scope: providers.ScopeInstance,
		Models: []providers.ModelChoice{{ID: "m-1", Name: "M"}}})
	l.svc.SetContinueModels(func(context.Context, Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
		return l.runnable, nil
	})
}

func TestAConversationOnACLIModelCannotGetAParticipant(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	poster := e.invite(owner, ws, "poster@example.com")
	conv := owner.create(ws, nil)
	l := liveEnv{env: e, owner: owner, poster: poster, ws: ws, conv: conv}
	l.setRuntimeModel("cli-claude")
	member := path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, poster.id))

	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, member, map[string]any{"role": "participant"})
	if n := e.count(`SELECT count(*) FROM conversation_members`); n != 0 {
		t.Fatalf("%d members after the refusal", n)
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'conversation_share%'`); n != 0 {
		t.Fatalf("%d audit events after the refusal", n)
	}

	owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "viewer"})
	owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, member, map[string]any{"role": "participant"})
	if n := e.count(`SELECT count(*) FROM conversation_members WHERE role = 'participant'`); n != 0 {
		t.Fatalf("a viewer became a participant on a CLI model")
	}
}

func TestAConversationWithParticipantsCannotMoveToACLIModel(t *testing.T) {
	l := newLiveEnv(t)
	l.cliChoice()
	agent := l.conv.agentIDForTest(t, l.env)

	l.owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPut, l.one("/model"), map[string]any{"provider": "cli-claude", "model_id": "m-1"})
	l.owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPost, l.one("/messages"), map[string]any{"content": "@[C](agent:cli-claude/m-1) hi"})
	l.owner.expectCode(http.StatusConflict, "conversation_shared_cli", http.MethodPost, l.one("/continue"),
		map[string]any{"model": map[string]any{"provider": "cli-claude", "model_id": "m-1"}, "after_entry": 1})

	if m := l.rt.models[agent]; m != defaultModel || l.rt.sets != 0 || len(l.inputs()) != 0 || l.rt.continueCalls != 0 {
		t.Fatalf("model %+v, %d sets, %d inputs, %d continues: a refused move must change nothing", m, l.rt.sets, len(l.inputs()), l.rt.continueCalls)
	}

	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.poster.id)), nil)
	l.owner.expect(http.StatusOK, http.MethodPut, l.one("/model"), map[string]any{"provider": "cli-claude", "model_id": "m-1"})
}

func (l liveEnv) transcriptOf(title string, who *client, lines ...string) Conversation {
	return linkEnv{l.env, l.ws}.withTranscript(who, title, lines...)
}

func TestNothingIsAttachedToAConversationOthersCanRead(t *testing.T) {
	l := newLiveEnv(t)
	own := l.transcriptOf("Owner's private", l.owner, "the owner's private text")
	theirs := l.transcriptOf("Poster's private", l.poster, "the poster's private text")
	link := linkEnv{l.env, l.ws}.link

	reads := 0
	l.rt.mu.Lock()
	l.rt.onMessages = func(int64) { reads++ }
	l.rt.mu.Unlock()

	for who, linked := range map[*client]Conversation{l.owner: own, l.poster: theirs} {
		reply := decode[SendReply](t, who.expect(http.StatusAccepted, http.MethodPost, l.one("/messages"), map[string]any{"content": "see " + link(linked.ID)}))
		if fmt.Sprint(reply.Skipped) != fmt.Sprint([]LinkSkip{{linked.ID, skipUnavailable}}) {
			t.Fatalf("skipped = %+v, want the link left out as unavailable", reply.Skipped)
		}
	}
	for _, in := range l.inputs() {
		if strings.Contains(in.Content, "private text") || len(entryOf(t, in).Attached) != 0 {
			t.Fatalf("text of another conversation reached one others can read: %q", in.Content)
		}
	}
	if reads != 0 {
		t.Fatalf("%d transcripts were read for a conversation others can read", reads)
	}

	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.poster.id)), nil)
	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.reader.id)), nil)
	l.say(l.owner, "see "+link(own.ID))
	if last := l.inputs(); !strings.Contains(last[len(last)-1].Content, "the owner's private text") {
		t.Fatalf("an owner's own link isn't attached again once nobody else can read: %q", last[len(last)-1].Content)
	}
}

func TestSomeoneGivenTheConversationWhileALinkIsReadGetsNoText(t *testing.T) {
	l := newLiveEnv(t)
	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.poster.id)), nil)
	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.reader.id)), nil)
	earlier := l.transcriptOf("Earlier", l.owner, "line that must not reach a new reader")
	agent := earlier.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.onMessages = func(conv int64) {
		if conv != agent {
			return
		}
		if _, err := l.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, l.conv.ID, l.reader.id, l.owner.id); err != nil {
			t.Error(err)
		}
	}
	l.rt.mu.Unlock()

	attached, skipped, err := l.svc.attach(context.Background(), l.ws, l.owner.id, l.conv.ID, "from "+linkEnv{l.env, l.ws}.link(earlier.ID))
	if err != nil {
		t.Fatal(err)
	}

	if len(attached) != 0 || fmt.Sprint(skipped) != fmt.Sprint([]LinkSkip{{earlier.ID, skipUnavailable}}) {
		t.Fatalf("attached %+v, skipped %+v: a reader who came while the text was read must not get it", attached, skipped)
	}
}

func TestNoSkillsAreListedInAConversationOthersCanRead(t *testing.T) {
	l := newLiveEnv(t)
	calls := &indexCalls{text: map[int64]string{l.owner.id: "- owner-skill (yours): T. D.\n", l.poster.id: "- poster-skill (yours): T. D.\n"}}
	l.svc.SetCapabilities(func(id, agentID int64) string { return fmt.Sprintf("cap-%d-%d", id, agentID) })
	l.svc.SetSkillIndex(calls.index)

	l.say(l.owner, "owner")
	l.say(l.poster, "poster")
	for i, in := range l.inputs() {
		if in.Skills != "" {
			t.Fatalf("message %d carries skills %q into a conversation others can read", i, in.Skills)
		}
	}

	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.poster.id)), nil)
	l.owner.expect(http.StatusNoContent, http.MethodDelete, l.one(fmt.Sprintf("/members/%d", l.reader.id)), nil)
	l.say(l.owner, "alone again")
	if got := l.inputs(); got[len(got)-1].Skills != calls.text[l.owner.id] {
		t.Fatalf("the owner's skills aren't back once nobody else can read: %q", got[len(got)-1].Skills)
	}
}

func TestAParticipantsTurnsAreCountedForTheOwner(t *testing.T) {
	l := newLiveEnv(t)
	agent := l.conv.agentIDForTest(t, l.env)
	l.rt.mu.Lock()
	l.rt.rawEntries = map[int64][]json.RawMessage{agent: {}}
	l.rt.onSubmit = func() {
		l.rt.mu.Lock()
		defer l.rt.mu.Unlock()
		l.rt.rawEntries[agent] = sendEntries(1, "script", 4, 3)
	}
	l.rt.mu.Unlock()

	l.say(l.poster, "from the participant")

	waitFor(t, "the owner's usage", func() bool {
		in, out, turns := agentUsage(t, l.env, l.owner.id)
		return in == 4 && out == 3 && turns == 1
	})
	if in, out, turns := agentUsage(t, l.env, l.poster.id); in != 0 || out != 0 || turns != 0 {
		t.Fatalf("the participant was billed %d, %d, %d for the owner's account", in, out, turns)
	}
}

func TestSharingAsParticipantIsAuditedWithItsRole(t *testing.T) {
	l := newLiveEnv(t)

	if rows := l.auditRows("conversation_shared"); len(rows) != 2 ||
		rows[0] != fmt.Sprintf(`actor=%d workspace=%d conversation=%d {"role":"participant","user_id":%d}`, l.owner.id, l.ws, l.conv.ID, l.poster.id) {
		t.Fatalf("audit rows = %q", rows)
	}
	l.grant(l.reader, "participant")
	if rows := l.auditRows("conversation_share_changed"); len(rows) != 1 ||
		rows[0] != fmt.Sprintf(`actor=%d workspace=%d conversation=%d {"role":"participant","user_id":%d}`, l.owner.id, l.ws, l.conv.ID, l.reader.id) {
		t.Fatalf("audit rows = %q", rows)
	}
	l.outsider.expect(http.StatusNotFound, http.MethodPut, path(l.ws, fmt.Sprintf("/%d/members/%d", l.conv.ID, l.outsider.id)), map[string]any{"role": "participant"})
	if rows := l.auditRows("conversation_shared"); len(rows) != 2 {
		t.Fatalf("a refused share recorded an event: %q", rows)
	}
}

func TestGuidanceClearsBeforeSharingAndReturnsOnlyInPrivate(t *testing.T) {
	for _, role := range []string{RoleViewer, RoleParticipant} {
		t.Run(role, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			guest := e.invite(owner, ws, "guest@example.com")
			profile := guidancetest.SaveSales(t, e.db, ws, owner.id)
			l := liveEnv{env: e, owner: owner, ws: ws, conv: owner.create(ws, map[string]any{"agent_id": profile})}
			calls := &indexCalls{text: map[int64]string{owner.id: "- quote (yours): Quote. Prices.\n"}}
			e.svc.SetSkillIndex(calls.index)
			e.svc.SetCapabilities(func(int64, int64) string { return "cap" })
			l.say(owner, "before")
			before := l.inputs()[0]
			if !strings.Contains(before.Agent, guidancetest.Sales) || before.Skills != calls.text[owner.id] {
				t.Fatal("missing private guidance")
			}
			member := l.one(fmt.Sprintf("/members/%d", guest.id))
			e.rt.mu.Lock()
			e.rt.clearErr = errors.New("reset refused")
			e.rt.mu.Unlock()
			owner.expect(http.StatusServiceUnavailable, http.MethodPut, member, map[string]any{"role": role})
			if e.count("SELECT count(*) FROM conversation_members") != 0 {
				t.Fatal("failed reset committed a share")
			}
			e.rt.mu.Lock()
			e.rt.clearErr = nil
			e.rt.mu.Unlock()
			l.grant(guest, role)
			e.rt.mu.Lock()
			cleared := append([]int64(nil), e.rt.cleared...)
			e.rt.mu.Unlock()
			id := l.conv.agentIDForTest(t, e)
			if len(cleared) != 2 || cleared[0] != id || cleared[1] != id {
				t.Fatalf("resets = %v", cleared)
			}
			l.say(owner, "shared")
			if role == RoleParticipant {
				l.say(guest, "participant")
			}
			for _, in := range l.inputs()[1:] {
				if in.Agent != "" || in.Skills != "" {
					t.Fatal("shared turn received private guidance")
				}
			}
			owner.expect(http.StatusNoContent, http.MethodDelete, member, nil)
			l.say(owner, "private again")
			inputs := l.inputs()
			if after := inputs[len(inputs)-1]; after.Agent != before.Agent || after.Skills != before.Skills {
				t.Fatal("private guidance did not return")
			}
		})
	}
}
