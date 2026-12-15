package recordstore

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func TestARefPointsAtARecordTheCallerReads(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	shared, private := w.at(w.shared, 0), w.at(w.alicePrivate, 0)
	w.collection(w.alice, shared, "people", bills(access.ScopeOwn))
	w.collection(w.alice, shared, "tasks", decl(access.ScopeAll, map[string]Field{
		"owner":  {Type: Ref},
		"others": {Type: List, Items: &Field{Type: Ref}},
	}))
	w.collection(w.alice, private, "mine", bills(access.ScopeAll))
	theirs := w.add(w.carol, shared, "people", map[string]any{"number": "C"})
	ours := w.add(w.alice, shared, "people", map[string]any{"number": "A"})
	elsewhere := w.add(w.alice, private, "mine", map[string]any{"number": "P"})
	records := w.svc.Records()
	for _, tc := range []struct {
		name   string
		fields map[string]any
	}{
		{"a missing record", map[string]any{"owner": 999999}},
		{"a record the caller can't read", map[string]any{"owner": theirs.ID}},
		{"a record of another space", map[string]any{"owner": elsewhere.ID}},
		{"one unreadable record in a list", map[string]any{"others": []any{ours.ID, theirs.ID}}},
	} {
		_, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "tasks", tc.fields, "")
		field := "owner"
		if _, list := tc.fields["others"]; list {
			field = "others"
		}
		wantReason(t, err, field, BadRef)
	}
	if n := w.scalar(`SELECT count(*) FROM records r JOIN record_collections c ON c.id = r.collection_id WHERE c.name = 'tasks'`); n != 0 {
		t.Fatalf("tasks stored with a bad ref: %d", n)
	}
	r, err := records.Create(ctx, Actor{ID: w.alice, Via: ViaAPI}, shared, "tasks", map[string]any{"owner": ours.ID, "others": []any{ours.ID}}, "")
	if err != nil || fmt.Sprint(r.Data["owner"]) != fmt.Sprint(ours.ID) {
		t.Fatalf("a ref to a record the caller reads: %+v, %v", r, err)
	}
	if _, err := records.Create(ctx, Actor{ID: w.carol, Via: ViaAPI}, shared, "tasks", map[string]any{"owner": theirs.ID}, ""); err != nil {
		t.Fatalf("a ref to the caller's own record: %v", err)
	}
}

func TestAClientKeyIsMeasuredInBytes(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	if _, err := w.svc.Records().Create(context.Background(), Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "A"}, "\x00key"); err != nil {
		t.Fatalf("a key that starts with a NUL byte: %v", err)
	}
	if _, err := w.svc.Records().Create(context.Background(), Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "B"}, strings.Repeat("€", 42)); err != nil {
		t.Fatalf("a key of 42 three-byte characters, 126 bytes: %v", err)
	}
	_, err := w.svc.Records().Create(context.Background(), Actor{ID: w.alice, Via: ViaAPI}, at, "invoices", map[string]any{"number": "C"}, strings.Repeat("€", 43))
	wantReason(t, err, "", BadClientKey)
}

func TestTheMetadataSortsCannotBeDeclared(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"created_at", "updated_at"} {
		_, err := w.svc.Declare(context.Background(), w.alice, w.at(w.shared, 0), "x"+name[:1], decl(access.ScopeAll, map[string]Field{name: {Type: Number}}))
		wantReason(t, err, name, ReservedName)
	}
}

func TestAnUndeclaredSortIsAnUnknownField(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	_, err := w.list(w.alice, at, "invoices", Query{Sort: "secret"})
	wantReason(t, err, "secret", UnknownField)
	_, err = w.list(w.alice, at, "invoices", Query{Sort: "tags"})
	wantReason(t, err, "tags", BadSort)
	for _, name := range []string{"id", "created_at", "updated_at"} {
		_, err = w.list(w.alice, at, "invoices", Query{Filters: []Filter{{Field: name, Op: "exists", Value: true}}})
		wantReason(t, err, name, UnknownField)
		if _, err := w.list(w.alice, at, "invoices", Query{Sort: name}); err != nil {
			t.Fatalf("a sort by %s: %v", name, err)
		}
	}
}

