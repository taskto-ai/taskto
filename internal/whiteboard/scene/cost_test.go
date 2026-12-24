package scene

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/whiteboard/shapes"
)

func shared[T any](t *testing.T, name string) []T {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var cases []T
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatalf("%d cases, %v", len(cases), err)
	}
	return cases
}

func TestTheLinksThatAreKeptAreThoseTheWebAppKeeps(t *testing.T) {
	for _, c := range shared[struct {
		Link string
		Kept bool
	}](t, "links.json") {
		if SafeLink(c.Link) != c.Kept {
			t.Errorf("%.80q kept = %v", c.Link, !c.Kept)
		}
	}
}

func TestAFillThatWouldFreezeABrowserIsRefused(t *testing.T) {
	type sample struct {
		Name    string
		Drawn   bool
		Element map[string]any
	}
	for _, c := range shared[sample](t, "fills.json") {
		e := c.Element
		e["id"], e["index"] = "a", "a1"
		if scribble, ok := e["scribble"].([]any); ok {
			delete(e, "scribble")
			n, size := int(scribble[0].(float64)), int(scribble[1].(float64))
			points := make([][2]int, n)
			for i := range points[1:] {
				points[i+1] = [2]int{(i * 7919) % size, (i * 104729) % size}
			}
			e["points"] = points
		}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		want := 413
		if c.Drawn {
			want = 0
		}
		if _, _, err := Apply(Scene{}, []Op{add(raw)}); status(err) != want {
			t.Errorf("%s = %v", c.Name, err)
		}
	}
}

