package apps

import (
	"errors"
	"slices"

	"taskto.ai/taskto/internal/apierr"
)

func (d Definition) completedFields() map[string]bool {
	completed := map[string]bool{}
	for _, a := range d.Actions {
		for _, e := range a.Effects {
			if e.Kind == EffectSendMessage && e.SentAtField != "" {
				completed[e.SentAtField] = true
			}
		}
	}
	return completed
}

func (d Definition) checkInboundWrites() error {
	completed := d.completedFields()
	for _, slot := range sortedKeys(d.Integrations) {
		for _, event := range sortedKeys(d.Integrations[slot].On) {
			for field := range d.Integrations[slot].On[event].Set {
				if completed[field] {
					return invalidf("integrations: %q: on %q: set names %q, which only the send that records it writes", slot, event, field)
				}
			}
		}
	}
	return nil
}

func (d Definition) checkWrites(fields map[string]Field) error {
	if err := d.checkInboundWrites(); err != nil {
		return err
	}
	completed := d.completedFields()
	for name, a := range d.Actions {
		if a.Writes == nil {
			continue
		}
		if a.Kind != ActionInsert && a.Kind != ActionUpdate {
			return invalidf("actions: %q: only an insert or an update has writes", name)
		}
		if len(a.Writes) == 0 {
			return invalidf("actions: %q: writes names at least one field", name)
		}
		seen := map[string]bool{}
		for _, field := range a.Writes {
			if _, ok := fields[field]; !ok {
				return invalidf("actions: %q: writes names %q, which is not a field", name, field)
			}
			if fields[field].calculated() {
				return invalidf("actions: %q: writes names %q, which the server works out", name, field)
			}
			if seen[field] {
				return invalidf("actions: %q: writes names %q twice", name, field)
			}
			if completed[field] {
				return invalidf("actions: %q: writes names %q, which only the send that records it writes", name, field)
			}
			seen[field] = true
		}
	}
	return nil
}

func (a Action) mayWrite(context map[string]any) error {
	if a.Writes == nil {
		return nil
	}
	for field := range context {
		if field != "id" && !slices.Contains(a.Writes, field) {
			return invalidAs(apierr.CodeAppActionFieldOutsideScope, apierr.Params{"field": field}, "this action changes only %v, not %s", a.Writes, field)
		}
	}
	return nil
}

func sameWrites(a, b Action) bool {
	if (a.Writes == nil) != (b.Writes == nil) || len(a.Writes) != len(b.Writes) {
		return false
	}
	for _, field := range a.Writes {
		if !slices.Contains(b.Writes, field) {
			return false
		}
	}
	return true
}

func refusedForScope(err error) bool {
	var invalid *invalidError
	return errors.As(err, &invalid) && invalid.code == apierr.CodeAppActionFieldOutsideScope
}
