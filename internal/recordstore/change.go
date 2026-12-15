package recordstore

import (
	"context"
	"database/sql"
	"maps"
	"slices"

	"taskto.ai/taskto/internal/access"
)

type stored struct {
	Declaration
	Removed map[string]Field `json:"removed,omitempty"`
}

func (old stored) change(next Declaration, app bool) (stored, error) {
	if err := next.checkIn(app); err != nil {
		return stored{}, err
	}
	if old.Scope == access.ScopeOwn && next.Scope == access.ScopeAll {
		return stored{}, refuse("", ScopeWidened)
	}
	removed := maps.Clone(old.Removed)
	if removed == nil {
		removed = map[string]Field{}
	}
	for _, name := range sortedNames(next.Fields) {
		f := next.Fields[name]
		was, kept := old.Fields[name]
		gone, back := removed[name]
		switch {
		case kept:
			if err := keeps(name, was, f); err != nil {
				return stored{}, err
			}
		case back && !sameType(gone, f):
			return stored{}, refuse(name, NotErased)
		case f.Required:
			return stored{}, refuse(name, RequiredAdded)
		case back:
			if err := keeps(name, gone, f); err != nil {
				return stored{}, err
			}
			delete(removed, name)
		}
	}
	for name, f := range old.Fields {
		if _, still := next.Fields[name]; !still {
			removed[name] = f
		}
	}
	return stored{Declaration: next, Removed: removed}.tidy(), nil
}

func (old stored) replaced(ctx context.Context, tx *sql.Tx, collection int64, next Declaration, app bool) (stored, error) {
	if err := next.checkIn(app); err != nil {
		return stored{}, err
	}
	removed := maps.Clone(old.Removed)
	if removed == nil {
		removed = map[string]Field{}
	}
	maps.Copy(removed, old.Fields)
	for _, name := range sortedNames(next.Fields) {
		was, known := removed[name]
		delete(removed, name)
		if known && keeps(name, was, next.Fields[name]) != nil {
			if err := eraseValues(ctx, tx, collection, name); err != nil {
				return stored{}, err
			}
		}
	}
	return stored{Declaration: next, Removed: removed}.tidy(), nil
}

func (old stored) erase(field string) (stored, error) {
	if _, ok := old.Removed[field]; !ok {
		return stored{}, refuse(field, NotRemoved)
	}
	removed := maps.Clone(old.Removed)
	delete(removed, field)
	return stored{Declaration: old.Declaration, Removed: removed}.tidy(), nil
}

func (s stored) tidy() stored {
	if len(s.Removed) == 0 {
		s.Removed = nil
	}
	return s
}

func keeps(name string, was, f Field) error {
	switch {
	case !sameType(was, f):
		return refuse(name, Retyped)
	case f.Required && !was.Required:
		return refuse(name, NewlyRequired)
	case narrower(was, f) || (was.Items != nil && f.Items != nil && narrower(*was.Items, *f.Items)):
		return refuse(name, NarrowerLimit)
	case was.WriteOnly && !f.WriteOnly:
		return refuse(name, WriteOnlyRevealed)
	}
	return nil
}

func sameType(a, b Field) bool {
	if a.Type != b.Type {
		return false
	}
	return a.Items == nil || b.Items == nil || a.Items.Type == b.Items.Type
}

func narrower(was, f Field) bool {
	wasMin, least := was.Min, f.Min
	if f.counted() {
		wasMin, least = orZero(wasMin), orZero(least)
	}
	return (least != nil && (wasMin == nil || *least > *wasMin)) ||
		(f.Max != nil && (was.Max == nil || *f.Max < *was.Max)) || narrowedOptions(was, f)
}

func narrowedOptions(was, f Field) bool {
	if f.Options == nil {
		return false
	}
	if was.Options == nil {
		return true
	}
	return slices.ContainsFunc(was.Options, func(o string) bool { return !slices.Contains(f.Options, o) })
}

func orZero(l *float64) *float64 {
	if l == nil {
		return new(float64)
	}
	return l
}
