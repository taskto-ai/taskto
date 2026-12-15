package recordstore

import (
	"encoding/json"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func num(v float64) *float64 { return &v }

func decl(scope access.Scope, fields map[string]Field) Declaration {
	return Declaration{Fields: fields, Scope: scope}
}

func invoices() stored {
	return stored{Declaration: decl(access.ScopeAll, map[string]Field{
		"number":  {Type: String, Required: true, Max: num(64)},
		"total":   {Type: Number, Min: num(0), Max: num(1000)},
		"amount":  {Type: Number},
		"paid":    {Type: Boolean, Default: json.RawMessage(`false`)},
		"tags":    {Type: List, Items: &Field{Type: String, Max: num(20)}, Max: num(5)},
		"account": {Type: String, WriteOnly: true},
	})}
}

func with(s stored, name string, f *Field) Declaration {
	fields := map[string]Field{}
	for n, v := range s.Fields {
		fields[n] = v
	}
	if f == nil {
		delete(fields, name)
	} else {
		fields[name] = *f
	}
	return decl(s.Scope, fields)
}

func field(s stored, name string, edit func(*Field)) *Field {
	f := s.Fields[name]
	if f.Items != nil {
		it := *f.Items
		f.Items = &it
	}
	edit(&f)
	return &f
}

func wantReason(t *testing.T, err error, field string, r Reason) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Reason != r || e.Field != field {
		t.Fatalf("err = %v; want %s on %q", err, r, field)
	}
}

func TestTheTableOfChanges(t *testing.T) {
	base := invoices()
	removedTotal, err := base.change(with(base, "total", nil), false)
	if err != nil {
		t.Fatal(err)
	}
	removedAccount, err := base.change(with(base, "account", nil), false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		from   stored
		to     Declaration
		field  string
		refuse Reason
	}{
		{"add a field that is not required", base, with(base, "note", &Field{Type: String}), "", ""},
		{"add a required field", base, with(base, "note", &Field{Type: String, Required: true}), "note", RequiredAdded},
		{"remove a field", base, with(base, "total", nil), "", ""},
		{"add back a removed field, same type", removedTotal, with(base, "total", ptr(base.Fields["total"])), "", ""},
		{"add back a removed field, another type", removedTotal, with(base, "total", &Field{Type: String}), "total", NotErased},
		{"add back a removed field as required", removedTotal, with(base, "total", field(base, "total", func(f *Field) { f.Required = true })), "total", RequiredAdded},
		{"add back a removed field with a narrower limit", removedTotal, with(base, "total", field(base, "total", func(f *Field) { f.Max = num(10) })), "total", NarrowerLimit},
		{"change a field's type", base, with(base, "total", &Field{Type: Integer}), "total", Retyped},
		{"change a list's item type", base, with(base, "tags", &Field{Type: List, Items: &Field{Type: Integer}}), "tags", Retyped},
		{"make a field required", base, with(base, "total", field(base, "total", func(f *Field) { f.Required = true })), "total", NewlyRequired},
		{"make a required field optional", base, with(base, "number", field(base, "number", func(f *Field) { f.Required = false })), "", ""},
		{"change a default", base, with(base, "paid", field(base, "paid", func(f *Field) { f.Default = json.RawMessage(`true`) })), "", ""},
		{"widen a limit", base, with(base, "total", field(base, "total", func(f *Field) { f.Max = num(5000); f.Min = nil })), "", ""},
		{"narrow a maximum", base, with(base, "number", field(base, "number", func(f *Field) { f.Max = num(32) })), "number", NarrowerLimit},
		{"raise a minimum", base, with(base, "total", field(base, "total", func(f *Field) { f.Min = num(1) })), "total", NarrowerLimit},
		{"add a limit to a field without one", base, with(base, "account", field(base, "account", func(f *Field) { f.Max = num(30) })), "account", NarrowerLimit},
		{"add a count minimum of zero to a string", base, with(base, "account", field(base, "account", func(f *Field) { f.Min = num(0) })), "", ""},
		{"add a count minimum of zero to a list", base, with(base, "tags", field(base, "tags", func(f *Field) { f.Min = num(0) })), "", ""},
		{"add a count minimum of zero to a list's items", base, with(base, "tags", field(base, "tags", func(f *Field) { f.Items.Min = num(0) })), "", ""},
		{"add a count minimum of one to a string", base, with(base, "account", field(base, "account", func(f *Field) { f.Min = num(1) })), "account", NarrowerLimit},
		{"add a minimum of zero to an unbounded number", base, with(base, "amount", field(base, "amount", func(f *Field) { f.Min = num(0) })), "amount", NarrowerLimit},
		{"add back a removed string with a count minimum of zero", removedAccount, with(base, "account", field(base, "account", func(f *Field) { f.Min = num(0) })), "", ""},
		{"narrow a list item's limit", base, with(base, "tags", field(base, "tags", func(f *Field) { f.Items.Max = num(10) })), "tags", NarrowerLimit},
		{"make a field write-only", base, with(base, "total", field(base, "total", func(f *Field) { f.WriteOnly = true })), "", ""},
		{"make a write-only field readable", base, with(base, "account", field(base, "account", func(f *Field) { f.WriteOnly = false })), "account", WriteOnlyRevealed},
		{"scope all to own", base, decl(access.ScopeOwn, base.Fields), "", ""},
		{"scope own to all", stored{Declaration: decl(access.ScopeOwn, base.Fields)}, decl(access.ScopeAll, base.Fields), "", ScopeWidened},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.from.change(tc.to, false)
			if tc.refuse != "" {
				wantReason(t, err, tc.field, tc.refuse)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Fields) != len(tc.to.Fields) || got.Scope != tc.to.Scope {
				t.Fatalf("got %+v; want %+v", got.Declaration, tc.to)
			}
		})
	}
}

