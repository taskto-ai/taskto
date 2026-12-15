package recordstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
)

type Type string

const (
	String   Type = "string"
	Number   Type = "number"
	Integer  Type = "integer"
	Boolean  Type = "boolean"
	Date     Type = "date"
	DateTime Type = "datetime"
	Ref      Type = "ref"
	List     Type = "list"
	Time     Type = "time"

	Attachment Type = "attachment"
	Location   Type = "location"
	Signature  Type = "signature"
)

var (
	types        = []Type{String, Number, Integer, Boolean, Date, DateTime, Ref, List, Time, Attachment, Location, Signature}
	managedTypes = []Type{Attachment, Location, Signature}
	appNames     = []string{"constructor", "prototype", "created_at", "updated_at"}
)

const (
	MaxFields     = 200
	maxSafeNumber = 1<<53 - 1
	maxExponent   = 400
	MaxOptions    = 200
	maxOption     = 200
)

type Field struct {
	Type      Type            `json:"type"`
	Items     *Field          `json:"items,omitempty"`
	Required  bool            `json:"required,omitempty"`
	Min       *float64        `json:"min,omitempty"`
	Max       *float64        `json:"max,omitempty"`
	Default   json.RawMessage `json:"default,omitempty" apitypes:"json"`
	WriteOnly bool            `json:"writeOnly,omitempty"`
	Options   []string        `json:"options,omitempty"`
}

type Declaration struct {
	Fields map[string]Field `json:"fields"`
	Scope  access.Scope     `json:"scope"`
}

type Reason string

const (
	BadDeclaration    Reason = "bad_declaration"
	BadName           Reason = "bad_name"
	ReservedName      Reason = "reserved_name"
	BadType           Reason = "bad_type"
	BadItems          Reason = "bad_items"
	BadLimit          Reason = "bad_limit"
	BadDefault        Reason = "bad_default"
	BadScope          Reason = "bad_scope"
	TooManyFields     Reason = "too_many_fields"
	Retyped           Reason = "retyped"
	NewlyRequired     Reason = "newly_required"
	RequiredAdded     Reason = "required_added"
	NarrowerLimit     Reason = "narrower_limit"
	WriteOnlyRevealed Reason = "write_only_revealed"
	ScopeWidened      Reason = "scope_widened"
	NotErased         Reason = "not_erased"
	NotRemoved        Reason = "not_removed"
	BadOptions        Reason = "bad_options"
	AppOnly           Reason = "app_only"
	ManagedField      Reason = "managed_field"
)

type Error struct {
	Field  string
	Reason Reason
}

func (e *Error) Error() string {
	return fmt.Sprintf("record collection: field %q: %s", e.Field, e.Reason)
}

func refuse(field string, r Reason) error { return &Error{Field: field, Reason: r} }

var (
	namePattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	reservedNames = []string{"constructor", "prototype", "id", "items", "draft", "created_at", "updated_at"}
)

func checkName(name string) error { return checkFieldName(name, false) }

func checkFieldName(name string, app bool) error {
	if !namePattern.MatchString(name) {
		return refuse(name, BadName)
	}
	if slices.Contains(reservedNames, name) && (!app || !slices.Contains(appNames, name)) {
		return refuse(name, ReservedName)
	}
	return nil
}

func ParseDeclaration(data []byte) (Declaration, error) {
	var d Declaration
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Declaration{}, refuse("", BadDeclaration)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Declaration{}, refuse("", BadDeclaration)
	}
	if err := d.Check(); err != nil {
		return Declaration{}, err
	}
	return d, wholeLimits(data, d)
}

type rawLimits struct {
	Items *rawLimits   `json:"items"`
	Min   *json.Number `json:"min"`
	Max   *json.Number `json:"max"`
}

func wholeLimits(data []byte, d Declaration) error {
	var raw struct {
		Fields map[string]rawLimits `json:"fields"`
	}
	_ = json.Unmarshal(data, &raw)
	for _, name := range sortedNames(d.Fields) {
		f, r := d.Fields[name], raw.Fields[name]
		if !f.wholeLimits(r) || (f.Items != nil && r.Items != nil && !f.Items.wholeLimits(*r.Items)) {
			return refuse(name, BadLimit)
		}
	}
	return nil
}

func (f Field) wholeLimits(r rawLimits) bool {
	if !f.counted() && f.Type != Integer {
		return true
	}
	for _, n := range []*json.Number{r.Min, r.Max} {
		if n != nil {
			if _, ok := wholeNumber(*n); !ok {
				return false
			}
		}
	}
	return true
}

func wholeNumber(n json.Number) (float64, bool) {
	s := string(n)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		exp, err := strconv.Atoi(s[i+1:])
		if err != nil || exp > maxExponent || exp < -maxExponent {
			return 0, false
		}
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || !r.IsInt() || r.Num().CmpAbs(big.NewInt(maxSafeNumber)) > 0 {
		return 0, false
	}
	return float64(r.Num().Int64()), true
}

