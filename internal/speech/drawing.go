package speech

import (
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxOpening = 4000
	maxCut     = 8
)

var notes = [...][2]string{{"<?", "?>"}, {"<!--", "-->"}, {"<![CDATA[", "]]>"}, {"<!DOCTYPE", ">"}}

var wordElements = map[string]bool{
	"text": true, "tspan": true, "textPath": true, "title": true, "desc": true,
	"style": true, "script": true, "metadata": true, "foreignObject": true,
}

func isSpace(c byte) bool {
	return c == ' ' || c >= '\t' && c <= '\r'
}

func skipSpace(s string, at int) int {
	for at < len(s) && isSpace(s[at]) {
		at++
	}
	return at
}

func endsName(c byte) bool {
	return isSpace(c) || strings.IndexByte("=>/\"'<", c) >= 0
}

func startsName(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

func unitsOf(c byte) int {
	switch {
	case c >= 0xf0:
		return 2
	case utf8.RuneStart(c):
		return 1
	}
	return 0
}

func units(s string) int {
	n := 0
	for i := range len(s) {
		n += unitsOf(s[i])
	}
	return n
}

func afterUnits(s string, from, count int) int {
	at := from
	for at < len(s) && (count > 0 || !utf8.RuneStart(s[at])) {
		count -= unitsOf(s[at])
		at++
	}
	return at
}

func noteAt(s string, at int) (opening, closing string) {
	for _, note := range notes {
		if strings.HasPrefix(s[at:], note[0]) {
			return note[0], note[1]
		}
	}
	return "", ""
}

func isIndentedLine(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	indent := len(line) - len(trimmed)
	return indent >= 4 || strings.HasPrefix(trimmed, "\t")
}

func svgRoot(s string, from int, inMarkdown bool) (at int, isSVG bool) {
	used, before := 0, from
	for {
		at = skipSpace(s, before)
		used += at - before
		newline := strings.LastIndexByte(s[before:at], '\n')
		if used > maxOpening || inMarkdown && newline >= 0 && isIndentedLine(s[before+newline+1:at]) {
			return at, false
		}
		if rest, found := strings.CutPrefix(s[at:], "<svg"); found && rest != "" {
			return at, isSpace(rest[0]) || rest[0] == '>' || rest[0] == '/'
		}
		opening, closing := noteAt(s, at)
		if opening == "" || opening == "<![CDATA[" {
			return at, false
		}
		left := maxOpening - used
		window := s[at:min(len(s), at+left*utf8.UTFMax)]
		length := -1
		if len(window) >= len(opening) {
			length = strings.Index(window[len(opening):], closing)
		}
		if length >= 0 {
			length += len(opening) + len(closing)
			used += units(window[:length])
		}
		if length < 0 || used > maxOpening {
			return afterUnits(s, at, left), false
		}
		before = at + length
	}
}

type opening struct {
	end           int
	whole, cut    bool
	hasAttributes bool
	emptyLineAt   int
}

func openingOf(s string, from int) opening {
	const (
		name = iota
		moreName
		equals
		value
	)
	expects, used, lineEnd := name, len("<svg"), -1
	var quote byte
	hasLess := false
	read := opening{emptyLineAt: -1}
	stop := func(at int) opening {
		read.end = at
		return read
	}
	wrong := func(at int) opening {
		if read.emptyLineAt >= 0 {
			read.cut = true
			at = read.emptyLineAt
		}
		return stop(at)
	}
	for at := from + len("<svg"); at < len(s); at++ {
		c := s[at]
		if used >= maxOpening && utf8.RuneStart(c) {
			return wrong(at)
		}
		used += unitsOf(c)
		if c == '\n' {
			if lineEnd >= 0 {
				if read.emptyLineAt < 0 {
					read.emptyLineAt = lineEnd
				}
				if quote == 0 || hasLess {
					return wrong(at)
				}
			}
			lineEnd = at
		} else if !isSpace(c) {
			lineEnd = -1
		}
		switch {
		case quote != 0:
			switch c {
			case quote:
				quote = 0
			case '<':
				if read.emptyLineAt >= 0 {
					return wrong(at)
				}
				hasLess = true
			}
		case isSpace(c):
			if expects == moreName {
				expects = equals
			}
		case expects == name:
			if c == '>' {
				read.whole = true
				return stop(at + 1)
			}
			if endsName(c) {
				return wrong(at)
			}
			expects = moreName
		case expects == value:
			if c != '"' && c != '\'' {
				return wrong(at)
			}
			quote, hasLess = c, false
			read.hasAttributes = true
			expects = name
		case c == '=':
			expects = value
		case expects == equals || endsName(c):
			return wrong(at)
		}
	}
	read.cut = true
	return stop(len(s))
}

type tag struct {
	name        string
	step        int
	note        bool
	emptyLineAt int
}

type tagEnd int

const (
	tagWhole tagEnd = iota
	tagUnfinished
	tagBlank
	tagWords
)

func readTag(s string, from int) (read tag, at int, end tagEnd) {
	read.emptyLineAt = -1
	if open, closing := noteAt(s, from); open != "" {
		read.note = true
		length := strings.Index(s[from+2:], closing)
		if length < 0 {
			return read, len(s), tagUnfinished
		}
		return read, from + 2 + length + len(closing), tagWhole
	}
	start := from + 1
	read.step = 1
	if start < len(s) && s[start] == '/' {
		read.step = -1
		start++
	}
	if start == len(s) || slices.ContainsFunc(notes[:], func(note [2]string) bool { return strings.HasPrefix(note[0], s[from:]) }) {
		read.note = true
		return read, len(s), tagUnfinished
	}
	if !startsName(s[start]) {
		return read, from, tagWords
	}
	lineEnd := -1
	var quote byte
	hasLess := false
	for at = start; at < len(s); at++ {
		c := s[at]
		if c == '\n' {
			if lineEnd >= 0 {
				if read.emptyLineAt < 0 {
					read.emptyLineAt = lineEnd
				}
				if quote == 0 || hasLess {
					return read, read.emptyLineAt, tagBlank
				}
			}
			lineEnd = at
		} else if !isSpace(c) {
			lineEnd = -1
		}
		switch {
		case quote != 0:
			switch c {
			case quote:
				quote = 0
			case '<':
				if read.emptyLineAt >= 0 {
					return read, read.emptyLineAt, tagBlank
				}
				hasLess = true
			}
		case c == '"' || c == '\'':
			quote, hasLess = c, false
		case c == '<':
			read.note = true
			return read, at, tagWhole
		case c == '>':
			name := start
			for !endsName(s[name]) {
				name++
			}
			read.name = s[start:name]
			if read.step > 0 && s[at-1] == '/' {
				read.step = 0
			}
			return read, at + 1, tagWhole
		}
	}
	return read, len(s), tagUnfinished
}

func emptyLineAfter(s string, from int) int {
	lineEnd := -1
	for at := from; at < len(s); at++ {
		if s[at] == '\n' {
			if lineEnd >= 0 {
				return lineEnd
			}
			lineEnd = at
		} else if !isSpace(s[at]) {
			lineEnd = -1
		}
	}
	return len(s)
}

type found struct {
	end       int
	isDrawing bool
	cut       bool
}

func findDrawing(s string, from int) found {
	at, isSVG := svgRoot(s, from, true)
	if !isSVG {
		if at < len(s) {
			return found{end: max(at, from+1)}
		}
		return found{end: emptyLineAfter(s, from), cut: true}
	}
	open := openingOf(s, at)
	switch {
	case open.cut && open.end == len(s):
		return found{end: emptyLineAfter(s, from), isDrawing: open.hasAttributes, cut: true}
	case !open.whole:
		return found{end: open.end, isDrawing: open.cut && open.hasAttributes}
	}
	at = open.end
	emptyLineAt := open.emptyLineAt
	written, depth, words, wordsFrom, draws := at, 1, 0, 0, false
	unfinished := func(isDrawing bool) found {
		start := written
		if words > 0 {
			start = wordsFrom
		}
		end := emptyLineAt
		if end < 0 {
			end = emptyLineAfter(s, start)
		}
		return found{end: end, isDrawing: isDrawing || draws || open.hasAttributes, cut: true}
	}
	for {
		next := skipSpace(s, at)
		if words > 0 {
			next = len(s)
			if less := strings.IndexByte(s[at:], '<'); less >= 0 {
				next = at + less
			}
		}
		if next == len(s) {
			return unfinished(false)
		}
		read, end, state := tag{emptyLineAt: -1}, next, tagWords
		if s[next] == '<' {
			read, end, state = readTag(s, next)
		}
		if emptyLineAt < 0 && state != tagUnfinished {
			emptyLineAt = read.emptyLineAt
		}
		switch state {
		case tagUnfinished:
			return unfinished(!read.note)
		case tagBlank:
			return found{end: emptyLineAt, isDrawing: true, cut: true}
		case tagWords:
			if words > 0 {
				at = next + 1
				continue
			}
			if emptyLineAt >= 0 {
				return found{end: emptyLineAt, isDrawing: true, cut: true}
			}
			if draws && strings.Contains(s[written:next], "\n") {
				return found{end: written, isDrawing: true}
			}
			return found{end: next}
		}
		at, written = end, end
		if read.note {
			continue
		}
		draws = draws || read.step >= 0
		if wordElements[read.name] {
			if words == 0 {
				wordsFrom = at
			}
			words = max(0, words+read.step)
		}
		if read.name == "svg" {
			depth += read.step
		}
		if depth > 0 {
			continue
		}
		rest := at
		for rest < len(s) && (s[rest] == ' ' || s[rest] == '\t') {
			rest++
		}
		if !draws || rest < len(s) && s[rest] != '\n' {
			return found{end: rest}
		}
		return found{end: at, isDrawing: true}
	}
}

type drawingFinder struct {
	text       string
	starts     []int
	textBefore int
	cut        int
	asked      int
	next       int
	found      bool
}

func newDrawingFinder(text string, lines []string) *drawingFinder {
	f := &drawingFinder{text: text, starts: make([]int, len(lines)), asked: -1}
	start := 0
	for i, line := range lines {
		f.starts[i] = start
		start += len(line) + 1
	}
	return f
}

func (f *drawingFinder) at(line int, before []row) (next int, isDrawing bool) {
	if line < f.textBefore || line == f.asked {
		return f.next, line == f.asked && f.found
	}
	start := f.starts[line]
	trimmed := strings.TrimLeft(f.text[start:], " ")
	if len(f.text)-start-len(trimmed) > 3 || !strings.HasPrefix(trimmed, "<") {
		return 0, false
	}
	read := findDrawing(f.text, start)
	if read.cut {
		f.cut++
	}
	f.asked, f.found, f.next = line, read.isDrawing, line+1
	if f.cut > maxCut {
		f.found, f.textBefore = false, len(f.starts)
		return 0, false
	}
	for f.next < len(f.starts) && f.starts[f.next] < read.end {
		f.next++
	}
	if f.found && len(before) > 0 && mayLeaveSpanOpen(joinRows(before)) {
		f.found = false
		for f.next < len(f.starts) && !f.blank(f.next) {
			f.next++
		}
	}
	if !f.found {
		f.textBefore = f.next
	}
	return f.next, f.found
}

func (f *drawingFinder) blank(line int) bool {
	rest, _, _ := strings.Cut(f.text[f.starts[line]:], "\n")
	return isBlank(rest)
}
