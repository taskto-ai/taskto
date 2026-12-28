package server

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

const (
	uploadedNote  = "attachments/2026-12-06/notes.md"
	uploadedImage = "attachments/2026-12-06/shot.png"
)

func gitVersion(content []byte) string {
	return plumbing.ComputeHash(plumbing.BlobObject, content).String()
}

func attachStack(t *testing.T) (*stack, *assistantRuntime) {
	s, rt := assistantStackWith(t, nil, func(svc *conversations.Service) {
		svc.SetContinueModels(func(context.Context, conversations.Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
			return []providers.Choice{{Provider: "test", Models: []providers.ModelChoice{{ID: "small", Images: true}}}}, nil
		})
	})
	rt.keepEntries = true
	return s, rt
}

func attachGrant(change map[string]any) map[string]any {
	grant := map[string]any{"files": true, "turn_files": true, "attach": true}
	for k, v := range change {
		grant[k] = v
	}
	return grant
}

func (s *stack) upload(cookie string, space int64, name string, content []byte) map[string]any {
	s.t.Helper()
	s.putFile(cookie, s.one, space, name, content)
	return map[string]any{"space_id": space, "path": name, "version": gitVersion(content)}
}

func (s *stack) replace(name, version, content string) {
	s.t.Helper()
	body := map[string]any{"content": content, "base_version": version}
	if code, out := s.browser(s.alice.cookie, http.MethodPut, s.docs(s.one, s.alice.private)+"/"+name, body); code != http.StatusOK {
		s.t.Fatalf("replace %s = %d %v", name, code, out)
	}
}

func picture(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAttachNeedsTurnFilesWhenSavedAndWhenUsed(t *testing.T) {
	s, rt := attachStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	bad := map[string]any{"open": "automatic", "files": true, "attach": true}
	if code, _ := s.browser(s.alice.cookie, "POST", base, map[string]any{"name": "sender", "assistant": bad}); code != 400 || s.scalar("SELECT count(*) FROM access_tokens") != 0 {
		t.Fatalf("attach without turn_files = %d", code)
	}
	file := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	for _, missing := range []string{"attach", "turn_files", "files"} {
		raw, made := s.assistantToken(s.alice.cookie, attachGrant(nil))
		conv := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"]
		without := "json_remove(assistant,'$." + missing + "')"
		if missing == "files" {
			without = "json_set(assistant,'$.files',json('false'))"
		}
		s.exec("UPDATE access_tokens SET assistant="+without+" WHERE id=?", id(made["id"]))
		created, sent := rt.made, len(rt.inputs)
		s.refusedAlike(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{file}})
		s.refusedAlike(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "look", "attachments": []any{file}})
		if rt.made != created || len(rt.inputs) != sent {
			t.Fatalf("without %s a file was sent", missing)
		}
	}
}

func TestAnAcceptedRequestSendsTheFileAndItsImage(t *testing.T) {
	s, rt := attachStack(t)
	note := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	shot := s.upload(s.alice.cookie, s.alice.private, uploadedImage, picture(t))
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(map[string]any{"open": "ask"}))
	asked := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{note, shot}})
	if asked["state"] != "pending" || rt.made != 0 {
		t.Fatal(asked)
	}
	_, items := s.browser(s.alice.cookie, "GET", fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	params := items["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any)
	if params["files"] != uploadedNote+"\n"+uploadedImage || params["prompt"] != "look" {
		t.Fatalf("the inbox shows %v", params)
	}
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, id(asked["request_id"]))
	if code, out := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true}); code != 204 {
		t.Fatalf("%d %v", code, out)
	}
	in := rt.inputs[0]
	if len(in.Images) != 1 || in.Images[0].MIME != "image/png" || !bytes.Equal(in.Images[0].Data, picture(t)) {
		t.Fatalf("images %+v", in.Images)
	}
	if !strings.HasPrefix(in.Content, "look\n") || !strings.Contains(in.Content, uploadedNote) || !strings.Contains(in.Content, uploadedImage) {
		t.Fatal(in.Content)
	}
	if in.Entry == nil || !strings.Contains(string(in.Entry.Data), note["version"].(string)) {
		t.Fatalf("entry %+v", in.Entry)
	}
	s.turnReads(in.Capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": uploadedNote}, "needle")
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='assistant_request_decided' AND json_extract(details,'$.accepted')=1 AND json_extract(details,'$.attachments')=2`); n != 1 {
		t.Fatalf("the decision was recorded %d times", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE details LIKE '%notes.md%'`); n != 0 {
		t.Fatal("the audit log names a file")
	}
}

