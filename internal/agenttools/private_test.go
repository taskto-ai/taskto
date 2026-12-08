package agenttools

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprivate"
	"taskto.ai/taskto/internal/knowledge"
)

func (w *world) markPrivate(space int64, path string, folder bool) {
	w.t.Helper()
	w.exec(`INSERT INTO agent_private_paths (space_id, generation, path, is_folder)
		SELECT id, generation, ?, ? FROM spaces WHERE id = ?`, path, folder, space)
}

func (w *world) pngBytes() []byte {
	w.t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		w.t.Fatal(err)
	}
	return buf.Bytes()
}

func (w *world) privateFixture() {
	w.t.Helper()
	for name, text := range map[string]string{
		"open.md": "kumquat open", "memo.md": "kumquat memo", "pay/salaries.md": "kumquat salaries", "pay/deep/more.md": "kumquat more",
		"payroll.md": "kumquat payroll", "movable.md": "kumquat movable",
	} {
		w.seed(w.shared, w.one, name, []byte(text))
	}
	for _, name := range []string{"pay/photo.png", "photo.png"} {
		if _, err := w.kb.PutFile(context.Background(), w.space(w.shared, w.one), name, bytes.NewReader(w.pngBytes()), "",
			knowledge.Author{Name: "Alice", Email: "alice@example.com"}, ""); err != nil {
			w.t.Fatal(err)
		}
	}
	w.markPrivate(w.shared, "memo.md", false)
	w.markPrivate(w.shared, "photo.png", false)
	w.markPrivate(w.shared, "pay", true)
}

func (w *world) notFound(tool string, args map[string]any, path string) {
	w.t.Helper()
	args["space_id"] = w.shared
	out := w.status(http.StatusNotFound, w.aliceConv, tool, args)
	if out["error"] != "not found: "+path {
		w.t.Errorf("%s on %s answers %v", tool, path, out)
	}
}

func (w *world) notFoundLikeMissing(tool string, args map[string]any, path string) {
	w.t.Helper()
	w.notFound(tool, args, path)
	gone := "missing/" + path
	args2 := map[string]any{}
	for k, v := range args {
		if v == path {
			v = gone
		}
		args2[k] = v
	}
	missing := w.status(http.StatusNotFound, w.aliceConv, tool, args2)
	if missing["error"] != "not found: "+gone {
		w.t.Errorf("%s on a missing path answers %v: the private answer must be the same", tool, missing)
	}
}

func (w *world) sameAsMissingHistory(path string) {
	w.t.Helper()
	hidden := w.ok(w.aliceConv, "doc_history", map[string]any{"space_id": w.shared, "path": path})
	missing := w.ok(w.aliceConv, "doc_history", map[string]any{"space_id": w.shared, "path": "missing/" + path})
	if got, ok := hidden["commits"].([]any); !ok || len(got) != 0 || len(hidden) != len(missing) {
		w.t.Errorf("doc_history on %s answers %v, but on a missing path %v", path, hidden, missing)
	}
}

func (w *world) stillThere(path string) {
	w.t.Helper()
	if _, err := w.kb.Read(context.Background(), w.space(w.shared, w.one), path, ""); err != nil {
		w.t.Fatalf("%s: %v", path, err)
	}
}

func TestEveryDocToolAnswersAPrivatePathAsNotFound(t *testing.T) {
	w := newWorld(t)
	w.privateFixture()
	for _, path := range []string{"memo.md", "pay/salaries.md", "pay/deep/more.md", "pay/new.md", "photo.png", "pay/photo.png"} {
		w.notFoundLikeMissing("read_doc", map[string]any{"path": path}, path)
		w.sameAsMissingHistory(path)
		if strings.HasSuffix(path, ".md") {
			w.notFound("write_doc", map[string]any{"path": path, "content": "x"}, path)
		}
		w.notFoundLikeMissing("delete_doc", map[string]any{"path": path}, path)
		w.notFoundLikeMissing("move_doc", map[string]any{"from": path, "to": "elsewhere.md"}, path)
		w.notFound("move_doc", map[string]any{"from": "movable.md", "to": path}, path)
	}
	for _, path := range []string{"memo.md", "pay/salaries.md", "pay/deep/more.md", "photo.png"} {
		w.stillThere(path)
	}
	w.stillThere("movable.md")
	if _, err := w.kb.Read(context.Background(), w.space(w.shared, w.one), "elsewhere.md", ""); err == nil {
		t.Fatal("a private file was moved")
	}
	if out := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.shared, "path": "payroll.md"}); out["content"] != "kumquat payroll" {
		t.Fatalf("a file that only starts with a private folder's name: %v", out)
	}
	if out := w.ok(w.aliceConv, "read_doc", map[string]any{"space_id": w.shared, "path": "open.md"}); out["content"] != "kumquat open" {
		t.Fatalf("an open file: %v", out)
	}
	w.ok(w.aliceConv, "doc_history", map[string]any{"space_id": w.shared, "path": "open.md"})
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.shared, "path": "fresh.md", "content": "new"})
}