func (f Field) counted() bool { return f.Type == String || f.Type == List || f.Type == Attachment }

func (f Field) managed() bool { return slices.Contains(managedTypes, f.Type) }

func (d Declaration) Check() error { return d.checkIn(false) }

func (d Declaration) checkIn(app bool) error {
	if d.Scope != access.ScopeOwn && d.Scope != access.ScopeAll {
		return refuse("", BadScope)
	}
	if len(d.Fields) > MaxFields {
		return refuse("", TooManyFields)
	}
	for _, name := range sortedNames(d.Fields) {
		if err := checkFieldName(name, app); err != nil {
			return err
		}
		f := d.Fields[name]
		if f.managed() && !app {
			return refuse(name, AppOnly)
		}
		if err := f.check(name); err != nil {
			return err
		}
	}
	return nil
}

func (f Field) check(name string) error {
	if !slices.Contains(types, f.Type) {
		return refuse(name, BadType)
	}
	if (f.Type == List) != (f.Items != nil) {
		return refuse(name, BadItems)
	}
	if f.Items != nil {
		it := *f.Items
		if it.Type == List || it.managed() || it.Required || it.WriteOnly || it.Default != nil {
			return refuse(name, BadItems)
		}
		if err := it.check(name); err != nil {
			return err
		}
	}
	if err := f.checkLimits(name); err != nil {
		return err
	}
	if err := f.checkOptions(name); err != nil {
		return err
	}
	if f.managed() && (f.Default != nil || f.WriteOnly) {
		return refuse(name, BadType)
	}
	if f.Default == nil {
		return nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(f.Default))
	dec.UseNumber()
	if f.WriteOnly || dec.Decode(&v) != nil || f.CheckValue(v) != nil {
		return refuse(name, BadDefault)
	}
	return nil
}

func (f Field) checkLimits(name string) error {
	if f.Min == nil && f.Max == nil {
		return nil
	}
	counted := f.counted()
	if !counted && f.Type != Number && f.Type != Integer {
		return refuse(name, BadLimit)
	}
	for _, l := range []*float64{f.Min, f.Max} {
		if l == nil {
			continue
		}
		whole := *l == math.Trunc(*l)
		if math.IsNaN(*l) || math.IsInf(*l, 0) || math.Abs(*l) > maxSafeNumber ||
			((counted || f.Type == Integer) && !whole) || (counted && *l < 0) {
			return refuse(name, BadLimit)
		}
	}
	if f.Min != nil && f.Max != nil && *f.Min > *f.Max {
		return refuse(name, BadLimit)
	}
	return nil
}

func (f Field) checkOptions(name string) error {
	if f.Options == nil {
		return nil
	}
	if f.Type != String || len(f.Options) == 0 || len(f.Options) > MaxOptions {
		return refuse(name, BadOptions)
	}
	seen := map[string]bool{}
	for _, o := range f.Options {
		if n := utf8.RuneCountInString(o); n == 0 || n > maxOption || seen[o] {
			return refuse(name, BadOptions)
		}
		seen[o] = true
	}
	return nil
}

var errValue = errors.New("record collection: the value does not fit its field")

func (f Field) CheckValue(v any) error {
	n, ok := 0.0, false
	switch f.Type {
	case String:
		var s string
		s, ok = v.(string)
		ok = ok && (f.Options == nil || slices.Contains(f.Options, s))
		n = float64(utf8.RuneCountInString(s))
	case Time:
		s, _ := v.(string)
		ok = timePattern.MatchString(s)
	case Signature:
		s, _ := v.(string)
		ok = attachmentID.MatchString(s)
	case Attachment:
		n, ok = attachments(v)
	case Location:
		ok = location(v)
	case Number, Integer, Ref:
		n, ok = numberValue(v, f.Type != Number)
		ok = ok && (f.Type != Ref || n >= 1)
	case Boolean:
		_, ok = v.(bool)
	case Date, DateTime:
		ok = validTime(f.Type, v)
	case List:
		var items []any
		items, ok = v.([]any)
		ok = ok && f.Items != nil
		for _, it := range items {
			ok = ok && f.Items.CheckValue(it) == nil
		}
		n = float64(len(items))
	}
	if !ok || (f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max) {
		return errValue
	}
	return nil
}

func numberValue(v any, whole bool) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !whole || (n == math.Trunc(n) && math.Abs(n) <= maxSafeNumber)
	case json.Number:
		if whole {
			return wholeNumber(n)
		}
		x, err := n.Float64()
		return x, err == nil && !math.IsInf(x, 0)
	}
	return 0, false
}

func validTime(t Type, v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	if t == Date {
		d, err := time.Parse(time.DateOnly, s)
		return err == nil && d.Format(time.DateOnly) == s
	}
	d, err := time.Parse(time.RFC3339Nano, s)
	return err == nil && d.UTC().Year() >= 0 && d.UTC().Year() <= 9999
}

func sortedNames(m map[string]Field) []string { return slices.Sorted(maps.Keys(m)) }
