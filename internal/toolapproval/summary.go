package toolapproval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	SummaryBudget = 2048
	MaxShownKeys  = 16
	summaryTail   = 80
	maxValueShare = 200
	minValueShare = 24
	keyShare      = 48
	lineOverhead  = 72
)

var contentKeys = map[string]bool{"content": true, "body": true, "prompt": true, "message": true, "definition": true, "board": true, "context": true}

func Summary(object map[string]json.RawMessage, hash string) (string, bool) {
	if len(object) > MaxShownKeys {
		return "", false
	}
	var scalars, content []string
	for key, raw := range object {
		if isScalar(raw) && !contentKeys[strings.ToLower(key)] {
			scalars = append(scalars, key)
		} else {
			content = append(content, key)
		}
	}
	sort.Strings(scalars)
	sort.Strings(content)
	budget := SummaryBudget - summaryTail
	share := maxValueShare
	if len(scalars) > 0 {
		share = min(max(budget/2/len(scalars)-lineOverhead, minValueShare), maxValueShare)
	}
	var b strings.Builder
	hidden := 0
	cutTarget := false
	line := func(key string, raw json.RawMessage, limit int, whole bool) {
		name, _ := fit(key, keyShare)
		value, cut := shown(raw, limit)
		cutTarget = cutTarget || (whole && cut > 0)
		text := name + ": " + value
		if cut > 0 {
			text += fmt.Sprintf("…(+%d bytes)", cut)
		}
		text += "\n"
		if b.Len()+len(text) > budget {
			hidden += len(raw)
			return
		}
		b.WriteString(text)
	}
	for _, key := range scalars {
		line(key, object[key], share, true)
	}
	for i, key := range content {
		left := budget - b.Len()
		line(key, object[key], max(left/(len(content)-i)-keyShare-lineOverhead, minValueShare), false)
	}
	if cutTarget {
		return "", false
	}
	if hidden > 0 {
		fmt.Fprintf(&b, "(%d more bytes of arguments not shown)\n", hidden)
	}
	b.WriteString("args sha256: " + hash[:8])
	return b.String(), true
}

var cutMark = regexp.MustCompile(`(?m)^(?:[^\n]*…\(\+\d+ bytes\)|\(\d+ more bytes of arguments not shown\))$`)

func Cut(summary string) bool { return cutMark.MatchString(summary) }

func isScalar(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] != '{' && t[0] != '['
}

func shown(raw json.RawMessage, limit int) (string, int) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return fit("?", limit)
	}
	if text, ok := v.(string); ok {
		return fit(text, limit)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return fit("?", limit)
	}
	text := string(out)
	cut := max(len(text)-limit, 0)
	text = text[:len(text)-cut]
	if !isScalar(raw) {
		text = strconv.QuoteToGraphic(text)
	}
	return text, cut
}

func fit(text string, limit int) (string, int) {
	var b strings.Builder
	b.WriteByte('"')
	used := 0
	for _, r := range text {
		piece := strconv.QuoteToGraphic(string(r))
		piece = piece[1 : len(piece)-1]
		if b.Len()-1+len(piece) > limit {
			break
		}
		b.WriteString(piece)
		used += utf8.RuneLen(r)
	}
	b.WriteByte('"')
	return b.String(), len(text) - used
}
