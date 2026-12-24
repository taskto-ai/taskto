package scene

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	fontNunito   = 6
	noteFontPx   = 14
	textFontPx   = 20
	lineHeight   = 1.25
	averageGlyph = 0.62
	labelInset   = 5
	maxStroke    = 8000
)

var hues = map[string]struct{ line, soft string }{
	"amber":  {"#7a4a00", "#f9eac6"},
	"blue":   {"#1c4f9c", "#dfe9fa"},
	"green":  {"#00633f", "#d5f7e4"},
	"pink":   {"#972159", "#fae1ec"},
	"teal":   {"#0b5f5a", "#d5f1ee"},
	"violet": {"#5334a3", "#e9e3fa"},
}

type draft map[string]any

func FromShapes(b shapes.Board) (Scene, error) {
	taken := make(map[string]bool, len(b.Shapes))
	for _, s := range b.Shapes {
		taken[s.ID] = true
	}
	var drafts []draft
	for _, s := range b.Shapes {
		drafts = append(drafts, convert(s, taken)...)
	}
	out := Scene{Elements: make([]Element, 0, len(drafts)), View: map[string]json.RawMessage{}}
	for i, d := range drafts {
		d["index"] = indexAt(i)
		raw, err := json.Marshal(d)
		if err != nil {
			return Scene{}, err
		}
		e, err := parseElement(raw)
		if err != nil {
			return Scene{}, err
		}
		out.Elements = append(out.Elements, e)
	}
	return out, out.check()
}

func convert(s shapes.Shape, taken map[string]bool) []draft {
	hue := hues[s.Color]
	switch s.Type {
	case "sticky", "rect", "ellipse":
		box := base(s.ID, "rectangle", hue.line)
		box.place(s, s.X, s.Y, s.W, s.H)
		if s.Type == "ellipse" {
			box["type"] = "ellipse"
		} else {
			box["roundness"] = map[string]int{"type": 3, "value": 3}
		}
		if s.Type == "sticky" {
			box["backgroundColor"] = hue.soft
			box["roundness"] = map[string]int{"type": 3, "value": 6}
		}
		if s.Text == "" {
			return []draft{box}
		}
		label := words(freeID(s.ID, "text", taken), hue.line, s.Text, noteFontPx)
		label.bindTo(box, s)
		if s.Type == "sticky" {
			label["textAlign"], label["verticalAlign"] = "left", "top"
			label.place(s, s.X+labelInset, s.Y+labelInset, label["width"].(float64), label["height"].(float64))
		}
		return []draft{box, label}
	case "arrow", "draw":
		lines := strokes(s, hue.line, taken)
		line := lines[len(lines)-1]
		if s.Text == "" {
			return lines
		}
		label := words(freeID(s.ID, "text", taken), hue.line, s.Text, noteFontPx)
		if s.Type == "arrow" {
			label.bindTo(line, s)
		} else {
			label.place(s, line["x"].(float64), line["y"].(float64), label["width"].(float64), label["height"].(float64))
		}
		return append(lines, label)
	}
	if s.Text == "" {
		return nil
	}
	text := words(s.ID, hue.line, s.Text, textFontPx)
	text.place(s, s.X, s.Y, text["width"].(float64), text["height"].(float64))
	return []draft{text}
}

func base(id, kind, color string) draft {
	return draft{
		"id": id, "type": kind, "strokeColor": color, "backgroundColor": "transparent", "fillStyle": "solid",
		"strokeWidth": 1, "strokeStyle": "solid", "roughness": 0, "opacity": 100, "angle": 0, "roundness": nil,
		"seed": number(id, "seed"), "version": 1, "versionNonce": number(id, "nonce"), "updated": 1,
		"groupIds": []string{}, "frameId": nil, "boundElements": []any{}, "link": nil, "locked": false,
	}
}

