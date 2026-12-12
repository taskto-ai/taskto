package agenttools

import (
	"bytes"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func (w *world) onComputer(user, conv int64) Caller {
	c := w.caller(user, conv)
	c.OnComputer = true
	return c
}

func wantKeptOff(t *testing.T, label string, err error) {
	t.Helper()
	var refused *Refusal
	if !errors.As(err, &refused) || refused.Code != apierr.CodeSpaceKeptOffComputers || refused.Status != http.StatusForbidden {
		t.Fatalf("%s: err = %v, want the %s refusal", label, err, apierr.CodeSpaceKeptOffComputers)
	}
}

func wantNotFound(t *testing.T, label string, err error) {
	t.Helper()
	var refused *Refusal
	if !errors.As(err, &refused) || refused.Status != http.StatusNotFound || refused.Code != "" {
		t.Fatalf("%s: err = %v, want a plain not found", label, err)
	}
}

func TestAComputerTurnIsRefusedASpaceWithOfflineDownloadsOff(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	w.setOffline(w.shared, false)
	node := w.onComputer(w.alice, w.aliceConv)
	for _, c := range append(w.sharedReads(seed), w.sharedWrites(seed)...) {
		_, err := w.callAs(node, c.tool, c.args)
		wantKeptOff(t, c.tool, err)
	}
	docs, err := w.callAs(w.caller(w.alice, w.aliceConv), "list_docs", map[string]any{"space_id": w.shared})
	requireNoError(t, "the same call off a computer", err)
	if !bytes.Contains(docs, []byte("notes.md")) || bytes.Contains(docs, []byte("more.md")) {
		t.Fatalf("the refused writes changed the space: %s", docs)
	}
}

func TestAComputerTurnReadsAndWritesASpaceWithOfflineDownloadsOn(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	node := w.onComputer(w.alice, w.aliceConv)
	server := w.caller(w.alice, w.aliceConv)
	for _, c := range w.sharedReads(seed) {
		want, err := w.callAs(server, c.tool, c.args)
		requireNoError(t, c.tool+" off the computer", err)
		got, err := w.callAs(node, c.tool, c.args)
		requireNoError(t, c.tool+" on the computer", err)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s differs on a computer:\nserver: %s\n  node: %s", c.tool, want, got)
		}
	}
	for _, c := range w.sharedWrites(seed) {
		_, err := w.callAs(node, c.tool, c.args)
		requireNoError(t, c.tool+" on the computer", err)
	}
	for _, tool := range []string{"list_spaces", "list_members", "list_skills", "list_routines", "app_catalog"} {
		want, err := w.callAs(server, tool, map[string]any{})
		requireNoError(t, tool, err)
		got, err := w.callAs(node, tool, map[string]any{})
		requireNoError(t, tool, err)
		if tool != "list_routines" && !bytes.Equal(got, want) {
			t.Fatalf("%s differs on a computer:\nserver: %s\n  node: %s", tool, want, got)
		}
	}
}

func TestAServerTurnIsNeverRefusedForOfflineDownloads(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	w.setOffline(w.shared, false)
	server := w.caller(w.alice, w.aliceConv)
	for _, c := range append(w.sharedReads(seed), w.sharedWrites(seed)...) {
		_, err := w.callAs(server, c.tool, c.args)
		requireNoError(t, c.tool, err)
	}
}

func TestTheSettingTakesEffectOnTheNextCallOfTheSameTurn(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	node := w.onComputer(w.alice, w.aliceConv)
	for _, on := range []bool{true, false, true, false} {
		w.setOffline(w.shared, on)
		_, err := w.callAs(node, "read_doc", map[string]any{"space_id": w.shared, "path": "notes.md"})
		_, cardErr := w.callAs(node, "show_card", map[string]any{"space_id": w.shared, "board_id": seed.board, "card_id": seed.card})
		hits, searchErr := w.callAs(node, "search_docs", map[string]any{"query": "zanzibar"})
		requireNoError(t, "search_docs", searchErr)
		if found := bytes.Contains(hits, []byte("notes.md")); found != on {
			t.Fatalf("search_docs with offline downloads on=%v: %s", on, hits)
		}
		if on {
			requireNoError(t, "read_doc", err)
			requireNoError(t, "show_card", cardErr)
			continue
		}
		wantKeptOff(t, "read_doc", err)
		wantKeptOff(t, "show_card", cardErr)
	}
}