func TestListDocsLeavesPrivatePathsOutAndKeepsItsPages(t *testing.T) {
	w := newWorld(t)
	w.privateFixture()
	listed := func(args map[string]any) []string {
		t.Helper()
		args["space_id"] = w.shared
		out := w.ok(w.aliceConv, "list_docs", args)
		var paths []string
		for _, d := range out["docs"].([]any) {
			paths = append(paths, d.(map[string]any)["path"].(string))
		}
		return paths
	}
	want := []string{"movable.md", "open.md", "payroll.md"}
	if got := listed(map[string]any{}); !slices.Equal(got, want) {
		t.Fatalf("list_docs = %v, want %v", got, want)
	}
	var got []string
	after := ""
	for range 10 {
		args := map[string]any{"limit": 1}
		if after != "" {
			args["after"] = after
		}
		args["space_id"] = w.shared
		out := w.ok(w.aliceConv, "list_docs", args)
		for _, d := range out["docs"].([]any) {
			got = append(got, d.(map[string]any)["path"].(string))
		}
		next, _ := out["next"].(string)
		if next == "" {
			break
		}
		if len(out["docs"].([]any)) != 1 {
			t.Fatalf("a page of 1 holds %v: hidden paths must not take its places", out["docs"])
		}
		after = next
	}
	if !slices.Equal(got, want) {
		t.Fatalf("pages of 1 = %v, want %v", got, want)
	}
	w.notFound("list_docs", map[string]any{"folder": "pay"}, "pay")
	w.notFound("list_docs", map[string]any{"folder": "pay/deep"}, "pay/deep")
	w.notFound("list_docs", map[string]any{"folder": "memo.md"}, "memo.md")
}

func TestSearchDocsLeavesPrivatePathsOut(t *testing.T) {
	w := newWorld(t)
	w.privateFixture()
	out := w.ok(w.aliceConv, "search_docs", map[string]any{"query": "kumquat", "space_id": w.shared})
	var got []string
	for _, r := range out["results"].([]any) {
		got = append(got, r.(map[string]any)["path"].(string))
	}
	slices.Sort(got)
	if want := []string{"movable.md", "open.md", "payroll.md"}; !slices.Equal(got, want) {
		t.Fatalf("search_docs finds %v, want %v", got, want)
	}
}

func TestAPrivateMarkFollowsAMoveMadeByATool(t *testing.T) {
	w := newWorld(t)
	w.kb.SetPathMarks(agentprivate.New(w.db, access.New(w.db, nil)))
	w.seed(w.shared, w.one, "plain.md", []byte("plain"))
	w.seed(w.shared, w.one, "Docs/pay.md", []byte("pay"))
	w.markPrivate(w.shared, "Docs", true)
	w.markPrivate(w.shared, "plain.md", false)
	sp := w.space(w.shared, w.one)
	by := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	if _, err := w.kb.Move(context.Background(), sp, "plain.md", "moved.md", "", by, ""); err != nil {
		t.Fatal(err)
	}
	w.notFound("read_doc", map[string]any{"path": "moved.md"}, "moved.md")
	if _, err := w.kb.Move(context.Background(), sp, "Docs", "Renamed", "", by, ""); err != nil {
		t.Fatal(err)
	}
	w.notFound("read_doc", map[string]any{"path": "Renamed/pay.md"}, "Renamed/pay.md")
	w.notFound("list_docs", map[string]any{"folder": "Renamed"}, "Renamed")
	if out := w.ok(w.aliceConv, "list_docs", map[string]any{"space_id": w.shared}); len(out["docs"].([]any)) != 0 {
		t.Fatalf("a renamed private folder is listed: %v", out)
	}
	if hidden, err := agentprivate.Hidden(context.Background(), w.db, sp, "Docs/pay.md"); err != nil || hidden {
		t.Fatalf("the old path of a moved folder is still private: %v, %v", hidden, err)
	}
}