func TestAFileChangedBeforeItsRequestIsAcceptedIsRefused(t *testing.T) {
	s, rt := attachStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(map[string]any{"open": "ask"}))
	file := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	asked := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{file}})
	s.replace(uploadedNote, file["version"].(string), "changed")
	path := fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, id(asked["request_id"]))
	code, out := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": true})
	if code != 409 || out["code"] != "assistant_request_files" {
		t.Fatalf("%d %v", code, out)
	}
	if rt.made != 0 || len(rt.inputs) != 0 || s.scalar("SELECT count(*) FROM conversations") != 0 || s.scalar("SELECT count(*) FROM audit_events WHERE action='assistant_request_decided'") != 0 {
		t.Fatal("a changed file started something")
	}
	if code, _ := s.browser(s.alice.cookie, "POST", path, map[string]any{"accept": false}); code != 204 {
		t.Fatalf("the request can't be declined afterwards: %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='assistant_request_decided' AND json_extract(details,'$.accepted')=0 AND json_extract(details,'$.attachments')=1`); n != 1 {
		t.Fatalf("the refusal was recorded %d times", n)
	}
}

func TestAFileChangedAfterTheFirstCheckIsNotSent(t *testing.T) {
	s, rt := attachStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(nil))
	file := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	rt.onModel = func() {
		rt.onModel = nil
		s.replace(uploadedNote, file["version"].(string), "changed")
	}
	undone := s.scalar("SELECT id FROM next_conversation")
	s.refusedAlike(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{file}})
	if rt.onModel != nil || rt.made != 1 || len(rt.inputs) != 0 {
		t.Fatalf("made %d, sent %+v", rt.made, rt.inputs)
	}
	if s.scalar("SELECT count(*) FROM conversations") != 0 || s.scalar("SELECT count(*) FROM assistant_starts") != 0 {
		t.Fatal("an empty conversation was left behind")
	}
	if next := s.scalar("SELECT id FROM next_conversation"); next != undone+1 {
		t.Fatalf("the next conversation's id is %d, want %d: the undone one's is retired", next, undone+1)
	}
}

func TestABadFileRefusesTheWholeMessage(t *testing.T) {
	s, rt := attachStack(t)
	good := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	hidden := s.upload(s.alice.cookie, s.alice.private, "attachments/2026-12-06/hidden.md", []byte("hidden"))
	s.exec(`INSERT INTO agent_private_paths(space_id,generation,path,is_folder) SELECT id,generation,'attachments/2026-12-06/hidden.md',0 FROM spaces WHERE id=?`, s.alice.private)
	plain := s.upload(s.alice.cookie, s.alice.private, "plan.md", []byte("plan"))
	undated := s.upload(s.alice.cookie, s.alice.private, "attachments/plan.md", []byte("plan"))
	with := func(key string, value any) map[string]any {
		out := map[string]any{"space_id": good["space_id"], "path": good["path"], "version": good["version"]}
		out[key] = value
		return out
	}
	bad := map[string]map[string]any{
		"another person's":              s.upload(s.bob.cookie, s.bob.private, uploadedNote, []byte("bob")),
		"a shared space's":              s.upload(s.alice.cookie, s.team, uploadedNote, []byte("team")),
		"another version":               with("version", gitVersion([]byte("other"))),
		"marked private":                hidden,
		"an ordinary doc":               plain,
		"an ordinary doc in the folder": undated,
		"one that is gone":              with("path", "attachments/2026-12-06/gone.md"),
		"an unknown space":              with("space_id", 9999),
		"the same one twice":            good,
	}
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(nil))
	asking, _ := s.assistantToken(s.alice.cookie, attachGrant(map[string]any{"open": "ask"}))
	conv := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"]
	made, sent := rt.made, len(rt.inputs)
	for name, file := range bad {
		files := []any{good, file}
		s.refusedAlike(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": files})
		s.refusedAlike(asking, "open_conversation", map[string]any{"prompt": "look", "attachments": files})
		s.refusedAlike(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "look", "attachments": files})
		if rt.made != made || len(rt.inputs) != sent || s.scalar("SELECT count(*) FROM assistant_starts WHERE state='pending'") != 0 {
			t.Fatalf("%s started something", name)
		}
	}
	if _, refused, _ := s.tool(raw, "open_conversations", map[string]any{"conversations": []any{map[string]any{"key": "a", "title": "A", "prompt": "look", "attachments": []any{good}}}}); !refused {
		t.Fatal("a batch took a file")
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "look", "attachments": []any{good}})
	if in := rt.inputs[len(rt.inputs)-1]; in.Entry == nil || !strings.Contains(in.Content, uploadedNote) {
		t.Fatalf("%+v", in)
	}
}