func ptr(f Field) *Field { return &f }

func TestARemovedFieldIsKeptUntilAddedBackOrErased(t *testing.T) {
	base := invoices()
	gone, err := base.change(with(base, "account", nil), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := gone.Removed["account"]; !ok || !gone.Removed["account"].WriteOnly {
		t.Fatalf("removed = %+v; want account kept, still write-only", gone.Removed)
	}
	_, err = gone.change(with(base, "account", &Field{Type: String}), false)
	wantReason(t, err, "account", WriteOnlyRevealed)
	back, err := gone.change(with(base, "account", ptr(base.Fields["account"])), false)
	if err != nil || back.Removed != nil {
		t.Fatalf("added back: %+v, %v; want no removed field left", back.Removed, err)
	}
	if _, err := gone.change(with(base, "account", &Field{Type: Number}), false); err == nil {
		t.Fatal("another type was accepted before the values were erased")
	}
	erased, err := gone.erase("account")
	if err != nil || erased.Removed != nil {
		t.Fatalf("erase: %+v, %v", erased.Removed, err)
	}
	if _, err := erased.change(with(base, "account", &Field{Type: Number}), false); err != nil {
		t.Fatalf("another type after the erase: %v", err)
	}
	_, err = base.erase("number")
	wantReason(t, err, "number", NotRemoved)
	_, err = base.erase("nothing")
	wantReason(t, err, "nothing", NotRemoved)
}

func TestTheDeclarationCheck(t *testing.T) {
	ok := []string{
		`{"scope":"own","fields":{}}`,
		`{"scope":"all","fields":{"a":{"type":"string","min":1,"max":3,"default":"ab"},"b":{"type":"integer","min":-5,"default":2},` +
			`"c":{"type":"number","max":1.5},"d":{"type":"boolean"},"e":{"type":"date","default":"2026-12-14"},` +
			`"f":{"type":"datetime","default":"2026-12-14T10:00:00Z"},"g":{"type":"ref","default":3},` +
			`"h":{"type":"list","items":{"type":"date"},"max":4,"default":["2026-01-01"]},"i":{"type":"string","writeOnly":true}}}`,
	}
	for _, whole := range []string{"1", "1.0", "1e0", "10E-1", "9007199254740991"} {
		ok = append(ok,
			`{"scope":"all","fields":{"a":{"type":"integer","default":`+whole+`,"min":`+whole+`},"b":{"type":"ref","default":`+whole+`},`+
				`"c":{"type":"list","items":{"type":"integer","max":`+whole+`},"max":`+whole+`,"default":[`+whole+`]},"d":{"type":"string","min":`+whole+`}}}`)
	}
	for _, s := range ok {
		if _, err := ParseDeclaration([]byte(s)); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	bad := []struct {
		json, field string
		reason      Reason
	}{
		{`{"scope":"all","fields":{},"extra":1}`, "", BadDeclaration},
		{`{"scope":"all","fields":{}} {}`, "", BadDeclaration},
		{`{"scope":"none","fields":{}}`, "", BadScope},
		{`{"scope":"all","fields":{"A":{"type":"string"}}}`, "A", BadName},
		{`{"scope":"all","fields":{"__proto__":{"type":"string"}}}`, "__proto__", BadName},
		{`{"scope":"all","fields":{"constructor":{"type":"string"}}}`, "constructor", ReservedName},
		{`{"scope":"all","fields":{"prototype":{"type":"string"}}}`, "prototype", ReservedName},
		{`{"scope":"all","fields":{"id":{"type":"string"}}}`, "id", ReservedName},
		{`{"scope":"all","fields":{"items":{"type":"string"}}}`, "items", ReservedName},
		{`{"scope":"all","fields":{"draft":{"type":"string"}}}`, "draft", ReservedName},
		{`{"scope":"all","fields":{"a1234567890123456789012345678901234567890":{"type":"string"}}}`, "a1234567890123456789012345678901234567890", BadName},
		{`{"scope":"all","fields":{"a":{"type":"text"}}}`, "a", BadType},
		{`{"scope":"all","fields":{"a":{"type":"list"}}}`, "a", BadItems},
		{`{"scope":"all","fields":{"a":{"type":"string","items":{"type":"string"}}}}`, "a", BadItems},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"list","items":{"type":"string"}}}}}`, "a", BadItems},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"string","required":true}}}}`, "a", BadItems},
		{`{"scope":"all","fields":{"a":{"type":"boolean","max":1}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"string","max":1.5}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"string","min":-1}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"integer","min":0.5}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"number","min":3,"max":2}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"string","max":2,"default":"abc"}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"integer","default":1.5}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"date","default":"2026-02-30"}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"datetime","default":"yesterday"}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"ref","default":0}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"boolean","default":null}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"integer"},"default":[1,"2"]}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"string","writeOnly":true,"default":"x"}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"integer","default":1.0000000000000001}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"ref","default":1.0000000000000001}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"integer"},"default":[1,1.0000000000000001]}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"integer","default":9007199254740992}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"integer","default":1e-100000000}}}`, "a", BadDefault},
		{`{"scope":"all","fields":{"a":{"type":"integer","min":1.0000000000000001}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"string","max":1.0000000000000001}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"string"},"min":1.0000000000000001}}}`, "a", BadLimit},
		{`{"scope":"all","fields":{"a":{"type":"list","items":{"type":"string","max":2.0000000000000001}}}}`, "a", BadLimit},
	}
	for _, tc := range bad {
		_, err := ParseDeclaration([]byte(tc.json))
		var e *Error
		if !errors.As(err, &e) || e.Reason != tc.reason || e.Field != tc.field {
			t.Errorf("%s = %v; want %s on %q", tc.json, err, tc.reason, tc.field)
		}
	}
	many := map[string]Field{}
	for i := range MaxFields + 1 {
		many[string(rune('a'+i%26))+string(rune('a'+i/26))] = Field{Type: String}
	}
	wantReason(t, decl(access.ScopeAll, many).Check(), "", TooManyFields)
}