func TestAPrivatePathAnswersLikeAMissingOneWhateverTheArguments(t *testing.T) {
	w := newWorld(t)
	w.privateFixture()
	sp := w.space(w.shared, w.one)
	h, err := w.kb.History(context.Background(), sp, "memo.md", "", 5)
	if err != nil || len(h.Commits) == 0 {
		t.Fatalf("fixture: %v %v", h, err)
	}
	real := h.Commits[0].Commit
	bogus := strings.Repeat("b", 40)
	base := strings.Repeat("a", 40)
	pairs := [][2]string{
		{"memo.md", "ghost.md"}, {"pay/salaries.md", "nowhere/salaries.md"}, {"pay/deep/more.md", "nowhere/deep/more.md"},
		{"photo.png", "ghost.png"}, {"pay/photo.png", "nowhere/photo.png"},
	}
	type tc struct {
		tool string
		args func(path string) map[string]any
		md   bool
	}
	cases := []tc{}
	for _, at := range []string{"", real, bogus, "zz"} {
		cases = append(cases, tc{"read_doc", func(p string) map[string]any { return map[string]any{"path": p, "at": at} }, false})
	}
	for _, before := range []string{"", real, bogus, "zz"} {
		cases = append(cases, tc{"doc_history", func(p string) map[string]any { return map[string]any{"path": p, "before": before} }, false})
	}
	for _, commit := range []string{"", real, bogus, "zz"} {
		for _, b := range []string{"", base, "zz"} {
			cases = append(cases, tc{"restore_doc", func(p string) map[string]any {
				return map[string]any{"path": p, "commit": commit, "base_version": b}
			}, false})
		}
	}
	for _, b := range []string{base, "zz"} {
		cases = append(cases, tc{"write_doc", func(p string) map[string]any {
			return map[string]any{"path": p, "content": "x", "base_version": b}
		}, true})
	}
	for _, b := range []string{"", base, "zz"} {
		cases = append(cases,
			tc{"delete_doc", func(p string) map[string]any { return map[string]any{"path": p, "base_version": b} }, false},
			tc{"move_doc", func(p string) map[string]any {
				return map[string]any{"from": p, "to": "elsewhere" + p[strings.LastIndex(p, "."):], "base_version": b}
			}, false})
	}
	cases = append(cases, tc{"move_doc", func(p string) map[string]any {
		return map[string]any{"from": "movable.md", "to": p, "base_version": "zz"}
	}, true})
	cases = append(cases, tc{"move_doc", func(p string) map[string]any {
		return map[string]any{"from": "ghost-source.md", "to": p}
	}, true})
	answer := func(c tc, path string, other string) string {
		args := c.args(path)
		args["space_id"] = w.shared
		code, out := w.call(w.aliceConv, c.tool, args)
		return strings.ReplaceAll(fmt.Sprint(code, out), path, "<path>")
	}
	for _, c := range cases {
		for _, pair := range pairs {
			if c.md && !strings.HasSuffix(pair[0], ".md") {
				continue
			}
			hidden := answer(c, pair[0], pair[1])
			missing := answer(c, pair[1], pair[0])
			if hidden != missing {
				t.Errorf("%s %v on a private path answers %q, but on a missing one %q", c.tool, c.args(pair[0]), hidden, missing)
			}
		}
	}
}

func (w *world) historyWalk(args map[string]any) (messages []string, nexts []string) {
	w.t.Helper()
	args["space_id"] = w.shared
	args["limit"] = 1
	for range 200 {
		out := w.ok(w.aliceConv, "doc_history", args)
		commits := out["commits"].([]any)
		for _, c := range commits {
			messages = append(messages, c.(map[string]any)["message"].(string))
		}
		next, _ := out["next"].(string)
		if next == "" {
			return messages, nexts
		}
		if len(commits) != 1 {
			w.t.Fatalf("a page of 1 holds %d commits: a dropped commit must not take a place", len(commits))
		}
		nexts = append(nexts, next)
		args["before"] = next
	}
	w.t.Fatal("the history never ends")
	return nil, nil
}

