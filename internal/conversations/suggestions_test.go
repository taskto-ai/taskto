package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

func (l liveEnv) suggest(text string) string {
	l.t.Helper()
	v := decode[Suggestion](l.t, l.reader.expect(201, "POST", l.one("/suggestions"), map[string]string{"content": text}))
	return l.one(fmt.Sprintf("/suggestions/%d", v.ID))
}

func TestSuggestionIsPrivateLiteralAndConsumedOnce(t *testing.T) {
	l := newLiveEnv(t)
	l.grant(l.poster, "viewer")
	l.setRuntimeModel("cli-claude")
	l.cliChoice()
	text := fmt.Sprintf("@[other](agent:missing/no) ask @[P](user:%d)", l.poster.id)
	url := l.suggest(text)
	list := l.one("/suggestions")
	for _, who := range []*client{l.owner, l.reader} {
		if got := decode[Suggestions](t, who.expect(200, "GET", list, nil)); len(got.Suggestions) != 1 || got.Suggestions[0].Content != text {
			t.Fatal(got)
		}
	}
	if len(l.inputs()) != 0 || len(decode[Suggestions](t, l.poster.expect(200, "GET", list, nil)).Suggestions) != 0 {
		t.Fatal("pending text visible")
	}
	l.outsider.expect(404, "POST", list, map[string]string{"content": text})
	l.reader.expect(403, "POST", url+"/send", map[string]string{})
	l.poster.expect(403, "DELETE", url, nil)
	l.owner.expect(202, "POST", url+"/send", map[string]string{})
	l.owner.expect(404, "POST", url+"/send", map[string]string{"content": "retry"})
	sent := l.inputs()
	if len(sent) != 1 || sent[0].Content != text || sent[0].Speaker != "Owner" {
		t.Fatal(sent)
	}
	var data inputData
	if err := json.Unmarshal(sent[0].Entry.Data, &data); err != nil || data.Author != l.owner.id || data.SuggestedBy != l.reader.id || !strings.HasSuffix(url, fmt.Sprintf("/%d", data.Suggestion)) || data.Provider != "cli-claude" {
		t.Fatalf("entry %+v, %v", data, err)
	}
	if l.count("SELECT count(*) FROM conversation_mention_bindings") != 0 {
		t.Fatal("notified a reader")
	}
}

func TestSuggestionChecksEditsLimitsDismissalAndRoleChanges(t *testing.T) {
	l := newLiveEnv(t)
	list := l.one("/suggestions")
	key := map[string]string{"content": syntheticKey()}
	l.reader.expectCode(400, "credential_in_message", "POST", list, key)
	l.reader.expect(400, "POST", list, map[string]string{"content": strings.Repeat("x", suggestionBytes+1)})
	l.poster.expect(403, "POST", list, map[string]string{"content": "no"})
	url := l.suggest("hello")
	l.owner.expectCode(400, "credential_in_message", "POST", url+"/send", key)
	l.owner.expect(202, "POST", url+"/send", map[string]string{"content": "edited"})
	if got := l.inputs(); len(got) != 1 || got[0].Content != "edited" {
		t.Fatal(got)
	}
	url = l.suggest("dismiss")
	l.owner.expect(204, "DELETE", url, nil)
	l.owner.expect(404, "POST", url+"/send", map[string]string{})
	for range 5 {
		url = l.suggest("draft")
	}
	l.reader.expect(429, "POST", list, map[string]string{"content": "one too many"})
	l.grant(l.reader, "participant")
	l.grant(l.reader, "viewer")
	l.owner.expect(404, "POST", url+"/send", map[string]string{})
	if l.count("SELECT count(*) FROM conversation_suggestions") != 0 {
		t.Fatal("survived role change")
	}
}

func TestSuggestionViewerRemovedDuringSend(t *testing.T) {
	l := newLiveEnv(t)
	url := l.suggest("gone")
	l.svc.agent = func(context.Context) (Runtime, error) {
		_, err := l.db.Exec("DELETE FROM memberships WHERE workspace_id=? AND user_id=?", l.ws, l.reader.id)
		return l.rt, err
	}
	l.owner.expect(404, "POST", url+"/send", map[string]string{})
	if len(l.inputs()) != 0 {
		t.Fatal("sent after removal")
	}
}

func TestSuggestionOnlyNewMentionTargetsNotify(t *testing.T) {
	l := newLiveEnv(t)
	rt := &mentionRuntime{results: map[string]agentrt.SubmitResult{}}
	old := "@[A](user:042)"
	_, ids, err := l.svc.submitNewMentions(t.Context(), rt, l.conv.ID, l.conv.agentIDForTest(t, l.env), l.owner.id, old+" @[B](user:43)", old, agentrt.Input{RequestID: "suggestion:1"})
	if err != nil || len(ids) != 1 || ids[0] != 43 {
		t.Fatalf("%v %v", ids, err)
	}
}

func TestSuggestionConcurrentSend(t *testing.T) {
	l := newLiveEnv(t)
	url := l.suggest("pick one") + "/send"
	results := make(chan int, 2)
	for _, text := range []string{"first", "second"} {
		go func() { results <- l.owner.do("POST", url, map[string]string{"content": text}).Code }()
	}
	a, b := <-results, <-results
	if min(a, b) != 202 || max(a, b) != 404 || len(l.inputs()) != 1 {
		t.Fatalf("statuses %d and %d, inputs %d", a, b, len(l.inputs()))
	}
}
