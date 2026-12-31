package memory

import (
	_ "embed"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

const (
	nonJoiner      = '\u200C'
	joiner         = '\u200D'
	emojiSelector  = '\uFE0F'
	skinTones      = `[\x{1F3FB}-\x{1F3FF}]`
	viramaClass    = 9
	emojiSeparator = "\u25A1"
)

//go:embed emoji.txt
var emojiSequences string

var hiddenInEmoji = sync.OnceValue(func() *regexp.Regexp {
	lines := strings.Fields(strings.ReplaceAll(strings.TrimSpace(emojiSequences), " ", ","))
	for i, line := range lines {
		lines[i] = emojiPattern(strings.Split(line, ","))
	}
	all := regexp.MustCompile(strings.Join(lines, "|"))
	all.Longest()
	return all
})

func emojiPattern(points []string) string {
	selector := strconv.FormatInt(emojiSelector, 16)
	var b strings.Builder
	for i, point := range points {
		if i > 0 && strings.EqualFold(point, selector) {
			continue
		}
		b.WriteString(`\x{` + point + `}`)
		switch {
		case i+2 < len(points) && strings.EqualFold(points[i+1], selector) && points[i+2] == "20E3":
			b.WriteString(`\x{` + selector + `}`)
		case i+1 < len(points) && strings.EqualFold(points[i+1], selector):
			b.WriteString(`(?:\x{` + selector + `}|` + skinTones + `)`)
		case i == len(points)-1 || points[i+1] == "200D":
			b.WriteString(skinTones + `?`)
		}
	}
	return b.String()
}

var viramaScripts = []*unicode.RangeTable{
	unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya,
	unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala,
}

func isVirama(r rune) bool {
	return unicode.In(r, viramaScripts...) && norm.NFC.PropertiesString(string(r)).CCC() == viramaClass
}

func letterBefore(runes []rune, i int) rune {
	for i--; i >= 0; i-- {
		if !unicode.Is(unicode.Mn, runes[i]) {
			return runes[i]
		}
	}
	return 0
}

func arabicLetter(r rune) bool { return unicode.IsLetter(r) && unicode.Is(unicode.Arabic, r) }

func indicLetter(r rune) bool { return unicode.IsLetter(r) && unicode.In(r, viramaScripts...) }

func shapesItsWord(runes []rune, i int) bool {
	if i == 0 {
		return false
	}
	var next rune
	if i+1 < len(runes) {
		next = runes[i+1]
	}
	before := runes[i-1]
	switch runes[i] {
	case joiner:
		return isVirama(before) || indicLetter(before) && isVirama(next)
	case nonJoiner:
		if isVirama(before) {
			return indicLetter(next)
		}
		return before != nonJoiner && before != joiner && arabicLetter(letterBefore(runes, i)) && arabicLetter(next)
	}
	return false
}

func visibleWhole(text string) bool {
	runes := []rune(hiddenInEmoji().ReplaceAllLiteralString(text, emojiSeparator))
	for i, r := range runes {
		if !seenInItsPlace(runes, i) || !readable(r) && !shapesItsWord(runes, i) {
			return false
		}
	}
	return true
}
