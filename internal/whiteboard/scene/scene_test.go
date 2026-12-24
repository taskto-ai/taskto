package scene

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

func element(id string, more string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"rectangle","index":"a1","x":1,"y":2,"width":3,"height":4%s}`, id, more))
}

func add(raw json.RawMessage) Op { return Op{Op: "add", Element: raw} }

func set(id, props string) Op {
	op := Op{Op: "update", ID: id}
	if err := json.Unmarshal([]byte(props), &op.Set); err != nil {
		panic(err)
	}
	return op
}

func apply(t *testing.T, s Scene, ops ...Op) Scene {
	t.Helper()
	out, _, err := Apply(s, ops)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func fields(t *testing.T, s Scene, id string) map[string]any {
	t.Helper()
	for _, e := range s.Elements {
		if e.ID() == id {
			var out map[string]any
			if err := json.Unmarshal(e.Raw(), &out); err != nil {
				t.Fatal(err)
			}
			return out
		}
	}
	t.Fatalf("no element %s", id)
	return nil
}

func ids(s Scene) string {
	var out []string
	for _, e := range s.Elements {
		out = append(out, e.ID())
	}
	return strings.Join(out, ",")
}

func status(err error) int {
	var refusal *apierr.Error
	if errors.As(err, &refusal) {
		return refusal.Status
	}
	return 0
}

func TestApply(t *testing.T) {
	s := apply(t, Scene{}, add(element("a", "")), add(element("b", "")))
	s = apply(t, s, set("b", `{"index":"a0"}`), set("missing", `{"x":1}`), add(element("a", `,"locked":true`)))
	if ids(s) != "b,a" || fields(t, s, "a")["locked"] != nil {
		t.Fatalf("after an order and a repeated add: %s", ids(s))
	}
	s = apply(t, s, Op{Op: "delete", ID: "a"}, set("a", `{"x":9}`), add(element("a", `,"locked":true`)))
	if ids(s) != "b,a" || fields(t, s, "a")["locked"] != true {
		t.Fatalf("a deleted element added again: %s", ids(s))
	}
	s = apply(t, s, Op{Op: "delete", ID: "b"}, Op{Op: "view", Set: map[string]json.RawMessage{"viewBackgroundColor": json.RawMessage(`"#fafafa"`)}})
	if ids(s) != "a" || string(s.View["viewBackgroundColor"]) != `"#fafafa"` {
		t.Fatalf("a delete and a view: %s %s", ids(s), s.View)
	}
}

func TestABatchThatIsRefusedLeavesTheSceneAsItWas(t *testing.T) {
	s := apply(t, Scene{}, add(element("a", "")))
	if _, _, err := Apply(s, []Op{set("a", `{"x":50}`), {Op: "delete", ID: "a"}, add(element("b", `,"link":"javascript:alert(1)"`))}); status(err) != 400 {
		t.Fatalf("the batch = %v", err)
	}
	if ids(s) != "a" || fields(t, s, "a")["x"] != float64(1) {
		t.Fatalf("the scene changed: %v", fields(t, s, "a"))
	}
}

func TestElementsThatAreRefused(t *testing.T) {
	arrow := `{"id":"a","type":"arrow","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0],[1,1]]`
	for name, raw := range map[string]string{
		"an image":                    `{"id":"a","type":"image","index":"a1","x":0,"y":0,"width":1,"height":1,"fileId":"f"}`,
		"an image with no file":       `{"id":"a","type":"image","index":"a1","x":0,"y":0,"width":1,"height":1}`,
		"a web embed":                 `{"id":"a","type":"embeddable","index":"a1","x":0,"y":0,"width":1,"height":1,"link":"https://example.com"}`,
		"an iframe":                   `{"id":"a","type":"iframe","index":"a1","x":0,"y":0,"width":1,"height":1}`,
		"an AI frame":                 `{"id":"a","type":"magicframe","index":"a1","x":0,"y":0,"width":1,"height":1}`,
		"no type":                     `{"id":"a","index":"a1","x":0,"y":0,"width":1,"height":1}`,
		"no position":                 `{"id":"a","type":"rectangle","index":"a1","width":1,"height":1}`,
		"no index":                    `{"id":"a","type":"rectangle","x":0,"y":0,"width":1,"height":1}`,
		"not an object":               `[1]`,
		"null":                        `null`,
		"an unknown property":         string(element("a", `,"payload":{"any":"thing"}`)),
		"another type's property":     string(element("a", `,"points":[[0,0]]`)),
		"a long id":                   string(element(strings.Repeat("a", 65), "")),
		"an id with markup":           string(element("<b>", "")),
		"a script link":               string(element("a", `,"link":"javascript:alert(1)"`)),
		"a hidden script link":        string(element("a", `,"link":"java\nscript:alert(1)"`)),
		"a data link":                 string(element("a", `,"link":"data:text/html,x"`)),
		"a relative link":             string(element("a", `,"link":"/api/logout"`)),
		"a link with no host":         string(element("a", `,"link":"https:///x"`)),
		"a long link":                 string(element("a", `,"link":"https://example.com/`+strings.Repeat("a", maxLink)+`"`)),
		"a color that loads":          string(element("a", `,"strokeColor":"url(https://example.com/x)"`)),
		"a huge coordinate":           string(element("a", `,"angle":1e300`)),
		"a null number":               string(element("a", `,"opacity":null`)),
		"text on a number":            string(element("a", `,"opacity":"100"`)),
		"a deleted element":           string(element("a", `,"isDeleted":true`)),
		"an unknown bound type":       string(element("a", `,"boundElements":[{"id":"b","type":"image"}]`)),
		"more in a bound element":     string(element("a", `,"boundElements":[{"id":"b","type":"text","x":1}]`)),
		"a broken index":              string(element("a", `,"index":"a"`)),
		"an index with a zero tail":   string(element("a", `,"index":"a10"`)),
		"no points":                   `{"id":"a","type":"line","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[]}`,
		"a null in a point":           `{"id":"a","type":"line","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0],[1,null]]}`,
		"a null pressure":             `{"id":"a","type":"freedraw","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0]],"pressures":[null]}`,
		"a null focus":                arrow + `,"endBinding":{"elementId":"b","focus":null,"gap":0}}`,
		"a null gap":                  arrow + `,"endBinding":{"elementId":"b","focus":0,"gap":null}}`,
		"a null in a fixed point":     arrow + `,"endBinding":{"elementId":"b","focus":0,"gap":0,"fixedPoint":[0,null]}}`,
		"a null in a segment":         arrow + `,"fixedSegments":[{"start":[0,0],"end":[1,1],"index":null}]}`,
		"a binding in capitals":       arrow + `,"endBinding":{"ELEMENTID":"b","focus":0,"gap":0}}`,
		"a bound element in capitals": string(element("a", `,"boundElements":[{"ID":"b","TYPE":"text"}]`)),
		"a bound element said twice":  string(element("a", `,"boundElements":[{"id":{"any":"thing"},"id":"b","type":"text"}]`)),
		"a roundness in capitals":     string(element("a", `,"roundness":{"Type":3}`)),
		"a roundness with more":       string(element("a", `,"roundness":{"type":3,"note":"x"}`)),
		"a point of three":            `{"id":"a","type":"line","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0,0]]}`,
		"a null point":                `{"id":"a","type":"line","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[null]}`,
		"an unknown arrowhead":        arrow + `,"endArrowhead":"skull"}`,
		"more in a binding":           arrow + `,"endBinding":{"elementId":"b","focus":0,"gap":0,"note":"x"}}`,
		"a binding to a strange id":   arrow + `,"endBinding":{"elementId":"../b","focus":0,"gap":0}}`,
		"a segment with a bad corner": arrow + `,"fixedSegments":[{"start":[0],"end":[1,1],"index":1}]}`,
	} {
		if _, _, err := Apply(Scene{}, []Op{add(json.RawMessage(raw))}); status(err) != 400 {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestOperationsThatAreRefused(t *testing.T) {
	s := apply(t, Scene{}, add(element("a", "")))
	x := map[string]json.RawMessage{"x": json.RawMessage("1")}
	for name, op := range map[string]Op{
		"nothing":                     {},
		"the first format's order":    {Op: "order", ID: "a"},
		"add without an element":      {Op: "add"},
		"add with an id":              {Op: "add", ID: "a", Element: element("b", "")},
		"an empty update":             {Op: "update", ID: "a"},
		"an update of the id":         set("a", `{"id":"b"}`),
		"an update of the type":       set("a", `{"type":"text"}`),
		"an update that deletes":      set("a", `{"isDeleted":false}`),
		"an update of the bound list": set("a", `{"boundElements":[]}`),
		"an update with a null index": set("a", `{"index":null}`),
		"another type's property":     set("a", `{"points":[[0,0]]}`),
		"a bad value for a ghost":     set("ghost", `{"link":"javascript:alert(1)"}`),
		"an unknown property":         set("ghost", `{"payload":1}`),
		"delete with a set":           {Op: "delete", ID: "a", Set: x},
		"an unknown view property":    {Op: "view", Set: x},
		"a view that loads":           {Op: "view", Set: map[string]json.RawMessage{"viewBackgroundColor": json.RawMessage(`"url(//x)"`)}},
		"an update of a strange id":   {Op: "update", ID: "<b>", Set: x},
		"a delete of a strange id":    {Op: "delete", ID: strings.Repeat("a", 65)},
		"a bind in capitals":          {Op: "update", ID: "a", Bind: &Bind{Add: []json.RawMessage{json.RawMessage(`{"ID":"b","TYPE":"text"}`)}}},
		"an empty bind":               {Op: "update", ID: "a", Bind: &Bind{}},
		"a bind of a strange type":    {Op: "update", ID: "a", Bind: &Bind{Add: []json.RawMessage{json.RawMessage(`{"id":"b","type":"frame"}`)}}},
	} {
		if _, _, err := Apply(s, []Op{op}); status(err) != 400 {
			t.Errorf("%s = %v", name, err)
		}
	}
	for _, n := range []int{0, MaxOps + 1} {
		if _, _, err := Apply(s, make([]Op, n)); status(err) != 400 {
			t.Errorf("%d operations = %v", n, err)
		}
	}
}

func TestLimits(t *testing.T) {
	many := make([]json.RawMessage, 0, MaxElements+1)
	for i := range MaxElements + 1 {
		many = append(many, element(fmt.Sprintf("e%d", i), ""))
	}
	text := func(id string, size int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"text","index":"a1","x":0,"y":0,"width":1,"height":1,"text":"%s"}`, id, strings.Repeat("t", size)))
	}
	line := func(id string, n int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"freedraw","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0]%s]}`,
			id, strings.Repeat(",[1234.567,1234.567]", n)))
	}
	wide := func(id string, n int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"id":%q,"type":"freedraw","index":"a1","x":0,"y":0,"width":1,"height":1,"points":[[0,0]%s]}`,
			id, strings.Repeat(",[1234.56789012345678901234567890,1234.56789012345678901234567890]", n)))
	}
	var lines []json.RawMessage
	for i := range 30 {
		lines = append(lines, line(fmt.Sprintf("l%d", i), 19_000))
	}
	for name, elements := range map[string][]json.RawMessage{
		"too many elements":     many,
		"too much text":         {text("a", MaxText/2), text("b", MaxText/2), text("c", 1)},
		"an element too large":  {wide("a", maxPoints-1)},
		"a board that is large": lines,
	} {
		raw, err := json.Marshal(map[string]any{"type": Kind, "version": Version, "elements": elements})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(raw); status(err) != 413 {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, _, err := Apply(Scene{}, []Op{add(line("a", maxPoints))}); status(err) != 400 {
		t.Errorf("too many points = %v", err)
	}
}

func TestParse(t *testing.T) {
	saved := `{"type":"excalidraw","version":2,"source":"https://example.com","elements":[` +
		string(element("a", `,"customData":{"x":1},"index":"a5"`)) + "," + string(element("gone", `,"isDeleted":true`)) + "," + string(element("b", "")) +
		`],"appState":{"viewBackgroundColor":"#ffffff","gridSize":20},"files":{}}`
	s, err := Parse([]byte(saved))
	if err != nil {
		t.Fatal(err)
	}
	if ids(s) != "a,b" || fields(t, s, "a")["index"] != "a0" || fields(t, s, "b")["index"] != "a1" || fields(t, s, "a")["customData"] != nil {
		t.Fatalf("parsed %s: %v", ids(s), fields(t, s, "a"))
	}
	out, err := Encode(s)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "example.com") || strings.Count(string(out), "\n") != 4 {
		t.Fatalf("a board is kept with one element a line and no address of its server:\n%s", out)
	}
	again, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	if twice, _ := Encode(again); string(twice) != string(out) {
		t.Fatalf("a board read and kept again changed:\n%s\n%s", out, twice)
	}
	for name, bad := range map[string]string{
		"another type":        `{"type":"excalidrawlib","version":2,"elements":[]}`,
		"a later version":     `{"type":"excalidraw","version":3,"elements":[]}`,
		"an image's bytes":    `{"type":"excalidraw","version":2,"elements":[],"files":{"f":{"dataURL":"data:image/png;base64,AA=="}}}`,
		"a view that loads":   `{"type":"excalidraw","version":2,"elements":[],"appState":{"viewBackgroundColor":"url(//x)"}}`,
		"a script link":       `{"type":"excalidraw","version":2,"elements":[` + string(element("a", `,"polygon":true,"link":"javascript:alert(1)"`)) + `]}`,
		"a second value":      `{"type":"excalidraw","version":2,"elements":[]} {}`,
		"an id twice":         `{"type":"excalidraw","version":2,"elements":[` + string(element("a", "")) + `,` + string(element("a", "")) + `]}`,
		"the first, damaged":  `{"version":1,"shapes":[{"id":"a","type":"star","color":"blue"}]}`,
		"nothing of the kind": `[]`,
	} {
		if _, err := Parse([]byte(bad)); status(err) != 400 {
			t.Errorf("%s = %v", name, err)
		}
	}
}

func TestIndexesAreInOrderAndValid(t *testing.T) {
	last := ""
	for i := range MaxElements {
		at := indexAt(i)
		if !validIndex(at) || at <= last {
			t.Fatalf("index %d is %q after %q", i, at, last)
		}
		last = at
	}
	for _, bad := range []string{"", "a", "a00", "b1", "!1", "a1-", "A" + strings.Repeat("0", 26)} {
		if validIndex(bad) {
			t.Errorf("%q is taken for an index", bad)
		}
	}
	for _, good := range []string{"a0", "a1V", "Zz", "b00"} {
		if !validIndex(good) {
			t.Errorf("%q is refused", good)
		}
	}
}

func convertedFrom(t *testing.T, old ...shapes.Shape) Scene {
	t.Helper()
	s, err := FromShapes(shapes.Board{Version: 1, Shapes: old})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestABoardOfTheFirstFormatLosesNothing(t *testing.T) {
	old := []shapes.Shape{
		{ID: "s", Type: "sticky", X: 10, Y: 20, W: 120, H: 80, Text: "Ship it\nsoon", Color: "amber"},
		{ID: "r", Type: "rect", X: 200, Y: 20, W: 50, H: 60, Text: "in a box", Color: "green"},
		{ID: "e", Type: "ellipse", X: 300, Y: 20, W: 50, H: 60, Color: "pink"},
		{ID: "a", Type: "arrow", X: 5, Y: 5, W: 30, H: 20, Color: "blue", Text: "on an arrow", Points: []shapes.Point{{35, 5}, {20, 10}, {5, 25}}},
		{ID: "d", Type: "draw", X: 0, Y: 0, W: 2, H: 3, Color: "teal", Text: "on a drawing", Points: []shapes.Point{{0, 3}, {1.5, 0}, {2, 1}}},
		{ID: "t", Type: "text", X: 7, Y: 8, Text: "Título", Color: "violet"},
		{ID: "s-text", Type: "rect", X: 1, Y: 1, W: 1, H: 1, Color: "blue"},
		{ID: strings.Repeat("x", 64), Type: "sticky", W: 9, H: 9, Text: "long id", Color: "blue"},
	}
	s := convertedFrom(t, old...)
	for _, o := range old {
		e := fields(t, s, o.ID)
		if e["strokeColor"] != hues[o.Color].line {
			t.Errorf("%s has the color %v", o.ID, e["strokeColor"])
		}
		if o.Type != "text" && (e["width"] != o.W || e["height"] != o.H) {
			t.Errorf("%s is %v by %v, it was %v by %v", o.ID, e["width"], e["height"], o.W, o.H)
		}
		if o.Text != "" && !strings.Contains(s.Text(), o.Text) {
			t.Errorf("the text %q is gone", o.Text)
		}
		if len(o.Points) == 0 {
			if e["x"] != o.X || e["y"] != o.Y {
				t.Errorf("%s is at %v,%v, it was at %v,%v", o.ID, e["x"], e["y"], o.X, o.Y)
			}
			continue
		}
		for i, p := range e["points"].([]any) {
			p := p.([]any)
			if x, y := e["x"].(float64)+p[0].(float64), e["y"].(float64)+p[1].(float64); x != o.Points[i][0] || y != o.Points[i][1] {
				t.Errorf("point %d of %s is at %v,%v, it was at %v", i, o.ID, x, y, o.Points[i])
			}
		}
	}
	for id, kind := range map[string]string{"s": "rectangle", "r": "rectangle", "e": "ellipse", "a": "arrow", "d": "line", "t": "text"} {
		if e := fields(t, s, id); e["type"] != kind || kind == "line" && e["roundness"] != nil {
			t.Errorf("%s is a %v with roundness %v, not a sharp %s", id, e["type"], e["roundness"], kind)
		}
	}
	for box, label := range map[string]string{"r": "r-text", "a": "a-text"} {
		if fields(t, s, label)["containerId"] != box || !strings.Contains(fmt.Sprint(fields(t, s, box)["boundElements"]), label) {
			t.Errorf("%s and %s are not bound to each other", box, label)
		}
	}
	wantOrder := []string{"s", "r", "e", "a", "d", "t", "s-text"}
	got := slices.DeleteFunc(strings.Split(ids(s), ","), func(id string) bool { return !slices.Contains(wantOrder, id) })
	if !slices.Equal(got, wantOrder) {
		t.Errorf("the order back to front is %v", got)
	}
	first, _ := Encode(s)
	second, _ := Encode(convertedFrom(t, old...))
	if string(first) != string(second) {
		t.Error("two conversions of one board differ")
	}
}

func TestARotatedShapeTurnsAroundTheSameMiddle(t *testing.T) {
	s := convertedFrom(t, shapes.Shape{ID: "r", Type: "sticky", X: 0, Y: 0, W: 100, H: 40, Rotation: -90, Text: "x", Color: "blue"},
		shapes.Shape{ID: "a", Type: "arrow", X: 0, Y: 0, W: 100, H: 40, Rotation: 180, Color: "blue", Points: []shapes.Point{{0, 0}, {100, 40}}})
	r := fields(t, s, "r")
	if r["x"] != float64(0) || r["y"] != float64(0) || math.Abs(r["angle"].(float64)-1.5*math.Pi) > 1e-9 {
		t.Fatalf("the note is at %v,%v turned %v", r["x"], r["y"], r["angle"])
	}
	if a := fields(t, s, "a"); a["x"] != float64(0) || math.Abs(a["angle"].(float64)-math.Pi) > 1e-9 {
		t.Fatalf("the arrow is at %v turned %v", a["x"], a["angle"])
	}
}

func TestTheLargestBoardOfTheFirstFormatStillOpens(t *testing.T) {
	old := make([]shapes.Shape, shapes.MaxShapes)
	for i := range old {
		old[i] = shapes.Shape{ID: fmt.Sprintf("shape-%d", i), Type: "sticky", X: 123456.789, Y: 98765.4321, W: 120, H: 80, Text: strings.Repeat("t", 32), Color: "amber"}
	}
	if s := convertedFrom(t, old...); len(s.Elements) != 2*shapes.MaxShapes {
		t.Fatalf("%d elements", len(s.Elements))
	}
	points := make([]shapes.Point, 60_000)
	for i := range points {
		points[i] = shapes.Point{float64(i%1000) + 0.12, float64(i % 700)}
	}
	for _, kind := range []string{"draw", "arrow"} {
		long := shapes.Shape{ID: "d", Type: kind, Color: "blue", W: 999, H: 699, Points: points}
		if _, err := shapes.Encode(shapes.Board{Version: 1, Shapes: []shapes.Shape{long}}); err != nil {
			t.Fatal(err)
		}
		s := convertedFrom(t, long)
		at, heads := 0, 0
		for _, e := range s.Elements {
			f := fields(t, s, e.ID())
			if f["endArrowhead"] != nil {
				heads++
			}
			if len(f["groupIds"].([]any)) != 1 {
				t.Fatalf("a piece of the %s is in %v", kind, f["groupIds"])
			}
			for i, p := range f["points"].([]any) {
				if i == 0 && at > 0 {
					at--
				}
				x := f["x"].(float64) + p.([]any)[0].(float64)
				if math.Abs(x-points[at][0]) > 0.002 {
					t.Fatalf("point %d of the %s is at %v, it was at %v", at, kind, x, points[at][0])
				}
				at++
			}
		}
		if at != len(points) || (kind == "arrow") != (heads == 1) {
			t.Fatalf("%d of %d points of the %s are left, with %d heads", at, len(points), kind, heads)
		}
	}
}

func TestTheTextIsTheElementsOwnWordsInTheirOrder(t *testing.T) {
	doc := `{"type":"excalidraw","version":2,"elements":[
		{"id":"a","type":"text","x":0,"y":0,"width":9,"height":9,"index":"a0","text":"first","originalText":"first"},
		{"id":"b","type":"text","x":0,"y":0,"width":9,"height":9,"index":"a1","text":"sec\nond","originalText":"second"},
		{"id":"c","type":"rectangle","x":0,"y":0,"width":9,"height":9,"index":"a2"}]}`
	s, err := Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Text(); got != "first\nsecond" {
		t.Fatalf("Text() = %q", got)
	}
	wordless, err := Parse([]byte(`{"version":1,"shapes":[{"id":"a","type":"draw","color":"blue","points":[[1,2],[3,4]]}]}`))
	if err != nil || wordless.Text() != "" {
		t.Fatalf("Text() of a board without words = %q, %v", wordless.Text(), err)
	}
}