func TestTheFillsOfABoardAreLimitedTogether(t *testing.T) {
	large := func(id string) Op {
		return add(json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"rectangle","index":"a1","x":0,"y":0,"width":20000,"height":20000,"backgroundColor":"red","fillStyle":"hachure","strokeWidth":1}`, id)))
	}
	var ops []Op
	for i := range 4 {
		ops = append(ops, large(fmt.Sprintf("e%d", i)))
	}
	s := apply(t, Scene{}, ops...)
	if _, _, err := Apply(s, []Op{large("one-more"), large("another")}); status(err) != 413 {
		t.Fatalf("six large patterns = %v", err)
	}
	many := make([]Op, MaxOps)
	for i := range many {
		many[i] = add(json.RawMessage(fmt.Sprintf(`{"id":"n%d","type":"rectangle","index":"a1","x":0,"y":0,"width":300,"height":200,"backgroundColor":"red","fillStyle":"cross-hatch","strokeWidth":1}`, i)))
	}
	full := Scene{}
	for round := range MaxElements / MaxOps {
		for i := range many {
			many[i].Element = json.RawMessage(strings.Replace(string(many[i].Element), `"id":"`, fmt.Sprintf(`"id":"%d`, round), 1))
		}
		full = apply(t, full, many...)
	}
	if len(full.Elements) != MaxElements {
		t.Fatalf("a full board of ordinary patterns has %d elements", len(full.Elements))
	}
}

func TestTheOperationsKeptAreTheCheckedOnes(t *testing.T) {
	_, kept, err := Apply(Scene{}, []Op{
		add(element("a", `,"customData":{"secret":"x"},"lastCommittedPoint":[1,2],"isDeleted":false,"link":"https://example.com/?a=1&b=<2>"`)),
		set("a", `{"x":5}`),
		{Op: "delete", ID: "gone"},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Marshal(kept)
	if err != nil {
		t.Fatal(err)
	}
	for _, unwanted := range []string{"customData", "secret", "lastCommittedPoint", "isDeleted", `\u003c`} {
		if strings.Contains(string(raw), unwanted) {
			t.Errorf("%s is in what is logged and sent: %s", unwanted, raw)
		}
	}
	if len(kept) != 3 || string(kept[1].Set["x"]) != "5" || kept[2].ID != "gone" {
		t.Errorf("the operations kept: %s", raw)
	}
}

func TestASceneOfAnotherVersionOpensWithoutWhatIsNotKnown(t *testing.T) {
	doc := `{"type":"excalidraw","version":2,"source":"https://example.com","prevTextMode":"parsed","elements":[
		{"id":"l","type":"line","x":0,"y":0,"width":9,"height":9,"points":[[0,0],[9,9]],"polygon":true,"strokeSharpness":"sharp",
			"startBinding":{"elementId":"b","focus":0,"gap":1,"mode":"orbit"},"endBinding":null},
		{"id":"b","type":"rectangle","x":0,"y":0,"width":9,"height":9,"roundness":{"type":3,"kind":"new"},"boundElements":[{"id":"l","type":"arrow","side":"left"}]}],
		"appState":{"viewBackgroundColor":"#fafafa","gridSize":20,"lockedMultiSelections":{},"selectedElementIds":{"b":true}},"files":{}}`
	s, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, unknown := range []string{"prevTextMode", "polygon", "strokeSharpness", "mode", "kind", "side", "lockedMultiSelections", "selectedElementIds"} {
		if strings.Contains(string(out), unknown) {
			t.Errorf("%q is kept", unknown)
		}
	}
	if string(s.View["viewBackgroundColor"]) != `"#fafafa"` || fields(t, s, "l")["startBinding"].(map[string]any)["elementId"] != "b" {
		t.Errorf("what is known is lost: %s", out)
	}
}

func textBoard(kind, text string) shapes.Board {
	return shapes.Board{Version: 1, Shapes: []shapes.Shape{{ID: "a", Type: kind, X: 1, Y: 2, W: 30, H: 40, Color: "blue", Text: text}}}
}

func TestEveryBoardTheFirstFormatAllowedOpensIsKeptAndIsEdited(t *testing.T) {
	fill := func(unit string) string { return strings.Repeat(unit, shapes.MaxText/len(unit)) }
	boards := map[string]shapes.Board{
		"markup":           textBoard("sticky", fill("<&>")),
		"control letters":  textBoard("text", fill("\x01")),
		"line separators":  textBoard("rect", fill("\u2028")),
		"quotes and lines": textBoard("arrow", fill("\"\\\n")),
		"several bytes":    textBoard("text", fill("漢")),
		"four bytes":       textBoard("sticky", fill("🙂")),
		"one line":         textBoard("draw", fill("m")),
	}
	full := shapes.Board{Version: 1}
	for i := range shapes.MaxShapes {
		full.Shapes = append(full.Shapes, shapes.Shape{ID: fmt.Sprintf("%064d", i), Type: "sticky", X: -999999.123, Y: 999999.123, W: 1e6, H: 1e6, Rotation: 33.3, Text: strings.Repeat("\x01", shapes.MaxText/shapes.MaxShapes), Color: "violet"})
	}
	boards["every shape and all the text"] = full

	points := shapes.Board{Version: 1}
	for i := range shapes.MaxShapes - 1 {
		points.Shapes = append(points.Shapes, shapes.Shape{ID: fmt.Sprintf("s%d", i), Type: "ellipse", Text: "<", Color: "blue"})
	}
	far := shapes.Point{999999.123, -999999.123}
	long := shapes.Shape{ID: "d", Type: "draw", Color: "blue", Points: []shapes.Point{far}}
	points.Shapes = append(points.Shapes, long)
	base, err := shapes.Encode(points)
	if err != nil {
		t.Fatal(err)
	}
	last := &points.Shapes[len(points.Shapes)-1]
	last.Points = append(last.Points, make([]shapes.Point, (shapes.MaxFileBytes-len(base))/len(",[0,0]")-100)...)
	for i := range last.Points[1:] {
		last.Points[i+1] = shapes.Point{0, float64(i % 2)}
		if (i+1)%(maxStroke-1) == 0 {
			last.Points[i+1] = far
		}
	}
	boards["the whole file in points"] = points

	for name, old := range boards {
		t.Run(name, func(t *testing.T) {
			doc, err := shapes.Encode(old)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := shapes.Parse(doc); err != nil {
				t.Fatalf("the first format refuses it: %v", err)
			}
			s, err := Parse(doc)
			if err != nil {
				t.Fatalf("it doesn't open: %v", err)
			}
			kept, err := Encode(s)
			if err != nil {
				t.Fatalf("it can't be saved: %v", err)
			}
			if strings.Contains(string(kept), `\u003c`) {
				t.Fatal("a plain sign is written as six bytes")
			}
			if s, err = Parse(kept); err != nil {
				t.Fatalf("it doesn't open again: %v", err)
			}
			heaviest := s.Elements[0]
			for _, e := range s.Elements {
				if len(e.raw) > len(heaviest.raw) {
					heaviest = e
				}
			}
			ops := []Op{set(heaviest.id, `{"x":7}`)}
			if heaviest.words != "" {
				words, err := Marshal(heaviest.words + "!")
				if err != nil {
					t.Fatal(err)
				}
				ops = append(ops, Op{Op: "update", ID: heaviest.id, Set: map[string]json.RawMessage{"text": words, "originalText": words}})
			}
			edited := apply(t, s, ops...)
			if fields(t, edited, heaviest.id)["x"] != float64(7) {
				t.Fatal("the edit is not kept")
			}
			for _, o := range old.Shapes[:1] {
				if o.Text != "" && !strings.Contains(edited.Text(), strings.ToValidUTF8(o.Text, "")) {
					t.Fatalf("%d letters of text are not all there", utf8.RuneCountInString(o.Text))
				}
			}
		})
	}
}

func TestManySmallChangesToOneLargeElementReadItOnce(t *testing.T) {
	points := strings.Repeat(",[1234.567,1234.567]", 11_000)
	s := apply(t, Scene{}, add(json.RawMessage(`{"id":"a","type":"freedraw","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0]`+points+`]}`)))
	timeOf := func(n int) time.Duration {
		ops := make([]Op, n)
		for i := range ops {
			ops[i] = set("a", fmt.Sprintf(`{"x":%d}`, i+1))
		}
		best := time.Hour
		for range 3 {
			start := time.Now()
			out := apply(t, s, ops...)
			best = min(best, time.Since(start))
			if fields(t, out, "a")["x"] != float64(n) {
				t.Fatal("the last change is not the one kept")
			}
		}
		return best
	}
	one, many := timeOf(1), timeOf(MaxOps)
	t.Logf("%d bytes: one change %v, %d changes %v", len(s.Elements[0].raw), one, MaxOps, many)
	if many > 20*one {
		t.Errorf("%d changes took %v, one took %v", MaxOps, many, one)
	}
}

func padded(id string, size int) json.RawMessage {
	head := fmt.Sprintf(`{"height":1,"id":%q,"index":"a1","type":"rectangle","width":1,"x":1.`, id)
	return json.RawMessage(head + strings.Repeat("0", size-len(head)-len(`,"y":0}`)) + `,"y":0}`)
}

func TestABoardAtItsLimitsWithSharedIndexesIsSavedAndOpensAgain(t *testing.T) {
	var small []Op
	for i := range MaxOps {
		small = append(small, add(padded(fmt.Sprintf("e%04d", i), 100)))
	}
	crowd := apply(t, Scene{}, small...)
	full := crowd
	for i := range MaxFileBytes/MaxElementBytes - 1 {
		full = apply(t, full, add(padded(fmt.Sprintf("m%d", i), MaxElementBytes)))
	}
	_, size, err := full.measure()
	if err != nil {
		t.Fatal(err)
	}
	full = apply(t, full, add(padded("z", MaxFileBytes-size-2)))
	if _, size, err = full.measure(); err != nil || size != MaxFileBytes {
		t.Fatalf("%d bytes, %v", size, err)
	}
	for name, s := range map[string]Scene{
		"one element": apply(t, crowd, add(padded("z", MaxElementBytes))),
		"the file":    full,
	} {
		t.Run(name, func(t *testing.T) {
			doc, err := Encode(s)
			if err != nil {
				t.Fatal(err)
			}
			again, err := Parse(doc)
			if err != nil {
				t.Fatalf("it doesn't open again: %v", err)
			}
			if ids(again) != ids(s) {
				t.Fatal("its elements changed places")
			}
			if edited := apply(t, again, set("e0000", `{"y":7}`)); fields(t, edited, "e0000")["y"] != float64(7) {
				t.Fatal("it can't be edited")
			}
		})
	}
}

func TestSharedIndexesAreMadeDifferentWhereThereIsRoom(t *testing.T) {
	doc, err := Encode(apply(t, Scene{}, add(element("a", "")), add(element("b", ""))))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(doc)
	if err != nil || ids(s) != "a,b" || s.Elements[0].index == s.Elements[1].index {
		t.Fatalf("%v, %v", s.Elements, err)
	}
}
