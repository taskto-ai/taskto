package skills

import (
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
	trust(other, true)
	trust(sk, true)
	if s.choose(ctx, sp, w.carol, bind) == nil {
		t.Fatal("bound another person's chat")
	}
	if err := s.choose(ctx, sp, w.bob, bind); err != nil {
		t.Fatal(err)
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
