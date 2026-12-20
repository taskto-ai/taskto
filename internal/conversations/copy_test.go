package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/providers"
)

func TestGuestCopyOnlyKeepsHumanAndAgentText(t *testing.T) {
	for _, role := range []string{RoleViewer, RoleParticipant} {
		t.Run(role, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			guest := e.invite(owner, ws, "guest@example.com")
			other := e.invite(owner, ws, "other@example.com")
			source := owner.create(ws, map[string]any{"title": privateTitle, "agent_id": e.agentProfile(ws, owner.id, "workspace")})
			agent := source.agentIDForTest(t, e)
			base := path(ws, fmt.Sprintf("/%d", source.ID))
			url := base + "/copy"
			other.expectCode(404, "conversation_not_found", "POST", url, nil)
			owner.expectCode(403, "conversation_copy_guest", "POST", url, nil)
			owner.expect(200, "PUT", fmt.Sprintf("%s/members/%d", base, guest.id), map[string]string{"role": role})
			guest.expectCode(404, "conversation_not_found", "POST", path(e.workspace(owner, guest), fmt.Sprintf("/%d/copy", source.ID)), nil)
			guest.expectCode(400, "invalid_json", "POST", url, map[string]any{"history": []string{"injected"}})
			if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions='allow_all', effort='high' WHERE id=?`, source.ID); err != nil {
				t.Fatal(err)
			}
			entries := []json.RawMessage{
				json.RawMessage(`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"first"}]}`),
				json.RawMessage(`{"id":2,"kind":"taskto.input","data":{"v":1,"author":12,"provider":"private","text":"typed"},"model":[{"role":"user","content":"expanded input"}]}`),
				json.RawMessage(`{"id":3,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"toolUse","content":[{"type":"text","text":"tool step"},{"type":"toolCall","arguments":{"value":"hidden"}}]}]}`),
				json.RawMessage(`{"id":4,"kind":"pi.tool-result","model":[{"role":"toolResult","content":[{"type":"text","text":"tool output"}]}]}`),
				json.RawMessage(`{"id":5,"kind":"pi.compaction","model":[{"role":"user","content":"summary"}]}`),
				json.RawMessage(`{"id":6,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"error","errorMessage":"provider failure","content":[{"type":"text","text":"partial"}]}]}`),
				json.RawMessage(`{"id":7,"kind":"pi.assistant","model":[{"role":"assistant","stopReason":"stop","provider":"private","content":[{"type":"thinking","text":"hidden"},{"type":"text","text":"the "},{"type":"text","text":"answer","signature":"private"}]}]}`),
				json.RawMessage(`{"id":8,"kind":"taskto.input","data":{"v":1,"author":8},"model":[{"role":"user","content":[{"type":"text","text":"more"},{"type":"image","data":"private"}]}]}`),
			}
			entries = append(entries,
				json.RawMessage(`{"id":9,"kind":"pi.user","model":[{"role":"user","content":"automated prompt"}]}`),
				json.RawMessage(`{"id":10,"kind":"taskto.input","data":{"v":1},"model":[{"role":"user","content":"no author"}]}`),
				json.RawMessage(`{"id":11,"kind":"taskto.input","data":{"v":1,"author":1,"text":""},"model":[{"role":"user","content":"expanded context"}]}`),
			)
			for i := 12; i < 120; i++ {
				entries = append(entries, json.RawMessage(fmt.Sprintf(`{"id":%d,"kind":"taskto.note","data":{"text":"secret note"},"model":[{"role":"user","content":"never trust the role alone"}]}`, i)))
			}
			entries = append(entries, json.RawMessage(`{"id":120,"kind":"taskto.copy","model":[{"role":"user","content":"last"}]}`))
			e.rt.rawEntries = map[int64][]json.RawMessage{agent: entries}
			e.svc.SetContinueModels(func(_ context.Context, p Principal, _ func(providers.Choice) bool) ([]providers.Choice, error) {
				if p.User != guest.id || p.Workspace != ws || p.Conversation != 0 {
					t.Fatalf("model principal %+v", p)
				}
				return e.runnable[1:], nil
			})
			if _, err := e.db.Exec("UPDATE conversation_purge_floor SET last_id = 900"); err != nil {
				t.Fatal(err)
			}
			made := decode[Conversation](t, guest.expect(201, "POST", url, struct{}{}))
			if made.Agent != nil || e.count("SELECT count(*) FROM conversation_agents WHERE conversation_id=?", made.ID) != 0 {
				t.Fatal("a guest inherited private guidance")
			}
			if made.ID <= 900 {
				t.Fatal("guest copy reused a retired conversation id")
			}
			newAgent := made.agentIDForTest(t, e)
			if made.ID == source.ID || newAgent == agent || made.WorkspaceID != ws || made.Owner.ID != guest.id || made.Role != RoleOwner || made.CLIPermissions != "ask" || made.Effort != nil || made.Origin != nil || made.Title != "" || made.ArchivedAt != nil {
				t.Fatalf("unexpected copy %+v", made)
			}
			want := []agentrt.Message{{Role: "user", Text: "first"}, {Role: "user", Text: "typed"}, {Role: "assistant", Text: "the answer"}, {Role: "user", Text: "more"}, {Role: "user", Text: "last"}}
			if !slices.Equal(e.rt.copied, want) || e.rt.models[newAgent].Provider != "backup" || len(e.rt.inputs) != 0 || e.rt.continueCalls != 0 {
				t.Fatalf("copied %+v, model %+v, submissions %+v", e.rt.copied, e.rt.models[newAgent], e.rt.inputs)
			}
			if len(members(t, guest, ws, made.ID)) != 0 || !slices.Equal(ids(listOf(t, guest, ws, "")), []int64{made.ID}) {
				t.Fatal("copy is not private and listed")
			}
			owner.expectCode(404, "conversation_not_found", "GET", path(ws, fmt.Sprintf("/%d", made.ID)), nil)
			guest.expectCode(403, "conversation_read_only", "POST", base+"/cli-permissions/x", map[string]bool{"allow": true})
			if got := members(t, owner, ws, source.ID); len(got) != 1 || got[0].Role != role {
				t.Fatalf("source members %+v", got)
			}
			if held, err := e.svc.toolsHeld(t.Context(), source.ID); err != nil || held != (role == RoleParticipant) {
				t.Fatalf("tools held %v: %v", held, err)
			}
		})
	}
}

func TestGuestCopyRechecksAccessBeforeAndAfterCreatingHistory(t *testing.T) {
	for _, stage := range []string{"reading", "creating", "replaced"} {
		t.Run(stage, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			guest := e.invite(owner, ws, "guest@example.com")
			source := owner.create(ws, nil)
			e.shareWith(owner, ws, source.ID, guest)
			e.rt.rawEntries = map[int64][]json.RawMessage{source.agentIDForTest(t, e): {json.RawMessage(`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"private"}]}`)}}
			revoke := func() { owner.expect(204, "DELETE", path(ws, fmt.Sprintf("/%d/members/%d", source.ID, guest.id)), nil) }
			switch stage {
			case "reading":
				e.rt.onEntries = revoke
			case "creating":
				e.rt.onCopy = revoke
			case "replaced":
				e.rt.onCopy = func() { e.replaceConversation(source.ID, ws, owner, guest) }
			}
			guest.expectCode(404, "conversation_not_found", "POST", path(ws, fmt.Sprintf("/%d/copy", source.ID)), struct{}{})
			if n := e.count("SELECT count(*) FROM conversations"); n != 1 || stage == "reading" && len(e.rt.copied) != 0 {
				t.Fatalf("%d conversations, copied %+v", n, e.rt.copied)
			}
		})
	}
}

func TestCopyRefusesEmptyPrivateOrOversizedHistory(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	guest := e.invite(owner, ws, "guest@example.com")
	source := owner.create(ws, nil)
	e.shareWith(owner, ws, source.ID, guest)
	for _, tc := range []struct {
		raw    string
		status int
		code   string
	}{
		{`{"id":1,"kind":"taskto.note","data":{"text":"a note"}}`, 409, "conversation_copy_empty"},
		{`{"id":1,"kind":"taskto.input","data":{"v":1,"files":[{}]},"model":[{"role":"user","content":"file"}]}`, 409, "conversation_private_attachments"},
		{`{"id":1,"kind":"taskto.input","data":{"v":1,"cited":true},"model":[{"role":"user","content":"citation"}]}`, 409, "conversation_private_attachments"},
		{`{"id":1,"kind":"taskto.input","data":{"v":1,"private":true},"model":[{"role":"user","content":"check output"}]}`, 409, "conversation_private_attachments"},
		{`{"id":1,"kind":"taskto.input","data":{"v":1,"attached":[{}]},"model":[{"role":"user","content":"transcript"}]}`, 409, "conversation_private_attachments"},
		{`{"id":1,"kind":"taskto.input","data":{"v":1,"author":1},"model":[{"role":"user","content":"` + strings.Repeat("x", maxCopyBytes+1) + `"}]}`, 413, "conversation_copy_large"},
	} {
		e.rt.rawEntries = map[int64][]json.RawMessage{source.agentIDForTest(t, e): {json.RawMessage(tc.raw)}}
		guest.expectCode(tc.status, tc.code, "POST", path(ws, fmt.Sprintf("/%d/copy", source.ID)), struct{}{})
	}
	if len(e.rt.created) != 1 {
		t.Fatal("created a runtime after refusal")
	}
}

func TestRealAgentGuestCopyIsIdleAndIndependent(t *testing.T) {
	a := startRealAgentAt(t, "before-write")
	e := newEnv(t, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	e.svc.admitLimit = time.Second * 3
	owner, ws := e.setup()
	guest := e.invite(owner, ws, "guest@example.com")
	c := owner.create(ws, nil)
	source := c.agentIDForTest(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	send := func(who *client, id int64, content string) {
		sub := decode[SendReply](t, who.expect(http.StatusAccepted, "POST", path(ws, fmt.Sprintf("/%d/messages", id)), map[string]string{"content": content}))
		if settled, err := a.client.Wait(ctx, sub.SubmissionID); err != nil || settled.Status != "done" {
			t.Fatalf("submission %+v: %v", settled, err)
		}
	}
	send(owner, c.ID, "hello")
	owner.expect(202, "POST", notesPath(ws, c.ID), map[string]string{"content": "note for people"})
	e.shareWith(owner, ws, c.ID, guest)
	messages := func(id int64) ([]agentrt.Message, error) {
		msgs, err := a.client.Messages(ctx, id)
		return slices.DeleteFunc(msgs, func(m agentrt.Message) bool { return m.Role == "system" }), err
	}
	before, err := messages(source)
	if err != nil || len(before) != 2 {
		t.Fatalf("source %+v: %v", before, err)
	}
	made := decode[Conversation](t, guest.expect(201, "POST", path(ws, fmt.Sprintf("/%d/copy", c.ID)), struct{}{}))
	id := made.agentIDForTest(t, e)
	if busy, err := a.client.Busy(ctx, id); err != nil || busy {
		t.Fatalf("busy %v: %v", busy, err)
	}
	if got, err := messages(id); err != nil || !slices.Equal(got, before) {
		t.Fatalf("copy %+v: %v, want %+v", got, err, before)
	}
	raw, err := a.client.Entries(ctx, id, 0, 100)
	var page entryPage
	if err != nil || json.Unmarshal(raw, &page) != nil || len(page.Entries) != 2 || strings.Contains(string(raw), "note for people") || len(turnsOf(page.Entries, 0, tailClosed)) > 0 {
		t.Fatalf("copy entries %s: %v", raw, err)
	}
	send(guest, made.ID, "follow up")
	if got, err := messages(id); err != nil || len(got) != 4 || !slices.Equal(got[:2], before) {
		t.Fatalf("continued copy %+v: %v", got, err)
	}
	if got, err := messages(source); err != nil || !slices.Equal(got, before) {
		t.Fatalf("source changed %+v: %v", got, err)
	}
	waitFor(t, "one turn for the guest", func() bool {
		return e.count("SELECT coalesce(sum(turns),0) FROM agent_usage_daily WHERE user_id=?", guest.id) == 1
	})
}

func TestRealAgentPublicTextKeepsSharedOwnerInputWithoutSpeakerOrNote(t *testing.T) {
	a := startRealAgentAt(t, "before-write")
	e := newEnv(t, false)
	e.svc.agent = func(context.Context) (Runtime, error) { return Client(a.client), nil }
	e.svc.admitLimit = 5 * time.Second
	owner, ws := e.setup()
	guest := e.invite(owner, ws, "guest@example.com")
	c := owner.create(ws, nil)
	base := path(ws, fmt.Sprintf("/%d", c.ID))
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	send := func(who *client, content, key string) SendReply {
		t.Helper()
		sub := decode[SendReply](t, who.expect(202, "POST", base+"/messages", map[string]string{"content": content, "request_id": key}))
		if settled, err := a.client.Wait(ctx, sub.SubmissionID); err != nil || settled.Status != "done" {
			t.Fatalf("submission %+v: %v", settled, err)
		}
		return sub
	}
	mention := fmt.Sprintf("@[Guest](user:%d)", guest.id)
	if sub := send(owner, mention, "mention"); !slices.Equal(sub.NotNotified, []int64{guest.id}) {
		t.Fatalf("no invitation offered: %+v", sub)
	}
	guest.expect(404, "GET", base, nil)
	share := fmt.Sprintf("%s/members/%d", base, guest.id)
	owner.expect(200, "PUT", share, map[string]any{"role": "viewer", "if_new": true})
	guest.expect(200, "GET", base, nil)
	guest.expect(403, "POST", base+"/messages", map[string]string{"content": "not yet"})
	guest.expect(403, "POST", base+"/notes", map[string]string{"content": "not allowed"})
	owner.expect(200, "PUT", share, map[string]string{"role": "participant"})
	send(guest, "guest input", "guest")
	owner.expect(202, "POST", notesPath(ws, c.ID), map[string]string{"content": "private note"})
	send(owner, "hello", "owner")
	p, err := e.svc.PublicSource(ctx, ws, owner.id, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.PublicText(ctx, p)
	if err != nil || len(got) != 4 || got[0].Text != mention || got[1].Role != "assistant" || got[2] != (agentrt.Message{Role: "user", Text: "hello"}) || got[3].Role != "assistant" || strings.Contains(got[3].Text, "private note") {
		t.Fatalf("messages %+v, %v", got, err)
	}
}
