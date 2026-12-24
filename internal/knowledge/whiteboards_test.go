package knowledge

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestTheWhiteboardsThatNameAnImageAreFoundInAllOfHistory(t *testing.T) {
	store, _ := newStore(t, Options{})
	sp := writable(1)
	ids := []string{strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("c", 32)}
	board := func(images ...string) []byte {
		var elements []string
		for i, id := range images {
			elements = append(elements, fmt.Sprintf(`{"id":"e%d","type":"image","x":0,"y":0,"width":9,"height":9,"index":"a%d","fileId":%q}`, i, i+1, id))
		}
		return []byte(`{"type":"excalidraw","version":2,"source":"taskto","elements":[` + strings.Join(elements, ",") + `],"appState":{},"files":{}}`)
	}
	put := func(name string, content []byte, base string) string {
		t.Helper()
		res, err := store.Put(ctx, sp, name, content, base, alice, "save")
		if err != nil {
			t.Fatal(err)
		}
		return res.Doc.Version
	}
	if found, err := store.WhiteboardsNaming(ctx, sp, ids); err != nil || len(found) != 0 {
		t.Fatalf("a space with no documents: %v, %v", found, err)
	}
	first := put("deep/a.whiteboard.json", board(ids[0]), "")
	put("deep/a.whiteboard.json", board(), first)
	put("b.whiteboard.json", board(ids[0], ids[1]), "")
	put("note.md", []byte(ids[2]), "")
	last := ""
	for i := range commitsAtOnce {
		last = put("other.md", fmt.Appendf(nil, "%d", i), last)
	}
	found, err := store.WhiteboardsNaming(ctx, sp, ids)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found[ids[0]])
	if want := []string{"b.whiteboard.json", "deep/a.whiteboard.json"}; !slices.Equal(found[ids[0]], want) {
		t.Errorf("the first is named by %v, want %v", found[ids[0]], want)
	}
	if !slices.Equal(found[ids[1]], []string{"b.whiteboard.json"}) || len(found[ids[2]]) != 0 {
		t.Errorf("the others by %v and %v", found[ids[1]], found[ids[2]])
	}
}
