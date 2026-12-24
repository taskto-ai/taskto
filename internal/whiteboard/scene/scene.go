package scene

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

const (
	Kind            = "excalidraw"
	Version         = 2
	Source          = "taskto"
	MaxElements     = 5000
	MaxText         = 256 << 10
	MaxElementBytes = 1 << 20
	MaxFileBytes    = 8 << 20
	MaxOps          = 500
)

type Element struct {
	id, index, words string
	image            string
	fill             float64
	raw              json.RawMessage
}

func (e Element) ID() string           { return e.id }
func (e Element) Raw() json.RawMessage { return e.raw }

type Scene struct {
	Elements []Element
	View     map[string]json.RawMessage
}

type file struct {
	Type     string                     `json:"type"`
	Version  int                        `json:"version"`
	Source   string                     `json:"source"`
	Elements []json.RawMessage          `json:"elements"`
	AppState map[string]json.RawMessage `json:"appState"`
	Files    map[string]json.RawMessage `json:"files"`
}

func invalid(format string, args ...any) error {
	return apierr.New(400, apierr.CodeWhiteboardInvalid, fmt.Sprintf(format, args...))
}

func limit(format string, args ...any) error {
	return apierr.New(413, apierr.CodeWhiteboardLimit, fmt.Sprintf(format, args...))
}

func FileVersion(content []byte) int {
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal(content, &head) != nil {
		return 0
	}
	return head.Version
}

