package scene

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	maxNumber   = 1e7
	maxPoints   = 20_000
	maxLink     = 2048
	maxName     = 200
	maxGroups   = 100
	maxBound    = 1000
	maxInteger  = 1 << 53
	maxSegments = 1000
)

type check func(json.RawMessage) error

var (
	idForm    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	colorForm = regexp.MustCompile(`^(?:[A-Za-z]{1,32}|#[0-9A-Fa-f]{3,8}|(?:rgb|hsl)a?\([0-9.,%\s/]{1,64}\))$`)

	arrowheads = []string{"arrow", "bar", "dot", "circle", "circle_outline", "triangle", "triangle_outline",
		"diamond", "diamond_outline", "crowfoot_one", "crowfoot_many", "crowfoot_one_or_many"}

	commonChecks = map[string]check{
		"id":              isID,
		"type":            isText(32),
		"x":               isNumber(-maxNumber, maxNumber),
		"y":               isNumber(-maxNumber, maxNumber),
		"width":           isNumber(-maxNumber, maxNumber),
		"height":          isNumber(-maxNumber, maxNumber),
		"angle":           isNumber(-1000, 1000),
		"strokeColor":     isColor,
		"backgroundColor": isColor,
		"fillStyle":       isOneOf("hachure", "cross-hatch", "solid", "zigzag"),
		"strokeWidth":     isNumber(0, 100),
		"strokeStyle":     isOneOf("solid", "dashed", "dotted"),
		"roundness":       orNull(isRoundness),
		"roughness":       isNumber(0, 10),
		"opacity":         isNumber(0, 100),
		"seed":            isInteger,
		"version":         isInteger,
		"versionNonce":    isInteger,
		"updated":         isInteger,
		"index":           orNull(isIndex),
		"isDeleted":       isFalse,
		"groupIds":        isIDs,
		"frameId":         orNull(isID),
		"boundElements":   orNull(isBoundList),
		"link":            orNull(isLink),
		"locked":          isBool,
	}
	linearChecks = map[string]check{
		"points":         isPoints,
		"startBinding":   orNull(isBinding),
		"endBinding":     orNull(isBinding),
		"startArrowhead": orNull(isOneOf(arrowheads...)),
		"endArrowhead":   orNull(isOneOf(arrowheads...)),
	}
	typeChecks = map[string]map[string]check{
		"rectangle": {},
		"diamond":   {},
		"ellipse":   {},
		"frame":     {"name": orNull(isText(maxName))},
		"line":      linearChecks,
		"arrow": with(linearChecks, map[string]check{
			"elbowed":        isBool,
			"fixedSegments":  orNull(isSegments),
			"startIsSpecial": orNull(isBool),
			"endIsSpecial":   orNull(isBool),
		}),
		"freedraw": {
			"points":           isPoints,
			"pressures":        isPressures,
			"simulatePressure": isBool,
		},
		"text": {
			"text":          isText(MaxText),
			"originalText":  isText(MaxText),
			"fontSize":      isNumber(1, 10_000),
			"fontFamily":    isInteger,
			"textAlign":     isOneOf("left", "center", "right"),
			"verticalAlign": isOneOf("top", "middle", "bottom"),
			"containerId":   orNull(isID),
			"autoResize":    isBool,
			"lineHeight":    isNumber(0.1, 100),
		},
	}
	anyChecks = everyCheck()

	required = map[string][]string{
		"":         {"id", "type", "x", "y", "width", "height"},
		"line":     {"points"},
		"arrow":    {"points"},
		"freedraw": {"points"},
		"text":     {"text"},
	}
	notKept = []string{"customData", "lastCommittedPoint"}

	viewChecks = map[string]check{
		"viewBackgroundColor": isColor,
		"gridSize":            orNull(isNumber(1, 1000)),
		"gridStep":            isNumber(1, 1000),
		"gridModeEnabled":     isBool,
	}
)

func with(base, more map[string]check) map[string]check {
	out := make(map[string]check, len(base)+len(more))
	for key, c := range base {
		out[key] = c
	}
	for key, c := range more {
		out[key] = c
	}
	return out
}

func everyCheck() map[string]check {
	out := commonChecks
	for _, checks := range typeChecks {
		out = with(out, checks)
	}
	return out
}

func parseElement(raw json.RawMessage) (Element, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return Element{}, invalid("an element is an object")
	}
	for _, key := range notKept {
		delete(fields, key)
	}
	return elementOf(fields)
}

