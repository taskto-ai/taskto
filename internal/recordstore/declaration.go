package recordstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
)

var types = []Type{String, Number, Integer, Boolean, Date, DateTime, Ref, List}

const (
	MaxFields     = 200
	maxSafeNumber = 1<<53 - 1
	maxExponent   = 400
)

type Field struct {
	Type      Type            `json:"type"`
	Items     *Field          `json:"items,omitempty"`
	Required  bool            `json:"required,omitempty"`
	Min       *float64        `json:"min,omitempty"`
	Max       *float64        `json:"max,omitempty"`
	Default   json.RawMessage `json:"default,omitempty"`
	WriteOnly bool            `json:"writeOnly,omitempty"`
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
)

type Error struct {
	Field  string
	Reason Reason
}

func (e *Error) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("record collection: %s", e.Reason)
	}
	return fmt.Sprintf("record collection: field %q: %s", e.Field, e.Reason)
}

func refuse(field string, r Reason) error { return &Error{Field: field, Reason: r} }

var (
	namePattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	reservedNames = []string{"constructor", "prototype", "id", "items", "draft"}
)

func checkName(name string) error {
	if !namePattern.MatchString(name) {
		return refuse(name, BadName)
	}
	if slices.Contains(reservedNames, name) {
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
	if err := json.Unmarshal(data, &raw); err != nil {
		return refuse("", BadDeclaration)
	}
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

func (f Field) counted() bool { return f.Type == String || f.Type == List }

func (d Declaration) Check() error {
	if d.Scope != access.ScopeOwn && d.Scope != access.ScopeAll {
		return refuse("", BadScope)
	}
	if len(d.Fields) > MaxFields {
		return refuse("", TooManyFields)
	}
	for _, name := range sortedNames(d.Fields) {
		if err := checkName(name); err != nil {
			return err
		}
		if err := d.Fields[name].check(name); err != nil {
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
		if it.Type == List || it.Required || it.WriteOnly || it.Default != nil {
			return refuse(name, BadItems)
		}
		if err := it.check(name); err != nil {
			return err
		}
	}
	if err := f.checkLimits(name); err != nil {
		return err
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

var errValue = errors.New("record collection: the value does not fit its field")

func (f Field) CheckValue(v any) error {
	n, size := 0.0, false
	switch f.Type {
	case String:
		s, ok := v.(string)
		if !ok {
			return errValue
		}
		n, size = float64(utf8.RuneCountInString(s)), true
	case Number, Integer, Ref:
		x, ok := numberValue(v, f.Type != Number)
		if !ok || (f.Type == Ref && x < 1) {
			return errValue
		}
		n, size = x, true
	case Boolean:
		if _, ok := v.(bool); !ok {
			return errValue
		}
	case Date, DateTime:
		if !validTime(f.Type, v) {
			return errValue
		}
	case List:
		items, ok := v.([]any)
		if !ok || f.Items == nil {
			return errValue
		}
		for _, it := range items {
			if err := f.Items.CheckValue(it); err != nil {
				return err
			}
		}
		n, size = float64(len(items)), true
	default:
		return errValue
	}
	if size && ((f.Min != nil && n < *f.Min) || (f.Max != nil && n > *f.Max)) {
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
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

func sortedNames(m map[string]Field) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}
