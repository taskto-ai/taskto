package serversettings

import (
	"context"
	"errors"
	"strings"
	"testing"
)

var instanceLimits = []string{"max_concurrent_turns", "max_open_streams", "search_max_documents"}

type limitSink struct{ got []int }

func (l *limitSink) SetLimit(n int)        { l.got = append(l.got, n) }
func (l *limitSink) SetMaxDocuments(n int) { l.got = append(l.got, n) }

func (w *world) limitEvent(name string) string {
	w.t.Helper()
	var details string
	err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed' AND details LIKE ? ORDER BY id DESC LIMIT 1`, `%"`+name+`"%`).Scan(&details)
	if err != nil {
		w.t.Fatalf("no audit row for %s: %v", name, err)
	}
	return details
}

func TestEachInstanceLimitIsOffByDefaultAndTheOperatorsChangeIsAuditedWithTheValues(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	for _, name := range instanceLimits {
		item := find(t, s, name)
		if item.Value != "off" || !item.Editable || item.RestartRequired || item.Source != SourceDefault {
			t.Fatalf("%s by default: %+v", name, item)
		}
		before := w.events()
		if err := s.Update(ctx, w.op, []Change{Set(name, "40")}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w.events() != before+1 {
			t.Fatalf("%s: the change recorded %d audit rows, want 1", name, w.events()-before)
		}
		details := w.limitEvent(name)
		for _, want := range []string{`"from":"off"`, `"to":"40"`, `"setting":"` + name + `"`} {
			if !strings.Contains(details, want) {
				t.Fatalf("%s: audit details %s lack %s", name, details, want)
			}
		}
		if got := find(t, s, name); got.Value != "40" || got.Source != SourceScreen {
			t.Fatalf("%s after saving: %+v", name, got)
		}
		if err := s.Update(ctx, w.op, []Change{Set(name, "off")}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := find(t, s, name); got.Value != "off" {
			t.Fatalf("%s after turning it off: %+v", name, got)
		}
	}
}

func TestARefusedInstanceLimitChangeRecordsNothing(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	for _, name := range instanceLimits {
		for _, bad := range []string{"0", "-1", "abc", "1.5", "100000001", "99999999999999999999", ""} {
			rows, events := w.rows(), w.events()
			err := s.Update(ctx, w.op, []Change{Set(name, bad)})
			var e *Error
			if !errors.As(err, &e) || e.Kind != KindInvalid {
				t.Fatalf("%s=%q: %v, want an invalid value", name, bad, err)
			}
			if w.rows() != rows || w.events() != events {
				t.Fatalf("%s=%q: a refused change wrote a row or an audit event", name, bad)
			}
		}
		for _, who := range []int64{w.admin, w.member} {
			rows, events := w.rows(), w.events()
			if err := s.Update(ctx, who, []Change{Set(name, "10")}); !errors.Is(err, ErrNotOperator) {
				t.Fatalf("%s by user %d: %v, want the operator-only refusal", name, who, err)
			}
			if w.rows() != rows || w.events() != events {
				t.Fatalf("%s: a refused change by user %d wrote a row or an audit event", name, who)
			}
		}
	}
}

func TestAHostPinnedInstanceLimitCannotBeChangedFromTheScreen(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-max-concurrent-turns", "12"}, nil))
	if got := find(t, s, "max_concurrent_turns"); got.Value != "12" || got.Editable || got.Source != SourceHost {
		t.Fatalf("%+v", got)
	}
	rows, events := w.rows(), w.events()
	wantKind(t, s.Update(context.Background(), w.op, []Change{Set("max_concurrent_turns", "5")}), KindPinned)
	if w.rows() != rows || w.events() != events {
		t.Fatal("a pinned limit was written or audited")
	}
}

func TestASavedInstanceLimitReachesItsConsumerAndOffReachesItAsZero(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	turns, streams, search := &limitSink{}, &limitSink{}, &limitSink{}
	s.BindLive(Consumers{Turns: turns, Streams: streams, Search: search})
	ctx := context.Background()
	for _, change := range []Change{Set("max_concurrent_turns", "8"), Set("max_open_streams", "300"), Set("search_max_documents", "50000")} {
		if err := s.Update(ctx, w.op, []Change{change}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Update(ctx, w.op, []Change{Set("max_concurrent_turns", "off")}); err != nil {
		t.Fatal(err)
	}
	last := func(l *limitSink) int { return l.got[len(l.got)-1] }
	if last(turns) != 0 || last(streams) != 300 || last(search) != 50000 {
		t.Fatalf("consumers heard turns %v, streams %v, search %v", turns.got, streams.got, search.got)
	}
	if err := s.Update(ctx, w.op, []Change{Clear("max_open_streams")}); err != nil {
		t.Fatal(err)
	}
	if last(streams) != 0 {
		t.Fatalf("a cleared limit must be off again, streams heard %v", streams.got)
	}
}
