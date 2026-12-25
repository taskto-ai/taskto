package scene

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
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
	maxAlt      = 2000
)

type check func(json.RawMessage) error

var (
	idForm    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	colorForm = regexp.MustCompile(`^(?:[A-Za-z]{1,32}|#[0-9A-Fa-f]{3,8}|(?:rgb|hsl)a?\([0-9.,%\s/]{1,64}\))$`)

	linkForm = regexp.MustCompile(`^(?:[hH][tT][tT][pP][sS]?://[^/?#\\]|[mM][aA][iI][lL][tT][oO]:[^/])`)

	imageForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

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
		"image": {
			"fileId":     isMatch(imageForm, "the id of an image on this server"),
			"status":     isOneOf("saved"),
			"scale":      isScale,
			"crop":       orNull(isCrop),
			"customData": isDescription,
		},
	}
	anyChecks = everyCheck()

	required = map[string][]string{
		"":         {"id", "type", "x", "y", "width", "height"},
		"line":     {"points"},
		"arrow":    {"points"},
		"freedraw": {"points"},
		"text":     {"text"},
		"image":    {"fileId"},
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

func fieldsOf(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, invalid("an element is an object")
	}
	described := stringOf(fields["type"]) == "image" && fields["customData"] != nil && !isNull(fields["customData"])
	description := fields["customData"]
	for _, key := range notKept {
		delete(fields, key)
	}
	if described {
		alt, err := pick(description, altKeys)
		if err != nil {
			return nil, err
		}
		fields["customData"] = alt
	}
	return fields, nil
}

func parseElement(raw json.RawMessage) (Element, error) {
	fields, err := fieldsOf(raw)
	if err != nil {
		return Element{}, err
	}
	return elementOf(fields)
}