func TestAComputerTurnNeitherListsNorSearchesASpaceKeptOffDevices(t *testing.T) {
	w := newWorld(t)
	w.seedShared()
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": "mine.md", "content": "zanzibar mine"})
	w.setOffline(w.shared, false)
	node := w.onComputer(w.alice, w.aliceConv)

	spaces, err := w.callAs(node, "list_spaces", map[string]any{})
	requireNoError(t, "list_spaces", err)
	if bytes.Contains(spaces, []byte(`"Team"`)) || !bytes.Contains(spaces, []byte(`"private"`)) {
		t.Fatalf("list_spaces on a computer = %s", spaces)
	}
	for _, tool := range []string{"search_docs", "search_cards", "search_records"} {
		out, err := w.callAs(node, tool, map[string]any{"query": "zanzibar"})
		requireNoError(t, tool, err)
		if bytes.Contains(out, []byte("notes.md")) || bytes.Contains(out, []byte("Ship it")) || bytes.Contains(out, []byte("zanzibar record")) {
			t.Fatalf("%s on a computer found the space kept off devices: %s", tool, out)
		}
	}
	out, err := w.callAs(node, "search_docs", map[string]any{"query": "zanzibar"})
	requireNoError(t, "search_docs", err)
	if !bytes.Contains(out, []byte("mine.md")) {
		t.Fatalf("search_docs on a computer lost the person's own space: %s", out)
	}
}

func TestAnotherUsersSpaceIsStillNotFoundOnAComputer(t *testing.T) {
	w := newWorld(t)
	w.setOffline(w.bobPrivate, false)
	node := w.onComputer(w.alice, w.aliceConv)
	for _, tool := range []string{"list_docs", "list_boards", "list_apps", "list_members"} {
		_, err := w.callAs(node, tool, map[string]any{"space_id": w.bobPrivate})
		wantNotFound(t, tool, err)
	}

	w.setOffline(w.shared, false)
	carol := w.onComputer(w.carol, w.conversation(w.two, w.carol))
	carol.Workspace = w.two
	_, err := w.callAs(carol, "list_docs", map[string]any{"space_id": w.shared})
	wantNotFound(t, "list_docs in another workspace", err)

	bob := w.onComputer(w.bob, w.bobConv)
	_, err = w.callAs(bob, "list_docs", map[string]any{"space_id": w.shared})
	wantKeptOff(t, "a member of the space", err)
	_, err = w.callAs(bob, "list_docs", map[string]any{"space_id": w.alicePrivate})
	wantNotFound(t, "list_docs in alice's private space", err)
}

func TestAPrivateSpaceStaysReadableOnAComputer(t *testing.T) {
	w := newWorld(t)
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": "mine.md", "content": "private"})
	node := w.onComputer(w.alice, w.aliceConv)
	out, err := w.callAs(node, "read_doc", map[string]any{"space_id": w.alicePrivate, "path": "mine.md"})
	requireNoError(t, "read_doc", err)
	if !bytes.Contains(out, []byte("private")) {
		t.Fatalf("read_doc = %s", out)
	}
}

func TestASkillOfASpaceKeptOffDevicesIsNotOfferedToAComputer(t *testing.T) {
	w := newWorld(t)
	w.skill("space", w.alice, w.one, w.shared, "team-way")
	node := w.onComputer(w.alice, w.aliceConv)
	server := w.caller(w.alice, w.aliceConv)
	for _, who := range []Caller{server, node} {
		out, err := w.callAs(who, "list_skills", map[string]any{})
		requireNoError(t, "list_skills", err)
		if !bytes.Contains(out, []byte("team-way")) {
			t.Fatalf("list_skills with offline downloads on = %s", out)
		}
	}
	w.setOffline(w.shared, false)
	out, err := w.callAs(server, "list_skills", map[string]any{})
	requireNoError(t, "list_skills off the computer", err)
	if !bytes.Contains(out, []byte("team-way")) {
		t.Fatalf("list_skills off the computer = %s", out)
	}
	out, err = w.callAs(node, "list_skills", map[string]any{})
	requireNoError(t, "list_skills on the computer", err)
	if bytes.Contains(out, []byte("team-way")) {
		t.Fatalf("list_skills on the computer = %s", out)
	}
	_, err = w.callAs(node, "read_skill", map[string]any{"name": "team-way"})
	if err == nil {
		t.Fatal("read_skill on the computer read a skill of a space kept off devices")
	}
}
