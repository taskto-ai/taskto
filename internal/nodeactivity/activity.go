package nodeactivity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Kind string

const (
	Turn     Kind = "turn"
	Job      Kind = "job"
	SignIn   Kind = "sign_in"
	Terminal Kind = "terminal"
	Browser  Kind = "browser"
	Model    Kind = "model"
)

var kinds = []Kind{Turn, Job, SignIn, Terminal, Browser, Model}

const (
	MaxItems = 32
	MaxLine  = 4096
	prefix   = "taskto-activity "
)

var nameShape = regexp.MustCompile(`^[a-z_]{0,16}$`)

type Item struct {
	Kind  Kind   `json:"kind"`
	Name  string `json:"name,omitempty"`
	Since int64  `json:"since,omitempty"`
}

type Report struct {
	Paused  bool   `json:"paused"`
	Running []Item `json:"running"`
}

func At(kind Kind, name string, since time.Time) Item {
	item := Item{Kind: kind, Name: name}
	if !since.IsZero() {
		item.Since = since.UnixMilli()
	}
	return item
}

func (i Item) Valid() bool {
	return slices.Contains(kinds, i.Kind) && nameShape.MatchString(i.Name) && i.Since >= 0
}

func Valid(running []Item) bool {
	return len(running) <= MaxItems && !slices.ContainsFunc(running, func(i Item) bool { return !i.Valid() })
}

func New(paused bool, running []Item) Report {
	kept := slices.DeleteFunc(slices.Clone(running), func(i Item) bool { return !i.Valid() })
	slices.SortStableFunc(kept, func(a, b Item) int {
		if order := slices.Index(kinds, a.Kind) - slices.Index(kinds, b.Kind); order != 0 {
			return order
		}
		if a.Since != b.Since {
			if a.Since < b.Since {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return Report{Paused: paused, Running: append([]Item{}, kept[:min(len(kept), MaxItems)]...)}
}

func (r Report) Line() ([]byte, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(prefix), data...), '\n'), nil
}

func Parse(line string) (Report, bool) {
	text, found := strings.CutPrefix(line, prefix)
	if !found || len(line) > MaxLine {
		return Report{}, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	var r Report
	if dec.Decode(&r) != nil || !Valid(r.Running) {
		return Report{}, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Report{}, false
	}
	return r, true
}
