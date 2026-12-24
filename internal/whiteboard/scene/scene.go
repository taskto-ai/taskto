package scene

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	MaxElementBytes = 256 << 10
	MaxFileBytes    = 4 << 20
	MaxOps          = 500
)

type Element struct {
	id, index, words string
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
	dec.DisallowUnknownFields()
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
		return Scene{}, invalid("a whiteboard can't hold images")
	}
	s := Scene{Elements: make([]Element, 0, len(f.Elements)), View: map[string]json.RawMessage{}}
	for _, raw := range f.Elements {
		if deleted(raw) {
			continue
		}
		e, err := parseElement(raw)
		if err != nil {
			return Scene{}, err
		}
		s.Elements = append(s.Elements, e)
	}
	if err := s.setView(f.AppState); err != nil {
		return Scene{}, err
	}
	if err := s.reindex(); err != nil {
		return Scene{}, err
	}
	return s, s.check()
}

func deleted(raw json.RawMessage) bool {
	var e struct {
		IsDeleted bool `json:"isDeleted"`
	}
	return json.Unmarshal(raw, &e) == nil && e.IsDeleted
}

func (s *Scene) reindex() error {
	ordered := true
	for i, e := range s.Elements {
		if e.index == "" || (i > 0 && s.Elements[i-1].index >= e.index) {
			ordered = false
			break
		}
	}
	if ordered {
		return nil
	}
	for i, e := range s.Elements {
		key, err := json.Marshal(indexAt(i))
		if err != nil {
			return err
		}
		if s.Elements[i], err = e.with(map[string]json.RawMessage{"index": key}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s Scene) check() error {
	if len(s.Elements) > MaxElements {
		return limit("a whiteboard has at most %d elements", MaxElements)
	}
	seen := make(map[string]struct{}, len(s.Elements))
	text := 0
	for _, e := range s.Elements {
		if _, dup := seen[e.id]; dup {
			return invalid("element %q appears twice", e.id)
		}
		seen[e.id] = struct{}{}
		text += len(e.words)
	}
	if text > MaxText {
		return limit("the text of a whiteboard is at most %d bytes", MaxText)
	}
	_, err := Encode(s)
	return err
}

func Encode(s Scene) ([]byte, error) {
	view, err := json.Marshal(s.view())
	if err != nil {
		return nil, err
	}
	size := len(view) + 128
	for _, e := range s.Elements {
		size += len(e.raw) + 2
	}
	if size > MaxFileBytes {
		return nil, limit("a whiteboard is at most %d bytes", MaxFileBytes)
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

func Apply(s Scene, ops []Op) (Scene, error) {
	if len(ops) == 0 || len(ops) > MaxOps {
		return Scene{}, invalid("send between 1 and %d operations", MaxOps)
	}
	next := Scene{Elements: slices.Clone(s.Elements), View: s.View}
	at := make(map[string]int, len(next.Elements))
	for i, e := range next.Elements {
		at[e.id] = i
	}
	gone := map[string]bool{}
	for _, op := range ops {
		if err := next.apply(op, at, gone); err != nil {
			return Scene{}, err
		}
	}
	if len(gone) > 0 {
		next.Elements = slices.DeleteFunc(next.Elements, func(e Element) bool { return gone[e.id] })
	}
	slices.SortStableFunc(next.Elements, inOrder)
	return next, next.check()
}

func (s *Scene) apply(op Op, at map[string]int, gone map[string]bool) error {
	switch op.Op {
	case "add":
		if op.Element == nil || op.ID != "" || op.Set != nil || op.Bind != nil {
			return invalid("add takes an element")
		}
		e, err := parseElement(op.Element)
		if err != nil {
			return err
		}
		if e.index == "" {
			return invalid("element %q has no index", e.id)
		}
		i, known := at[e.id]
		switch {
		case !known:
			at[e.id] = len(s.Elements)
			s.Elements = append(s.Elements, e)
		case gone[e.id]:
			delete(gone, e.id)
			s.Elements[i] = e
		}
	case "update":
		if op.Element != nil || (len(op.Set) == 0 && op.Bind == nil) {
			return invalid("update takes an id and the properties to set")
		}
		if err := checkSet(op.Set); err != nil {
			return err
		}
		if err := op.Bind.check(); err != nil {
			return err
		}
		i, known := at[op.ID]
		if !known || gone[op.ID] {
			return nil
		}
		e, err := s.Elements[i].with(op.Set, op.Bind)
		if err != nil {
			return err
		}
		s.Elements[i] = e
	case "delete":
		if op.Element != nil || op.Set != nil || op.Bind != nil {
			return invalid("delete takes an id")
		}
		if _, known := at[op.ID]; known {
			gone[op.ID] = true
		}
	case "view":
		if op.Element != nil || op.ID != "" || op.Bind != nil || len(op.Set) == 0 {
			return invalid("view takes the properties to set")
		}
		return s.setView(op.Set)
	default:
		return invalid("unknown operation %q", op.Op)
	}
	return nil
}

func (s *Scene) setView(set map[string]json.RawMessage) error {
	next := make(map[string]json.RawMessage, len(viewChecks))
	for key, value := range s.View {
		next[key] = value
	}
	for key, value := range set {
		check, known := viewChecks[key]
		if !known {
			return invalid("%q is not a property of a whiteboard", key)
		}
		if err := check(value); err != nil {
			return invalid("%q: %v", key, err)
		}
		next[key] = value
	}
	s.View = next
	return nil
}