func elementOf(fields map[string]json.RawMessage) (Element, error) {
	kind := stringOf(fields["type"])
	own, known := typeChecks[kind]
	if !known {
		return Element{}, invalid("an element of type %.32q can't be on a whiteboard", kind)
	}
	for _, key := range slices.Concat(required[""], required[kind]) {
		if _, present := fields[key]; !present {
			return Element{}, invalid("a %s needs %q", kind, key)
		}
	}
	for key, value := range fields {
		c, ok := commonChecks[key]
		if !ok {
			c, ok = own[key]
		}
		if !ok {
			return Element{}, invalid("%.64q is not a property of a %s", key, kind)
		}
		if err := c(value); err != nil {
			return Element{}, invalid("%q of a %s: %v", key, kind, err)
		}
	}
	delete(fields, "isDeleted")
	out, err := json.Marshal(fields)
	if err != nil {
		return Element{}, invalid("an element is not valid JSON")
	}
	if len(out) > MaxElementBytes {
		return Element{}, limit("an element of a whiteboard is at most %d bytes", MaxElementBytes)
	}
	words := stringOf(fields["originalText"])
	if words == "" {
		words = stringOf(fields["text"])
	}
	if words == "" {
		words = stringOf(fields["name"])
	}
	return Element{id: stringOf(fields["id"]), index: stringOf(fields["index"]), words: words, raw: out}, nil
}

func (e Element) with(set map[string]json.RawMessage, bind *Bind) (Element, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(e.raw, &fields); err != nil {
		return Element{}, err
	}
	for key, value := range set {
		fields[key] = value
	}
	if bind != nil {
		bound, err := bind.on(fields["boundElements"])
		if err != nil {
			return Element{}, err
		}
		fields["boundElements"] = bound
	}
	return elementOf(fields)
}

func checkSet(set map[string]json.RawMessage) error {
	for key, value := range set {
		c, known := anyChecks[key]
		if !known || key == "id" || key == "type" || key == "isDeleted" || key == "boundElements" {
			return invalid("%.64q can't be changed", key)
		}
		if key == "index" && isNull(value) {
			return invalid("an index can't be null")
		}
		if err := c(value); err != nil {
			return invalid("%q: %v", key, err)
		}
	}
	return nil
}

type bound struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

func (b *Bind) check() error {
	if b == nil {
		return nil
	}
	if len(b.Add)+len(b.Remove) == 0 || len(b.Add)+len(b.Remove) > maxBound {
		return invalid("bind takes up to %d elements to add or remove", maxBound)
	}
	for _, raw := range b.Add {
		if _, err := boundOf(raw); err != nil {
			return invalid("bind: %v", err)
		}
	}
	for _, id := range b.Remove {
		if !idForm.MatchString(id) {
			return invalid("bind: not an element's id")
		}
	}
	return nil
}

func (b *Bind) on(current json.RawMessage) (json.RawMessage, error) {
	var list []bound
	if current != nil {
		if err := json.Unmarshal(current, &list); err != nil {
			return nil, err
		}
	}
	list = slices.DeleteFunc(list, func(x bound) bool { return slices.Contains(b.Remove, x.ID) })
	for _, raw := range b.Add {
		x, err := boundOf(raw)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(list, func(have bound) bool { return have.ID == x.ID }) {
			list = append(list, x)
		}
	}
	if list == nil {
		list = []bound{}
	}
	return json.Marshal(list)
}