func words(id, color, text string, size float64) draft {
	lines := strings.Split(text, "\n")
	widest := 1
	for _, line := range lines {
		widest = max(widest, utf8.RuneCountInString(line))
	}
	d := base(id, "text", color)
	d["text"], d["originalText"] = text, text
	d["fontSize"], d["fontFamily"], d["lineHeight"] = size, fontNunito, lineHeight
	d["textAlign"], d["verticalAlign"] = "left", "top"
	d["containerId"], d["autoResize"] = nil, true
	d["width"] = tidy(min(float64(widest)*size*averageGlyph, maxNumber))
	d["height"] = tidy(float64(len(lines)) * size * lineHeight)
	return d
}

func (d draft) bindTo(box draft, s shapes.Shape) {
	w, h := d["width"].(float64), d["height"].(float64)
	d["containerId"] = box["id"]
	d["textAlign"], d["verticalAlign"] = "center", "middle"
	d.place(s, s.X+(s.W-w)/2, s.Y+(s.H-h)/2, w, h)
	box["boundElements"] = []bound{{ID: d["id"].(string), Type: "text"}}
}

func (d draft) place(s shapes.Shape, x, y, w, h float64) {
	turn := math.Mod(s.Rotation, 360) * math.Pi / 180
	if turn != 0 {
		pivotX, pivotY := s.X+s.W/2, s.Y+s.H/2
		fromX, fromY := x+w/2-pivotX, y+h/2-pivotY
		x = pivotX + fromX*math.Cos(turn) - fromY*math.Sin(turn) - w/2
		y = pivotY + fromX*math.Sin(turn) + fromY*math.Cos(turn) - h/2
	}
	if turn < 0 {
		turn += 2 * math.Pi
	}
	d["x"], d["y"], d["width"], d["height"], d["angle"] = tidy(x), tidy(y), tidy(w), tidy(h), turn
}

func strokes(s shapes.Shape, color string, taken map[string]bool) []draft {
	points := s.Points
	if len(points) == 0 {
		points = []shapes.Point{{s.X, s.Y}, {s.X + s.W, s.Y + s.H}}
	}
	var out []draft
	for len(points) > maxStroke {
		piece := stroke(s, points[:maxStroke], color)
		piece["id"] = freeID(s.ID, "piece", taken)
		if s.Type == "arrow" {
			piece["endArrowhead"] = nil
		}
		out = append(out, piece)
		points = points[maxStroke-1:]
	}
	out = append(out, stroke(s, points, color))
	if len(out) > 1 {
		group := []string{freeID(s.ID, "group", taken)}
		for _, piece := range out {
			piece["groupIds"] = group
		}
	}
	return out
}

func stroke(s shapes.Shape, points []shapes.Point, color string) draft {
	first := points[0]
	low, high := first, first
	rel := make([][2]float64, len(points))
	for i, p := range points {
		rel[i] = [2]float64{tidy(p[0] - first[0]), tidy(p[1] - first[1])}
		for axis := range p {
			low[axis], high[axis] = min(low[axis], p[axis]), max(high[axis], p[axis])
		}
	}
	d := base(s.ID, "line", color)
	d["points"] = rel
	d["strokeWidth"] = 2
	d["startArrowhead"], d["endArrowhead"] = nil, nil
	d["startBinding"], d["endBinding"] = nil, nil
	if s.Type == "arrow" {
		d["type"], d["endArrowhead"], d["elbowed"] = "arrow", "arrow", false
	}
	d.place(s, low[0], low[1], high[0]-low[0], high[1]-low[1])
	d["x"] = tidy(d["x"].(float64) + first[0] - low[0])
	d["y"] = tidy(d["y"].(float64) + first[1] - low[1])
	return d
}

func freeID(id, use string, taken map[string]bool) string {
	for n := 0; ; n++ {
		candidate := id + "-" + use
		if n > 0 || len(candidate) > 64 {
			candidate = fmt.Sprintf("%s-%d-%d", use, number(id, use), n)
		}
		if !taken[candidate] {
			taken[candidate] = true
			return candidate
		}
	}
}

func number(id, use string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(use + ":" + id))
	return h.Sum32() >> 1
}

func tidy(n float64) float64 { return math.Round(n*1000) / 1000 }
