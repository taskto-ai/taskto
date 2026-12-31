package conversations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

func linkedInput(id int, source int64) string {
	return entryLine(map[string]any{"id": id, "kind": "taskto.input",
		"data":  map[string]any{"v": 1, "author": 1, "text": "typed", "attached": []any{map[string]any{"conversation": source, "title": "t"}}},
		"model": []any{map[string]any{"role": "user", "content": "typed\n\n---\nContext"}}})
}

func searchResult(id int, sources ...int64) string {
	hits := []any{}
	for _, source := range sources {
		hits = append(hits, map[string]any{"conversation_id": source, "title": "t", "snippet": "s"})
	}
	return textResult(id, "search_conversations", map[string]any{"results": hits})
}

func childResult(id int, tool, reply string, child int64) string {
	return textResult(id, tool, Family{Children: []ChildStatus{{ID: 1, Conversation: child, State: "done", Reply: reply}}})
}

func textResult(id int, tool string, reply any) string {
	text, err := json.Marshal(reply)
	if err != nil {
		panic(err)
	}
	return otherToolEntry(id, tool, string(text))
}

func (c citationEnv) older(entries ...string) Conversation {
	c.t.Helper()
	conv := c.owner.create(c.ws, nil)
	c.transcript(conv, entries...)
	c.unclassify(conv.ID)
	return conv
}

func (c citationEnv) unclassify(id int64) {
	c.t.Helper()
	if _, err := c.db.Exec(`UPDATE conversations SET owner_only_scan = 1, owner_only_content = 0 WHERE id = ?`, id); err != nil {
		c.t.Fatal(err)
	}
}

func (c citationEnv) sweep() {
	c.t.Helper()
	if err := c.svc.classifyPending(c.t.Context()); err != nil {
		c.t.Fatal(err)
	}
}

func (c citationEnv) settled(conv Conversation, marked bool) {
	c.t.Helper()
	var pending bool
	if err := c.db.QueryRow(`SELECT owner_only_scan FROM conversations WHERE id = ?`, conv.ID).Scan(&pending); err != nil {
		c.t.Fatal(err)
	}
	if pending || c.isOwnerOnly(conv.ID) != marked {
		c.t.Fatalf("conversation %d is pending %v, marked %v; want classified, marked %v", conv.ID, pending, c.isOwnerOnly(conv.ID), marked)
	}
}

func (c citationEnv) asChildOf(parent, child Conversation, job int64) {
	c.t.Helper()
	for _, q := range []string{
		`INSERT INTO conversation_children (id, parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder, title, prompt, provider, model, effort)
			SELECT ?1, id, owner_id, workspace_id, agent_id, 'k' || ?1, x'00', 1, 1, 'f', 't', 'p', 'p', 'm', '' FROM conversations WHERE id = ?2 AND ?3 = ?3`,
		`DROP TRIGGER conversations_fixed_identity`,
		`UPDATE conversations SET origin = 'child:' || ?1, origin_kind = 'child' WHERE id = ?3 AND ?2 = ?2`,
	} {
		args := []any{job, parent.ID, child.ID}
		if strings.HasPrefix(q, "DROP") {
			args = nil
		}
		if _, err := c.db.Exec(q, args...); err != nil {
			c.t.Fatal(err)
		}
	}
}