func strict(raw json.RawMessage, into any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return errors.New("a value of the wrong kind")
	}
	return nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func stringOf(raw json.RawMessage) string {
	var s string
	if raw == nil || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func orNull(c check) check {
	return func(raw json.RawMessage) error {
		if isNull(raw) {
			return nil
		}
		return c(raw)
	}
}

func value[T any](raw json.RawMessage) (T, error) {
	var v T
	if isNull(raw) {
		return v, errors.New("it can't be null")
	}
	return v, strict(raw, &v)
}

func isNumber(low, high float64) check {
	return func(raw json.RawMessage) error {
		n, err := value[float64](raw)
		if err == nil && (math.IsNaN(n) || n < low || n > high) {
			err = errors.New("a number out of range")
		}
		return err
	}
}

func isInteger(raw json.RawMessage) error {
	n, err := value[int64](raw)
	if err == nil && (n < 0 || n > maxInteger) {
		err = errors.New("a number out of range")
	}
	return err
}

func isBool(raw json.RawMessage) error {
	_, err := value[bool](raw)
	return err
}

func isFalse(raw json.RawMessage) error {
	b, err := value[bool](raw)
	if err == nil && b {
		err = errors.New("send a delete")
	}
	return err
}

func isText(most int) check {
	return func(raw json.RawMessage) error {
		s, err := value[string](raw)
		if err == nil && len(s) > most {
			err = fmt.Errorf("at most %d bytes", most)
		}
		return err
	}
}

func isMatch(form *regexp.Regexp, what string) check {
	return func(raw json.RawMessage) error {
		s, err := value[string](raw)
		if err == nil && !form.MatchString(s) {
			err = errors.New("not " + what)
		}
		return err
	}
}

func isID(raw json.RawMessage) error    { return isMatch(idForm, "an id")(raw) }
func isColor(raw json.RawMessage) error { return isMatch(colorForm, "a color")(raw) }

func isOneOf(allowed ...string) check {
	return func(raw json.RawMessage) error {
		s, err := value[string](raw)
		if err == nil && !slices.Contains(allowed, s) {
			err = errors.New("not one of the values it can have")
		}
		return err
	}
}

func isIDs(raw json.RawMessage) error {
	ids, err := value[[]string](raw)
	if err != nil {
		return err
	}
	if len(ids) > maxGroups || slices.ContainsFunc(ids, func(id string) bool { return !idForm.MatchString(id) }) {
		return errors.New("not a list of ids")
	}
	return nil
}

func isLink(raw json.RawMessage) error {
	s, err := value[string](raw)
	if err != nil {
		return err
	}
	if !SafeLink(s) {
		return errors.New("a link is an http, https or mailto address")
	}
	return nil
}

func SafeLink(s string) bool {
	if s == "" || len(s) > maxLink || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

func isRoundness(raw json.RawMessage) error {
	r, err := value[struct {
		Type  int      `json:"type"`
		Value *float64 `json:"value"`
	}](raw)
	if err == nil && (r.Type < 1 || r.Type > 3 || (r.Value != nil && math.Abs(*r.Value) > maxNumber)) {
		err = errors.New("a roundness out of range")
	}
	return err
}

func boundOf(raw json.RawMessage) (bound, error) {
	b, err := value[bound](raw)
	if err == nil && (!idForm.MatchString(b.ID) || (b.Type != "arrow" && b.Type != "text")) {
		err = errors.New("not a bound element")
	}
	return b, err
}

func isBoundList(raw json.RawMessage) error {
	list, err := value[[]json.RawMessage](raw)
	if err != nil {
		return err
	}
	if len(list) > maxBound {
		return fmt.Errorf("at most %d", maxBound)
	}
	for _, one := range list {
		if _, err := boundOf(one); err != nil {
			return err
		}
	}
	return nil
}

func isBinding(raw json.RawMessage) error {
	b, err := value[struct {
		ElementID  string          `json:"elementId"`
		Focus      float64         `json:"focus"`
		Gap        float64         `json:"gap"`
		FixedPoint json.RawMessage `json:"fixedPoint"`
	}](raw)
	switch {
	case err != nil:
		return err
	case !idForm.MatchString(b.ElementID) || math.Abs(b.Focus) > maxNumber || math.Abs(b.Gap) > maxNumber:
		return errors.New("not a binding")
	case b.FixedPoint != nil && !isNull(b.FixedPoint):
		return isPoint(b.FixedPoint)
	}
	return nil
}

func isPoint(raw json.RawMessage) error {
	p, err := value[[]float64](raw)
	if err == nil && (len(p) != 2 || math.Abs(p[0]) > maxNumber || math.Abs(p[1]) > maxNumber) {
		err = errors.New("a point is two numbers in range")
	}
	return err
}

func isPoints(raw json.RawMessage) error {
	points, err := value[[][]float64](raw)
	if err != nil {
		return err
	}
	if len(points) == 0 || len(points) > maxPoints {
		return fmt.Errorf("between 1 and %d points", maxPoints)
	}
	for _, p := range points {
		if len(p) != 2 || math.Abs(p[0]) > maxNumber || math.Abs(p[1]) > maxNumber {
			return errors.New("a point is two numbers in range")
		}
	}
	return nil
}

func isPressures(raw json.RawMessage) error {
	list, err := value[[]float64](raw)
	if err == nil && (len(list) > maxPoints || slices.ContainsFunc(list, func(n float64) bool { return n < 0 || n > 1 })) {
		err = errors.New("a pressure is between 0 and 1")
	}
	return err
}

func isSegments(raw json.RawMessage) error {
	list, err := value[[]struct {
		Start json.RawMessage `json:"start"`
		End   json.RawMessage `json:"end"`
		Index int             `json:"index"`
	}](raw)
	if err != nil {
		return err
	}
	if len(list) > maxSegments {
		return fmt.Errorf("at most %d", maxSegments)
	}
	for _, s := range list {
		if s.Index < 0 || s.Index > maxPoints || isPoint(s.Start) != nil || isPoint(s.End) != nil {
			return errors.New("not a segment")
		}
	}
	return nil
}