func readElement(raw json.RawMessage) (Element, error) {
	fields, err := fieldsOf(raw)
	if err == nil {
		err = onlyKnown(fields)
	}
	if err != nil {
		return Element{}, err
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
	out, err := Marshal(fields)
	if err != nil {
		return Element{}, invalid("an element is not valid JSON")
	}
	if len(out) > MaxElementBytes {
		return Element{}, limit("an element of a whiteboard is at most %d bytes", MaxElementBytes)
	}
	fill := fillOf(kind, fields)
	if fill > MaxFill {
		return Element{}, limit("the fill of a %s takes too many strokes to draw", kind)
	}
	words := stringOf(fields["originalText"])
	if words == "" {
		words = stringOf(fields["text"])
	}
	if words == "" {
		words = stringOf(fields["name"])
	}
	if kind == "image" {
		words = altOf(fields["customData"])
	}
	return Element{id: stringOf(fields["id"]), index: stringOf(fields["index"]), words: words, fill: fill,
		image: stringOf(fields["fileId"]), raw: out}, nil
}

type draftElement struct {
	fields map[string]json.RawMessage
	bound  []bound
	rebind bool
}

func (e Element) edit() (*draftElement, error) {
	d := &draftElement{}
	return d, json.Unmarshal(e.raw, &d.fields)
}

func (d *draftElement) change(set map[string]json.RawMessage, bind *Bind) error {
	for key, value := range set {
		d.fields[key] = value
	}
	if bind == nil {
		return nil
	}
	if !d.rebind {
		if current := d.fields["boundElements"]; current != nil {
			if err := json.Unmarshal(current, &d.bound); err != nil {
				return err
			}
		}
		d.rebind = true
	}
	var err error
	d.bound, err = bind.on(d.bound)
	return err
}

func (d *draftElement) finish() (Element, error) {
	if d.rebind {
		list, err := Marshal(append([]bound{}, d.bound...))
		if err != nil {
			return Element{}, err
		}
		d.fields["boundElements"] = list
	}
	return elementOf(d.fields)
}

func checkSet(set map[string]json.RawMessage) error {
	for key, value := range set {
		c, known := anyChecks[key]
		if !known || key == "id" || key == "type" || key == "isDeleted" || key == "boundElements" || key == "fileId" {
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

func (b *Bind) on(list []bound) ([]bound, error) {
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
	return list, nil
}

func strict(raw json.RawMessage, into any) error {
	if json.Unmarshal(raw, into) != nil {
		return errKind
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
	err := strict(raw, &v)
	return v, err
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
	unseen := func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || r == '\ufeff' }
	return len(s) <= maxLink && linkForm.MatchString(s) && !strings.ContainsFunc(s, unseen)
}

func isRoundness(raw json.RawMessage) error {
	r, err := object(raw, roundKeys...)
	if err != nil {
		return err
	}
	kind, err := value[int](r["type"])
	if err != nil || kind < 1 || kind > 3 {
		return errors.New("a roundness out of range")
	}
	if size, given := r["value"]; given {
		return orNull(isNumber(-maxNumber, maxNumber))(size)
	}
	return nil
}

func boundOf(raw json.RawMessage) (bound, error) {
	fields, err := object(raw, boundKeys...)
	b := bound{ID: stringOf(fields["id"]), Type: stringOf(fields["type"])}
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
	b, err := object(raw, bindingKeys...)
	if err != nil {
		return err
	}
	if err := isID(b["elementId"]); err != nil {
		return err
	}
	for key, c := range map[string]check{"focus": isNumber(-maxNumber, maxNumber), "gap": isNumber(-maxNumber, maxNumber), "fixedPoint": orNull(isPoint)} {
		if part, given := b[key]; given {
			if err := c(part); err != nil {
				return err
			}
		}
	}
	return nil
}

func numbers[T any](raw json.RawMessage) (T, error) {
	if bytes.Contains(raw, []byte("null")) {
		var none T
		return none, errors.New("a number can't be null")
	}
	return value[T](raw)
}

func isPoint(raw json.RawMessage) error {
	p, err := numbers[[]float64](raw)
	if err == nil && (len(p) != 2 || math.Abs(p[0]) > maxNumber || math.Abs(p[1]) > maxNumber) {
		err = errors.New("a point is two numbers in range")
	}
	return err
}

func isPoints(raw json.RawMessage) error {
	points, err := numbers[[][]float64](raw)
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
	list, err := numbers[[]float64](raw)
	if err == nil && (len(list) > maxPoints || slices.ContainsFunc(list, func(n float64) bool { return n < 0 || n > 1 })) {
		err = errors.New("a pressure is between 0 and 1")
	}
	return err
}

func isSegments(raw json.RawMessage) error {
	list, err := value[[]json.RawMessage](raw)
	if err != nil {
		return err
	}
	if len(list) > maxSegments {
		return fmt.Errorf("at most %d", maxSegments)
	}
	for _, one := range list {
		s, err := object(one, segmentKeys...)
		if err != nil {
			return err
		}
		if at, err := value[int](s["index"]); err != nil || at < 0 || at > maxPoints || isPoint(s["start"]) != nil || isPoint(s["end"]) != nil {
			return errors.New("not a segment")
		}
	}
	return nil
}

func isScale(raw json.RawMessage) error {
	s, err := numbers[[]float64](raw)
	if err == nil && (len(s) != 2 || math.Abs(s[0]) != 1 || math.Abs(s[1]) != 1) {
		err = errors.New("a scale is 1 or -1 each way")
	}
	return err
}

func isCrop(raw json.RawMessage) error {
	c, err := object(raw, cropKeys...)
	if err != nil {
		return err
	}
	for _, key := range cropKeys {
		least := 0.0
		if key != "x" && key != "y" {
			least = math.SmallestNonzeroFloat64
		}
		if err := isNumber(least, maxNumber)(c[key]); err != nil {
			return errors.New("a crop out of range")
		}
	}
	return nil
}

func isDescription(raw json.RawMessage) error {
	d, err := object(raw, altKeys...)
	if err != nil {
		return err
	}
	if alt, given := d["alt"]; given {
		return isText(maxAlt)(alt)
	}
	return nil
}

func altOf(raw json.RawMessage) string {
	var d struct {
		Alt string `json:"alt"`
	}
	if raw == nil || json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return d.Alt
}