func TestACursorKeepsARealSortKey(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "invoices", bills(access.ScopeAll))
	for _, n := range []string{"A", "B", "C"} {
		w.add(w.alice, at, "invoices", map[string]any{"number": n, "total": json.Number("1234567890123456800.0")})
	}
	for _, desc := range []bool{false, true} {
		q := Query{Sort: "total", Desc: desc, Limit: 1}
		var got []string
		for range 6 {
			p, err := w.list(w.alice, at, "invoices", q)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, numbers(p)...)
			if p.Next == "" {
				break
			}
			q.Cursor = p.Next
		}
		want := "[A B C]"
		if desc {
			want = "[C B A]"
		}
		if fmt.Sprint(got) != want {
			t.Errorf("desc %v: %v; want %s", desc, got, want)
		}
	}
}

func TestDatetimesCompareAsInstants(t *testing.T) {
	w := newWorld(t)
	at := w.at(w.shared, 0)
	w.collection(w.alice, at, "events", decl(access.ScopeAll, map[string]Field{
		"name": {Type: String},
		"at":   {Type: DateTime},
	}))
	w.add(w.alice, at, "events", map[string]any{"name": "offset", "at": "2026-06-01T12:00:00+02:00"})
	w.add(w.alice, at, "events", map[string]any{"name": "fraction", "at": "2026-06-01T10:30:00.5Z"})
	w.add(w.alice, at, "events", map[string]any{"name": "late", "at": "2026-06-01T10:30:00Z"})
	names := func(p Page) string {
		var out []string
		for _, r := range p.Records {
			out = append(out, fmt.Sprint(r.Data["name"]))
		}
		return fmt.Sprint(out)
	}
	p, err := w.list(w.alice, at, "events", Query{Filters: []Filter{{Field: "at", Op: "<", Value: "2026-06-01T11:00:00Z"}}, Sort: "at"})
	if err != nil || names(p) != "[offset late fraction]" {
		t.Fatalf("by instant: %s, %v", names(p), err)
	}
	p, err = w.list(w.alice, at, "events", Query{Filters: []Filter{{Field: "at", Op: "=", Value: "2026-06-01T08:00:00-02:00"}}})
	if err != nil || names(p) != "[offset]" {
		t.Fatalf("the same instant in another offset: %s, %v", names(p), err)
	}
	if p.Records[0].Data["at"] != "2026-06-01T10:00:00.000000000Z" {
		t.Fatalf("stored as %v", p.Records[0].Data["at"])
	}
}

func TestADatetimeStaysWithinFourDigitYears(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	at := w.at(w.shared, 0)
	fields := map[string]Field{"at": {Type: DateTime}, "ats": {Type: List, Items: &Field{Type: DateTime}}}
	w.collection(w.alice, at, "events", decl(access.ScopeAll, fields))
	records := w.svc.Records()
	alice := Actor{ID: w.alice, Via: ViaAPI}
	for _, v := range []string{"9999-12-31T23:59:59.999999999Z", "9999-12-31T22:59:59.999999999-01:00", "0000-01-01T00:00:00Z", "0000-01-01T01:00:00+01:00"} {
		if _, err := records.Create(ctx, alice, at, "events", map[string]any{"at": v, "ats": []any{v}}, ""); err != nil {
			t.Errorf("the last valid instant %s: %v", v, err)
		}
	}
	for _, v := range []string{"9999-12-31T23:30:00-01:00", "0000-01-01T00:30:00+01:00"} {
		_, err := records.Create(ctx, alice, at, "events", map[string]any{"at": v}, "")
		wantReason(t, err, "at", BadValue)
		_, err = records.Create(ctx, alice, at, "events", map[string]any{"ats": []any{"2026-01-01T00:00:00Z", v}}, "")
		wantReason(t, err, "ats", BadValue)
		r := w.add(w.alice, at, "events", map[string]any{"at": "2026-01-01T00:00:00Z"})
		_, err = records.Update(ctx, alice, at, "events", r.ID, r.Version, map[string]any{"at": v})
		wantReason(t, err, "at", BadValue)
		_, err = w.list(w.alice, at, "events", Query{Filters: []Filter{{Field: "at", Op: "<", Value: v}}})
		wantReason(t, err, "at", BadFilter)
		_, err = w.svc.Declare(ctx, w.alice, at, "later", decl(access.ScopeAll, map[string]Field{"at": {Type: DateTime, Default: json.RawMessage(`"` + v + `"`)}}))
		wantReason(t, err, "at", BadDefault)
	}
}