func TestAnOlderConversationIsMarkedByWhereItsTextCameFrom(t *testing.T) {
	type source func(citationEnv) int64
	fileRead := []string{legacyQuestion(1), resultEntry(2, "f1", "read_file"), legacyReply(3, quotedPage)}
	plain := []string{legacyQuestion(1), legacyReply(2, earlyAnswer)}
	sources := map[string]struct {
		make   source
		marked bool
	}{
		"marked": {func(c citationEnv) int64 {
			conv := c.owner.create(c.ws, nil)
			c.setOwnerOnly(conv.ID)
			return conv.ID
		}, true},
		"not classified, with a file":     {func(c citationEnv) int64 { return c.older(fileRead...).ID }, true},
		"not classified, a hop from one":  {func(c citationEnv) int64 { return c.older(linkedInput(1, c.older(fileRead...).ID)).ID }, true},
		"removed":                         {func(citationEnv) int64 { return 9999 }, true},
		"ordinary":                        {func(c citationEnv) int64 { return c.owner.create(c.ws, nil).ID }, false},
		"not classified, ordinary":        {func(c citationEnv) int64 { return c.older(plain...).ID }, false},
		"not classified, a hop from none": {func(c citationEnv) int64 { return c.older(searchResult(1, c.older(plain...).ID)).ID }, false},
	}
	ways := map[string]func(int, int64) string{
		"linked":        linkedInput,
		"found":         func(id int, source int64) string { return searchResult(id, source) },
		"read a child":  func(id int, source int64) string { return childResult(id, readChildTool, "done", source) },
		"waited for it": func(id int, source int64) string { return childResult(id, waitChildrenTool, "done", source) },
	}
	for way, entry := range ways {
		for name, src := range sources {
			t.Run(way+"/"+name, func(t *testing.T) {
				l := newLegacyEnv(t, legacyQuestion(1))
				from := src.make(l.citationEnv)
				l.transcript(l.current, legacyQuestion(1), legacyReply(2, earlyAnswer), entry(3, from), legacyReply(4, quotedPage))
				l.classify()
				scan, marked, hold := l.state()
				if scan || marked != src.marked || hold.Valid != src.marked || src.marked && hold.Int64 != 3 {
					t.Fatalf("classified = scan %v, marked %v, hold %v; want marked %v from entry 3", scan, marked, hold, src.marked)
				}
				messages, _, _, _ := l.readerSees()
				if strings.Contains(messages, quotedPage) == src.marked || !strings.Contains(messages, earlyAnswer) {
					t.Fatalf("the reader's messages = %s", messages)
				}
			})
		}
	}
}

func TestAResultThatCannotBeReadCountsAsPrivateAndOneWithNoTextDoesNot(t *testing.T) {
	c := newCitationEnv(t)
	private := c.owner.create(c.ws, nil)
	c.setOwnerOnly(private.ID)
	for name, tc := range map[string]struct {
		entry  string
		marked bool
	}{
		"a cut search result":       {otherToolEntry(1, "search_conversations", `{"results":[{"conversation_id":`), true},
		"a search hit with no id":   {textResult(1, "search_conversations", map[string]any{"results": []any{map[string]any{}}}), true},
		"a cut child result":        {otherToolEntry(1, "wait_conversations", `{"children":[`), true},
		"a child reply with no id":  {childResult(1, readChildTool, "done", 0), true},
		"a link with no id":         {linkedInput(1, 0), true},
		"a search that found none":  {searchResult(1), false},
		"a child with no reply yet": {childResult(1, waitChildrenTool, "", private.ID), false},
		"a CLI turn that searched":  {legacyCLITurn(1, false, map[string]any{"tools": []string{"mcp__taskto__search_conversations"}}), true},
	} {
		t.Run(name, func(t *testing.T) {
			current := c.older(tc.entry)
			c.sweep()
			c.settled(current, tc.marked)
		})
	}
}

func TestAnOlderChildIsMarkedByItsParent(t *testing.T) {
	for name, tc := range map[string]struct {
		parent string
		marked bool
	}{
		"private parent":  {resultEntry(1, "f1", "read_file"), true},
		"ordinary parent": {legacyQuestion(1), false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			parent, child := c.older(tc.parent), c.older(legacyQuestion(1), legacyReply(2, earlyAnswer))
			c.asChildOf(parent, child, 7)
			c.sweep()
			c.settled(child, tc.marked)
			c.settled(parent, tc.marked)
		})
	}
	t.Run("removed parent", func(t *testing.T) {
		c := newCitationEnv(t)
		parent, child := c.older(legacyQuestion(1)), c.older(legacyQuestion(1))
		c.asChildOf(parent, child, 7)
		if _, err := c.db.Exec(`DELETE FROM conversations WHERE id = ?`, parent.ID); err != nil {
			t.Fatal(err)
		}
		c.sweep()
		c.settled(child, true)
	})
}

