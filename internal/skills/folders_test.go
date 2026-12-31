package skills

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/knowledge"
)

func TestFolderSkillPaths(t *testing.T) {
	const file = ".agents/skills/example/SKILL.md"
	for _, p := range []string{"../" + file, "/" + file, "C:/" + file, "x/../" + file, "x//" + file, "x\\y/" + file, ".git/" + file, ".taskto/" + file, "x/.agents/skills/x/y/SKILL.md", "x/.claude/skills/example/run.sh"} {
		if _, _, ok := folderPath(p); ok {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestFolderSkillTrustIsPersonalExactAndLive(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	sp, err := w.store.spaces.Check(ctx, w.bob, w.team)
	if err != nil {
		t.Fatal(err)
	}
	s := w.store.WithKnowledge(knowledge.New(t.TempDir(), knowledge.Options{}))
	const path = "project/clone/.agents/skills/example/SKILL.md"
	put := func(path, body, base string) string {
		result, err := s.kb.Put(ctx, sp, path, []byte(body), base, knowledge.Author{Name: "A", Email: "a@example.com"}, "")
		if err != nil {
			t.Fatal(err)
		}
		return result.Doc.Version
	}
	base := put(path, "---\ndescription: Make a table\n---\nUse the table.", "")
	put("project/.claude/skills/another/SKILL.md", "Do something.", "")
	put("project/.agents/skills/random/run.sh", "Do nothing.", "")
	list, err := s.scanFolder(ctx, sp, w.bob, "")
	if err != nil || len(list) != 2 || list[0].Enabled || list[1].Enabled {
		t.Fatalf("scan %v %v", list, err)
	}
	if _, err := s.scanFolder(ctx, sp, w.bob, "project/.."); err == nil {
		t.Fatal("traversal")
	}
	if _, err := s.scanFolder(ctx, sp, w.dave, ""); err == nil {
		t.Fatal("outsider")
	}
	other, sk := list[0], list[1]
	if sk.Description != "Make a table" || sk.Folder != "project/clone" {
		t.Fatal(sk)
	}
	chat := w.scalar("INSERT INTO conversations(workspace_id,owner_id,agent_id) VALUES(?,?,8) RETURNING id", w.ws, w.bob)
	another := w.scalar("INSERT INTO conversations(workspace_id,owner_id,agent_id) VALUES(?,?,9) RETURNING id", w.ws, w.bob)
	bind := folderChoice{Path: path, Digest: sk.Digest, Conversation: chat}
	if s.choose(ctx, sp, w.bob, bind) == nil {
		t.Fatal("bound without trust")
	}
	trust := func(sk FolderSkill, on bool) {
		t.Helper()
		if err := s.choose(ctx, sp, w.bob, folderChoice{Path: sk.Origin, Digest: sk.Digest, Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	noted := func(action string, want int64) {
		t.Helper()
		if n := w.scalar(`SELECT count(*) FROM audit_events WHERE action = ? AND actor_id = ? AND workspace_id = ? AND details = '{}'`, action, w.bob, w.ws); n != want {
			t.Fatalf("%d events %s, want %d", n, action, want)
		}
	}
	trust(other, true)
	trust(other, false)
	trust(other, false)
	noted("folder_skill_withdrawn", 1)
	trust(other, true)
	trust(sk, true)
	noted("folder_skill_allowed", 3)
	if s.choose(ctx, sp, w.carol, bind) == nil {
		t.Fatal("bound another person's chat")
	}
	if err := s.choose(ctx, sp, w.bob, bind); err != nil {
		t.Fatal(err)
	}
	if w.scalar("SELECT owner_only_content FROM conversations WHERE id = ?", chat) != 1 || w.scalar("SELECT owner_only_content FROM conversations WHERE id = ?", another) != 0 {
		t.Fatal("only the bound chat is for its owner alone")
	}
	if s.choose(ctx, sp, w.bob, bind) == nil {
		t.Fatal("changed binding")
	}
	w.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", another, w.carol)
	shared := bind
	shared.Conversation = another
	if s.choose(ctx, sp, w.bob, shared) == nil {
		t.Fatal("shared chat")
	}
	for _, pair := range [][2]int64{{w.bob, 0}, {w.carol, chat}, {w.bob, another}} {
		if got := s.Index(ctx, w.ws, pair[0], pair[1]); got != "" {
			t.Fatalf("leak %v %s", pair, got)
		}
	}
	check := func(want bool) {
		t.Helper()
		all, err := s.ForConversation(ctx, w.ws, w.bob, chat)
		if err != nil || len(all) > 1 || want != (len(all) == 1) || want && (all[0].Name != "example" || all[0].ID >= 0 || !strings.Contains(all[0].Body, "Use the table")) {
			t.Fatalf("skills %v, %v", all, err)
		}
	}
	check(true)
	trust(sk, false)
	check(false)
	trust(sk, true)
	w.exec("INSERT INTO agent_private_paths(space_id,generation,path,is_folder) VALUES(?,?,'project',1)", sp.ID, sp.Generation)
	check(false)
	if list, err := s.scanFolder(ctx, sp, w.bob, ""); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	w.exec("DELETE FROM agent_private_paths")
	check(true)
	changed := put(path, "Different instructions", base)
	check(false)
	on := true
	if s.choose(ctx, sp, w.bob, folderChoice{Path: path, Digest: sk.Digest, Enabled: &on}) == nil {
		t.Fatal("approved stale preview")
	}
	put(path, sk.Body, changed)
	check(true)
	w.exec("DELETE FROM space_members WHERE space_id=? AND user_id=?", sp.ID, w.bob)
	check(false)
	w.join(sp.ID, w.bob, "viewer")
	check(false)
}

func TestFolderApprovalsRevokeWithoutTheSource(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	sp, err := w.store.spaces.Check(ctx, w.bob, w.team)
	if err != nil {
		t.Fatal(err)
	}
	s := w.store.WithKnowledge(knowledge.New(t.TempDir(), knowledge.Options{}))
	put := func(path string) FolderSkill {
		t.Helper()
		if _, err := s.kb.Put(ctx, sp, path, []byte("Use it."), "", knowledge.Author{Name: "A", Email: "a@example.com"}, ""); err != nil {
			t.Fatal(err)
		}
		sk, err := s.source(ctx, sp, path)
		if err != nil {
			t.Fatal(err)
		}
		return sk
	}
	approve := func(sk FolderSkill) {
		t.Helper()
		on := true
		if err := s.choose(ctx, sp, w.bob, folderChoice{Path: sk.Origin, Digest: sk.Digest, Enabled: &on}); err != nil {
			t.Fatal(err)
		}
	}
	count := func(user int64) int64 {
		return w.scalar("SELECT count(*) FROM folder_skills WHERE user_id=?", user)
	}
	hidden := put("a/.agents/skills/hidden/SKILL.md")
	gone := put("b/.agents/skills/gone/SKILL.md")
	approve(hidden)
	approve(gone)

	w.exec("INSERT INTO agent_private_paths(space_id,generation,path,is_folder) VALUES(?,?,'a',1)", sp.ID, sp.Generation)
	list, err := s.scanFolder(ctx, sp, w.bob, "")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	approvals, err := s.Approvals(ctx, w.ws, w.bob)
	if err != nil || len(approvals) != 2 {
		t.Fatalf("approvals %v %v", approvals, err)
	}
	off := false
	if err := s.choose(ctx, sp, w.bob, folderChoice{Path: hidden.Origin, Digest: hidden.Digest, Enabled: &off}); err != nil {
		t.Fatalf("disable while hidden: %v", err)
	}
	if count(w.bob) != 1 {
		t.Fatal("hidden approval kept")
	}

	doc, err := s.kb.Read(ctx, sp, gone.Origin, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.kb.Delete(ctx, sp, gone.Origin, doc.Version, knowledge.Author{Name: "A", Email: "a@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	if list, err := s.scanFolder(ctx, sp, w.bob, ""); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	approvals, err = s.Approvals(ctx, w.ws, w.bob)
	if err != nil || len(approvals) != 1 || approvals[0].Path != gone.Origin {
		t.Fatalf("approvals %v %v", approvals, err)
	}
	other, err := s.Approvals(ctx, w.ws, w.carol)
	if err != nil || len(other) != 0 {
		t.Fatalf("another person's approvals %v %v", other, err)
	}
	if err := s.Revoke(ctx, w.ws, w.carol, approvals[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user revoke: %v", err)
	}
	if err := s.Revoke(ctx, w.other, w.bob, approvals[0].ID); err == nil {
		t.Fatal("revoked through another workspace")
	}
	if count(w.bob) != 1 {
		t.Fatal("approval lost to a refused revoke")
	}
	if err := s.Revoke(ctx, w.ws, w.bob, approvals[0].ID); err != nil {
		t.Fatal(err)
	}
	if count(w.bob) != 0 {
		t.Fatal("approval kept")
	}
	if err := s.Revoke(ctx, w.ws, w.bob, approvals[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
}

func TestStaleFolderApprovalsStopCountingOnceRevoked(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	sp, err := w.store.spaces.Check(ctx, w.bob, w.team)
	if err != nil {
		t.Fatal(err)
	}
	s := w.store.WithKnowledge(knowledge.New(t.TempDir(), knowledge.Options{}))
	for i := range MaxPerOwner {
		w.exec("INSERT INTO folder_skills(workspace_id,user_id,space_id,generation,folder,path,digest,name) VALUES(?,?,?,?,?,?,'d',?)",
			w.ws, w.bob, sp.ID, sp.Generation, fmt.Sprintf("old%d", i), fmt.Sprintf("old%d/.agents/skills/x/SKILL.md", i), "x")
	}
	const path = "new/.agents/skills/fresh/SKILL.md"
	if _, err := s.kb.Put(ctx, sp, path, []byte("Fresh."), "", knowledge.Author{Name: "A", Email: "a@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	fresh, err := s.source(ctx, sp, path)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	choice := folderChoice{Path: path, Digest: fresh.Digest, Enabled: &on}
	if err := s.choose(ctx, sp, w.bob, choice); err == nil {
		t.Fatal("went over the limit")
	}
	approvals, err := s.Approvals(ctx, w.ws, w.bob)
	if err != nil || len(approvals) != MaxPerOwner {
		t.Fatal(len(approvals), err)
	}
	if err := s.Revoke(ctx, w.ws, w.bob, approvals[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.choose(ctx, sp, w.bob, choice); err != nil {
		t.Fatalf("a revoked approval still counts: %v", err)
	}
}

func TestSelectedSkillsKeepOnlyCurrentFolderPinsAheadOfOrdinarySkills(t *testing.T) {
	w := newWorld(t)
	ctx := t.Context()
	s := w.store.WithKnowledge(knowledge.New(t.TempDir(), knowledge.Options{}))
	sp, err := s.spaces.Check(ctx, w.bob, w.team)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := w.create(w.owner(ScopeUser, w.bob, 0), w.bob, "quote")
	w.create(w.owner(ScopeWorkspace, 0, 0), w.ann, "omitted")
	chat := w.scalar("INSERT INTO conversations(workspace_id,owner_id,agent_id) VALUES(?,?,8) RETURNING id", w.ws, w.bob)
	ids := []int64{}
	s.SetConversationSelection(func(context.Context, int64, int64, int64) ([]int64, bool, error) { return ids, true, nil })
	check := func(want Scope) {
		t.Helper()
		got, err := s.ForConversation(ctx, w.ws, w.bob, chat)
		if err != nil || want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0].Name != "quote" || got[0].Scope != want) {
			t.Fatalf("want %q, got %+v, %v", want, got, err)
		}
	}
	check("")
	const path = "folder/.agents/skills/quote/SKILL.md"
	if _, err := s.kb.Put(ctx, sp, path, []byte("Pinned."), "", knowledge.Author{Name: "A", Email: "a@example.com"}, ""); err != nil {
		t.Fatal(err)
	}
	source, err := s.source(ctx, sp, path)
	if err != nil {
		t.Fatal(err)
	}
	on := true
	trust := folderChoice{Path: path, Digest: source.Digest, Enabled: &on}
	if err := s.choose(ctx, sp, w.bob, trust); err != nil {
		t.Fatal(err)
	}
	if err := s.choose(ctx, sp, w.bob, folderChoice{Path: path, Digest: source.Digest, Conversation: chat}); err != nil {
		t.Fatal(err)
	}
	check(ScopeFolder)
	ids = []int64{ordinary.ID}
	check(ScopeFolder)
	on = false
	if err := s.choose(ctx, sp, w.bob, trust); err != nil {
		t.Fatal(err)
	}
	check(ScopeUser)
	s.SetConversationSelection(func(context.Context, int64, int64, int64) ([]int64, bool, error) {
		return nil, false, errors.New("lookup failed")
	})
	if got, err := s.ForConversation(ctx, w.ws, w.bob, chat); err == nil || len(got) != 0 {
		t.Fatalf("lookup failure leaked %v: %v", got, err)
	}
}