func Parse(content []byte) (Scene, error) {
	if len(content) > MaxFileBytes {
		return Scene{}, limit("a whiteboard is at most %d bytes", MaxFileBytes)
	}
	if FileVersion(content) != Version {
		old, err := shapes.Parse(content)
		if err != nil {
			return Scene{}, err
		}
		return FromShapes(old)
	}
	var f file
	dec := json.NewDecoder(bytes.NewReader(content))
	if err := dec.Decode(&f); err != nil {
		return Scene{}, invalid("not a whiteboard: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Scene{}, invalid("not a whiteboard: one object expected")
	}
	if f.Type != Kind {
		return Scene{}, invalid("not a whiteboard: its type is not %q", Kind)
	}
	if len(f.Files) > 0 {
		return Scene{}, apierr.New(400, apierr.CodeWhiteboardFiles, "a whiteboard's document can't carry the bytes of images")
	}
	s := Scene{Elements: make([]Element, 0, len(f.Elements)), View: map[string]json.RawMessage{}}
	for _, raw := range f.Elements {
		if deleted(raw) {
			continue
		}
		e, err := readElement(raw)
		if err != nil {
			return Scene{}, err
		}
		s.Elements = append(s.Elements, e)
	}
	for key := range f.AppState {
		if viewChecks[key] == nil {
			delete(f.AppState, key)
		}
	}
	if err := s.setView(f.AppState); err != nil {
		return Scene{}, err
	}
	if s.ordered(func(a, b Element) bool { return a.index < b.index }) {
		return s, s.check()
	}
	again, err := s.reindexed()
	if err != nil && s.ordered(func(a, b Element) bool { return inOrder(a, b) < 0 }) {
		return s, s.check()
	}
	return again, err
}

func (s Scene) ordered(before func(a, b Element) bool) bool {
	for i, e := range s.Elements {
		if e.index == "" || (i > 0 && !before(s.Elements[i-1], e)) {
			return false
		}
	}
	return true
}

func deleted(raw json.RawMessage) bool {
	var e struct {
		IsDeleted bool `json:"isDeleted"`
	}
	return json.Unmarshal(raw, &e) == nil && e.IsDeleted
}

func (s Scene) reindexed() (Scene, error) {
	out := Scene{Elements: make([]Element, len(s.Elements)), View: s.View}
	for i, e := range s.Elements {
		d, err := e.edit()
		if err != nil {
			return Scene{}, err
		}
		d.fields["index"] = json.RawMessage(`"` + indexAt(i) + `"`)
		if out.Elements[i], err = d.finish(); err != nil {
			return Scene{}, err
		}
	}
	return out, out.check()
}

func (s Scene) check() error {
	if len(s.Elements) > MaxElements {
		return limit("a whiteboard has at most %d elements", MaxElements)
	}
	seen := make(map[string]struct{}, len(s.Elements))
	text, fill := 0, 0.0
	for _, e := range s.Elements {
		if _, dup := seen[e.id]; dup {
			return invalid("element %q appears twice", e.id)
		}
		seen[e.id] = struct{}{}
		text += len(e.words)
		fill += e.fill
	}
	if text > MaxText {
		return limit("the text of a whiteboard is at most %d bytes", MaxText)
	}
	if fill > MaxBoardFill {
		return limit("the fills of a whiteboard take too many strokes to draw")
	}
	_, _, err := s.measure()
	return err
}

func (s Scene) measure() (view json.RawMessage, size int, err error) {
	if view, err = Marshal(s.view()); err != nil {
		return nil, 0, err
	}
	size = len(view) + 128
	for _, e := range s.Elements {
		size += len(e.raw) + 2
	}
	if size > MaxFileBytes {
		return nil, 0, limit("a whiteboard is at most %d bytes", MaxFileBytes)
	}
	return view, size, nil
}

func Encode(s Scene) ([]byte, error) {
	view, size, err := s.measure()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.Grow(size)
	fmt.Fprintf(&out, `{"type":%q,"version":%d,"source":%q,"elements":[`, Kind, Version, Source)
	for i, e := range s.Elements {
		if i > 0 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
		out.Write(e.raw)
	}
	out.WriteString("\n],\"appState\":")
	out.Write(view)
	out.WriteString(",\"files\":{}}\n")
	return out.Bytes(), nil
}

func (s Scene) view() map[string]json.RawMessage {
	if s.View == nil {
		return map[string]json.RawMessage{}
	}
	return s.View
}

func (s Scene) Text() string {
	var lines []string
	for _, e := range s.Elements {
		if e.words != "" {
			lines = append(lines, e.words)
		}
	}
	return strings.Join(lines, "\n")
}

func (s Scene) Images() []string {
	seen := map[string]bool{}
	for _, e := range s.Elements {
		if e.image != "" {
			seen[e.image] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func (s Scene) Raw() []json.RawMessage {
	out := make([]json.RawMessage, len(s.Elements))
	for i, e := range s.Elements {
		out[i] = e.raw
	}
	return out
}

func inOrder(a, b Element) int {
	return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.id, b.id))
}

type Bind struct {
	Add    []json.RawMessage `json:"add,omitempty"`
	Remove []string          `json:"remove,omitempty"`
}

type Op struct {
	Op      string                     `json:"op"`
	Element json.RawMessage            `json:"element,omitempty"`
	ID      string                     `json:"id,omitempty"`
	Set     map[string]json.RawMessage `json:"set,omitempty"`
	Bind    *Bind                      `json:"bind,omitempty"`
}

type applying struct {
	Scene
	at   map[string]int
	gone map[string]bool
	open map[string]*draftElement
}

func Apply(s Scene, ops []Op) (Scene, []Op, error) {
	if len(ops) == 0 || len(ops) > MaxOps {
		return Scene{}, nil, invalid("send between 1 and %d operations", MaxOps)
	}
	next := applying{Scene: Scene{Elements: slices.Clone(s.Elements), View: s.View}, at: make(map[string]int, len(s.Elements)),
		gone: map[string]bool{}, open: map[string]*draftElement{}}
	for i, e := range next.Elements {
		next.at[e.id] = i
	}
	kept := slices.Clone(ops)
	for i, op := range ops {
		clean, err := next.apply(op)
		if err != nil {
			return Scene{}, nil, err
		}
		kept[i] = clean
	}
	if err := next.finish(); err != nil {
		return Scene{}, nil, err
	}
	return next.Scene, kept, next.check()
}

func (s *applying) finish() error {
	for i, e := range s.Elements {
		d := s.open[e.id]
		if d == nil || s.gone[e.id] {
			continue
		}
		done, err := d.finish()
		if err != nil {
			return err
		}
		s.Elements[i] = done
	}
	if len(s.gone) > 0 {
		s.Elements = slices.DeleteFunc(s.Elements, func(e Element) bool { return s.gone[e.id] })
	}
	slices.SortStableFunc(s.Elements, inOrder)
	return nil
}

func (s *applying) apply(op Op) (Op, error) {
	switch op.Op {
	case "add":
		if op.Element == nil || op.ID != "" || op.Set != nil || op.Bind != nil {
			return op, invalid("add takes an element")
		}
		e, err := parseElement(op.Element)
		if err != nil {
			return op, err
		}
		if e.index == "" {
			return op, invalid("element %q has no index", e.id)
		}
		s.add(e)
		return Op{Op: op.Op, Element: e.raw}, nil
	case "update":
		if op.Element != nil || !idForm.MatchString(op.ID) || (len(op.Set) == 0 && op.Bind == nil) {
			return op, invalid("update takes an id and the properties to set")
		}
		if err := checkSet(op.Set); err != nil {
			return op, err
		}
		if err := op.Bind.check(); err != nil {
			return op, err
		}
		return op, s.update(op)
	case "delete":
		if op.Element != nil || op.Set != nil || op.Bind != nil || !idForm.MatchString(op.ID) {
			return op, invalid("delete takes an id")
		}
		if _, known := s.at[op.ID]; known {
			s.gone[op.ID] = true
		}
		return op, nil
	case "view":
		if op.Element != nil || op.ID != "" || op.Bind != nil || len(op.Set) == 0 {
			return op, invalid("view takes the properties to set")
		}
		return op, s.setView(op.Set)
	}
	return op, invalid("unknown operation %.32q", op.Op)
}

func (s *applying) add(e Element) {
	i, known := s.at[e.id]
	switch {
	case !known:
		s.at[e.id] = len(s.Elements)
		s.Elements = append(s.Elements, e)
	case s.gone[e.id]:
		delete(s.gone, e.id)
		delete(s.open, e.id)
		s.Elements[i] = e
	}
}

func (s *applying) update(op Op) error {
	i, known := s.at[op.ID]
	if !known || s.gone[op.ID] {
		return nil
	}
	d := s.open[op.ID]
	if d == nil {
		var err error
		if d, err = s.Elements[i].edit(); err != nil {
			return err
		}
		s.open[op.ID] = d
	}
	return d.change(op.Set, op.Bind)
}

func (s *Scene) setView(set map[string]json.RawMessage) error {
	next := make(map[string]json.RawMessage, len(viewChecks))
	for key, value := range s.View {
		next[key] = value
	}
	for key, value := range set {
		check, known := viewChecks[key]
		if !known {
			return invalid("%.64q is not a property of a whiteboard", key)
		}
		if err := check(value); err != nil {
			return invalid("%q: %v", key, err)
		}
		next[key] = value
	}
	s.View = next
	return nil
}