func TestConversationsThatReadEachOtherAreAllClassified(t *testing.T) {
	for name, last := range map[string]string{"ordinary": legacyQuestion(2), "private": resultEntry(2, "f1", "read_file")} {
		t.Run(name, func(t *testing.T) {
			c := newCitationEnv(t)
			var ring []Conversation
			for range 6 {
				ring = append(ring, c.older())
			}
			for i, conv := range ring {
				entries := []string{searchResult(1, ring[(i+1)%len(ring)].ID, ring[(i+2)%len(ring)].ID, conv.ID)}
				if i == 3 {
					entries = append(entries, last)
				}
				c.transcript(conv, entries...)
			}
			var reads atomic.Int64
			c.rt.setOnRead(func(op string) {
				if op == "entries" {
					reads.Add(1)
				}
			})
			c.sweep()
			for _, conv := range ring {
				c.settled(conv, name == "private")
			}
			if n := reads.Load(); n > int64(3*len(ring)) {
				t.Fatalf("%d reads for %d conversations: histories are read again for each other", n, len(ring))
			}
		})
	}
}

func TestTheSourcesOfAConversationAreReadBeforeItIsHeld(t *testing.T) {
	c := newCitationEnv(t)
	source := c.older(legacyQuestion(1))
	current := c.older(searchResult(1, source.ID))
	agent := source.agentIDForTest(t, c.env)
	var free atomic.Bool
	c.rt.mu.Lock()
	c.rt.rawEntries[agent] = []json.RawMessage{json.RawMessage(legacyQuestion(1))}
	c.rt.mu.Unlock()
	var reads atomic.Int64
	c.rt.setOnRead(func(op string) {
		if op != "entries" || reads.Add(1) != 2 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if release, err := c.svc.gate.Use(ctx, current.ID); err == nil {
			free.Store(true)
			release()
		}
	})
	rt, err := c.svc.exportRuntime(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p := pendingConversation{id: current.ID, workspace: c.ws, owner: c.owner.id, agent: current.agentIDForTest(t, c.env)}
	if err := c.svc.classifyHeld(t.Context(), rt, p, c.svc.admitLimit); err != nil {
		t.Fatal(err)
	}
	if !free.Load() {
		t.Fatal("the conversation could not be used while its source was read")
	}
	c.settled(current, false)
}

func TestAnOlderConversationThatNamesAPersonalFileIsMarked(t *testing.T) {
	c := newCitationEnv(t)
	doc := c.doc(privateSpace, "plan.md")
	said, err := json.Marshal("see " + doc)
	if err != nil {
		t.Fatal(err)
	}
	for name, entry := range map[string]string{
		"a note":       fmt.Sprintf(`{"id":1,"kind":"taskto.note","data":{"v":1,"author":%d,"text":%s}}`, c.owner.id, said),
		"a message":    fmt.Sprintf(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":%s}]}`, said),
		"plain":        legacyQuestion(1),
		"its title":    legacyQuestion(1),
		"skill folder": legacyQuestion(1),
	} {
		t.Run(name, func(t *testing.T) {
			current := c.older(entry)
			var err error
			switch name {
			case "its title":
				_, err = c.db.Exec(`UPDATE conversations SET title = ? WHERE id = ?`, doc, current.ID)
			case "skill folder":
				_, err = c.db.Exec(`INSERT INTO skill_folders (conversation_id, space_id, generation, folder) VALUES (?, 7, 1, 'work')`, current.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			c.sweep()
			c.settled(current, name != "plain")
		})
	}
	c.failing.Store(true)
	current := c.older(fmt.Sprintf(`{"id":1,"kind":"pi.user","model":[{"role":"user","content":%s}]}`, said))
	if err := c.svc.classifyPending(t.Context()); err == nil {
		t.Fatal("a scan that could not look up a space succeeded")
	}
	if held, err := holdsOwnerOnly(t.Context(), c.db, current.ID); err != nil || !held {
		t.Fatalf("a conversation whose files could not be checked is held %v, %v", held, err)
	}
}

func TestSharingAnOlderConversationLooksAtItsSources(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	private := c.older(resultEntry(1, "f1", "read_file"))
	found := c.older(searchResult(1, private.ID))
	c.refuseShare(found, reader)
	c.settled(found, true)
	plain := c.older(searchResult(1, c.older(legacyQuestion(1)).ID))
	c.owner.expect(http.StatusOK, http.MethodPut, path(c.ws, fmt.Sprintf("/%d/members/%d", plain.ID, reader.id)), map[string]any{"role": "viewer"})
}

func TestAChildOpenedByAConversationNotClassifiedWaitsForItsClassification(t *testing.T) {
	for name, entry := range map[string]string{"private": resultEntry(1, "f1", "read_file"), "ordinary": legacyQuestion(1)} {
		t.Run(name, func(t *testing.T) {
			f := newChildEnv(t)
			reader := f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.delegate()
			a := f.open("a")
			f.exec(`UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`, f.p.Conversation)
			f.rt.rawEntries[f.p.AgentConversation] = []json.RawMessage{json.RawMessage(entry)}
			f.tick()
			child := f.childOf(a)
			if held, err := holdsOwnerOnly(t.Context(), f.db, child.ID); err != nil || !held || f.isOwnerOnly(child.ID) {
				t.Fatalf("the child is held %v, marked %v, %v; want held until it is classified", held, f.isOwnerOnly(child.ID), err)
			}
			f.finish(f.expect(a, "running"))
			f.tick()
			if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "adopt", ChildAction{ID: a, Round: 1}); err != nil {
				t.Fatal(err)
			}
			if name == "private" {
				linkEnv{f.env, f.p.Workspace}.refuseShare(f.owner, reader, child)
				return
			}
			f.owner.expect(http.StatusOK, http.MethodPut, path(f.p.Workspace, fmt.Sprintf("/%d/members/%d", child.ID, reader.id)), map[string]any{"role": "viewer"})
		})
	}
}

type runtimeWithout struct {
	Runtime
	gone int64
}

func (r runtimeWithout) Entries(ctx context.Context, conversation, before int64, limit int) (json.RawMessage, error) {
	if conversation == r.gone {
		return nil, &agentrt.StatusError{Code: http.StatusNotFound, Message: "no such conversation"}
	}
	return r.Runtime.Entries(ctx, conversation, before, limit)
}

func TestASourceTheAgentRuntimeNoLongerHasCountsAsPrivate(t *testing.T) {
	c := newCitationEnv(t)
	source := c.older(legacyQuestion(1))
	current := c.older(searchResult(1, source.ID))
	rt := runtimeWithout{c.rt, source.agentIDForTest(t, c.env)}
	p := pendingConversation{id: current.ID, workspace: c.ws, owner: c.owner.id, agent: current.agentIDForTest(t, c.env)}
	if err := c.svc.classifyHeld(t.Context(), rt, p, c.svc.admitLimit); err != nil {
		t.Fatal(err)
	}
	c.settled(current, true)
}

func TestAnOlderConversationIsNotSharedWhileItsSourcesTakeTooLongToRead(t *testing.T) {
	c := newCitationEnv(t)
	reader := c.invite(c.owner, c.ws, "reader@example.com")
	source := c.older(searchResult(1, c.older(legacyQuestion(1)).ID))
	current := c.older(searchResult(1, source.ID))
	c.svc.exportTimeout = 200 * time.Millisecond
	c.rt.setOnRead(func(op string) {
		if op == "entries" {
			time.Sleep(150 * time.Millisecond)
		}
	})
	share := path(c.ws, fmt.Sprintf("/%d/members/%d", current.ID, reader.id))
	c.owner.expectCode(http.StatusConflict, "conversation_busy", http.MethodPut, share, map[string]any{"role": "viewer"})
	c.rt.setOnRead(nil)
	c.owner.expect(http.StatusOK, http.MethodPut, share, map[string]any{"role": "viewer"})
}