func TestATurnOpensOnlyTheFilesSentToItsConversation(t *testing.T) {
	s, rt := attachStack(t)
	sent := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	s.upload(s.alice.cookie, s.alice.private, "attachments/2026-12-06/other.md", []byte("other"))
	raw, made := s.assistantToken(s.alice.cookie, attachGrant(nil))
	args := map[string]any{"space_id": s.alice.private, "path": uploadedNote}
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "look"})
	s.turnRefused(rt.inputs[0].Capability, "read_doc", args, 404)
	conv := s.toolOK(raw, "send_message", map[string]any{"conversation_id": 1, "prompt": "look", "attachments": []any{sent}})["conversation_id"]
	capability := rt.inputs[1].Capability
	s.turnReads(capability, "read_doc", args, "needle")
	s.turnRefused(capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "attachments/2026-12-06/other.md"}, 404)

	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, id(made["id"]))
	patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": map[string]any{"open": "automatic", "change": true, "files": true, "turn_files": true, "host": "client.example"}}
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 204 {
		t.Fatal(code)
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conv, "prompt": "again"})
	s.turnRefused(rt.inputs[2].Capability, "read_doc", args, 404)
}

func TestAttachingKeepsToTheAgentPolicy(t *testing.T) {
	s, rt := attachStack(t)
	file := s.upload(s.alice.cookie, s.alice.private, uploadedImage, picture(t))
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(nil))
	s.agentPolicyWith(0, func(b map[string]any) { b["denied_classes"] = []string{"read"} })
	s.refusedAlike(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{file}})
	if len(rt.inputs) != 0 {
		t.Fatalf("sent %+v", rt.inputs)
	}
}

func TestTheAttachSwitchIsStoredOnlyWhenOnAndAudited(t *testing.T) {
	s := newStackDB(t, func(*Options, *sql.DB) {})
	for _, on := range []bool{false, true} {
		s.assistantToken(s.alice.cookie, attachGrant(map[string]any{"attach": on}))
	}
	if n := s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.attach') IS NOT NULL`); n != 1 {
		t.Fatalf("the switch is stored %d times", n)
	}
	var got []int64
	for _, on := range []int{0, 1} {
		got = append(got, s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_created' AND json_extract(details,'$.attach')=?`, on))
	}
	if !slices.Equal(got, []int64{1, 1}) {
		t.Fatal(got)
	}
}

func TestMyFilesAttachAndTheConversationIsNotSharedAfterwards(t *testing.T) {
	s, rt := attachStack(t)
	file := s.upload(s.alice.cookie, s.alice.private, "attachments/.personal/notes.md", []byte("needle"))
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(nil))
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "look", "attachments": []any{file}})["conversation_id"])
	s.turnReads(rt.inputs[0].Capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "attachments/.personal/notes.md"}, "needle")
	path := fmt.Sprintf("/api/workspaces/%d/conversations/%d/members/%d", s.one, conv, s.bob.id)
	if code, out := s.browser(s.alice.cookie, "PUT", path, map[string]any{"role": "viewer"}); code != 409 || out["code"] != "conversation_private_attachments" {
		t.Fatalf("sharing = %d %v", code, out)
	}
	if s.scalar("SELECT count(*) FROM conversation_members") != 0 {
		t.Fatal("shared")
	}
}