func TestDocHistoryOfTheWholeSpaceLeavesOutCommitsThatTouchPrivatePaths(t *testing.T) {
	w := newWorld(t)
	w.kb.SetPathMarks(agentprivate.New(w.db, access.New(w.db, nil)))
	w.privateFixture()
	w.seed(w.shared, w.one, "plain.md", []byte("plain"))
	sp := w.space(w.shared, w.one)
	by := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	created, err := w.kb.History(context.Background(), sp, "plain.md", "", 1)
	if err != nil || len(created.Commits) != 1 {
		t.Fatalf("fixture: %v %v", created, err)
	}
	if _, err := w.kb.Move(context.Background(), sp, "plain.md", "pay/plain.md", "", by, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.kb.Move(context.Background(), sp, "movable.md", "pay/movable.md", "", by, "Moved by hand"); err != nil {
		t.Fatal(err)
	}
	w.seed(w.shared, w.one, "after.md", []byte("after"))

	messages, nexts := w.historyWalk(map[string]any{})
	for _, m := range messages {
		if strings.Contains(m, "memo") || strings.Contains(m, "pay/") || strings.Contains(m, "photo") || strings.Contains(m, "plain.md") || strings.Contains(m, "Moved") {
			t.Errorf("the history names a private path: %q", m)
		}
	}
	want := []string{"Create after.md", "Create open.md", "Create payroll.md"}
	if got := slices.Sorted(slices.Values(messages)); !slices.Equal(got, want) || messages[0] != "Create after.md" {
		t.Fatalf("history = %q, want %q", messages, want)
	}
	if len(nexts) != len(want)-1 {
		t.Fatalf("cursors = %v", nexts)
	}
	for _, n := range nexts {
		c, err := w.kb.History(context.Background(), sp, "", "", 200)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, commit := range c.Commits {
			if commit.Commit == n {
				found = !strings.Contains(commit.Message, "pay/") && !strings.Contains(commit.Message, "memo")
			}
		}
		if !found {
			t.Errorf("cursor %s is not a commit that is shown", n)
		}
	}
	messages, _ = w.historyWalk(map[string]any{"path": "open.md"})
	if !slices.Equal(messages, []string{"Create open.md"}) {
		t.Fatalf("history of a visible file = %q", messages)
	}
}

func TestAFileMovedIntoAPrivateFolderIsHiddenAtItsOldNameToo(t *testing.T) {
	w := newWorld(t)
	w.kb.SetPathMarks(agentprivate.New(w.db, access.New(w.db, nil)))
	w.privateFixture()
	w.seed(w.shared, w.one, "plain.md", []byte("plain"))
	sp := w.space(w.shared, w.one)
	created, err := w.kb.History(context.Background(), sp, "plain.md", "", 1)
	if err != nil || len(created.Commits) != 1 {
		t.Fatalf("fixture: %v %v", created, err)
	}
	old := created.Commits[0].Commit
	by := knowledge.Author{Name: "Alice", Email: "alice@example.com"}
	if _, err := w.kb.Move(context.Background(), sp, "plain.md", "pay/plain.md", "", by, ""); err != nil {
		t.Fatal(err)
	}
	w.notFound("read_doc", map[string]any{"path": "plain.md"}, "plain.md")
	w.notFound("read_doc", map[string]any{"path": "plain.md", "at": old}, "plain.md")
	w.notFound("restore_doc", map[string]any{"path": "plain.md", "commit": old}, "plain.md")
	w.sameAsMissingHistory("plain.md")
	if _, err := w.kb.Read(context.Background(), sp, "pay/plain.md", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := w.kb.Move(context.Background(), sp, "memo.md", "memo-renamed.md", "", by, ""); err != nil {
		t.Fatal(err)
	}
	if hidden, err := agentprivate.Hidden(context.Background(), w.db, sp, "memo.md"); err != nil || hidden {
		t.Fatalf("the old name of a private file that is renamed stays marked: %v %v", hidden, err)
	}
	if hidden, err := agentprivate.Hidden(context.Background(), w.db, sp, "memo-renamed.md"); err != nil || !hidden {
		t.Fatalf("a renamed private file is no longer private: %v %v", hidden, err)
	}
}

func TestListDocsPagesWalkPastAHugePrivateFolder(t *testing.T) {
	w := newWorld(t)
	for i := range 65 {
		w.seed(w.shared, w.one, fmt.Sprintf("big/f%03d.md", i), []byte("secret"))
	}
	for _, name := range []string{"z1.md", "z2.md", "z3.md"} {
		w.seed(w.shared, w.one, name, []byte("open"))
	}
	w.markPrivate(w.shared, "big", true)
	var got []string
	after := ""
	for range 20 {
		args := map[string]any{"space_id": w.shared, "limit": 1}
		if after != "" {
			args["after"] = after
		}
		out := w.ok(w.aliceConv, "list_docs", args)
		for _, d := range out["docs"].([]any) {
			got = append(got, d.(map[string]any)["path"].(string))
		}
		next, _ := out["next"].(string)
		if next != "" && !strings.HasPrefix(next, "z") {
			t.Fatalf("next = %q: a private name is a cursor", next)
		}
		if next == "" {
			break
		}
		after = next
	}
	if want := []string{"z1.md", "z2.md", "z3.md"}; !slices.Equal(got, want) {
		t.Fatalf("pages of 1 = %v, want %v", got, want)
	}
}
