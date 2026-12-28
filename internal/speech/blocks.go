package speech

import (
	"cmp"
	"regexp"
	"strings"
	"unicode"
)

const maxBlockDepth = 16

var (
	fenceRe   = regexp.MustCompile("^ {0,3}(?:(`{3,})([^`]*)|(~{3,})(.*))$")
	headingRe = regexp.MustCompile(`^ {0,3}#{1,6}(?:[ \t]|$)`)
	lineRe    = regexp.MustCompile(`^ {0,3}(?:(?:-[ \t]*){3,}|(?:\*[ \t]*){3,}|(?:_[ \t]*){3,})$`)
	quoteRe   = regexp.MustCompile(`^ {0,3}> ?`)
	itemRe    = regexp.MustCompile(`^( *)([-*+]|\d{1,9}[.)])([ \t]+|$)`)
	setextRe  = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	indentRe  = regexp.MustCompile(`^(?: {4}| {0,3}\t)`)
	columnsRe = regexp.MustCompile(`^\s*(?:\|\s*)?:?-+:?\s*(?:\|\s*:?-+:?\s*)*(?:\|\s*)?$`)
)

const (
	maxColumns  = 64
	markedWords = "[^ \\t\\n`*_~[\\]\\\\<](?:[^\\n`*_~[\\]\\\\<]*[^ \\t\\n`*_~[\\]\\\\<])?"
)

var (
	closedSpanRe = regexp.MustCompile("(^|[ \\t\\n(])(?:`[^`\\n]+`|\\*\\*" + markedWords + "\\*\\*|__" + markedWords + "__|~~" + markedWords +
		"~~|\\*" + markedWords + "\\*|_" + markedWords + "_)([ \\t\\n.,:;!?)]|$)")
	undecidedRe = regexp.MustCompile("[`*_[\\]\\\\<]|~~")
)

type row struct {
	text, written string
	lazy          bool
}

func joinRows(rows []row) string {
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = r.text
	}
	return strings.Join(lines, "\n")
}

func isBlank(line string) bool { return strings.TrimSpace(line) == "" }

func startsBlock(line string) bool {
	return fenceRe.MatchString(line) || headingRe.MatchString(line) || lineRe.MatchString(line) ||
		quoteRe.MatchString(line) || itemRe.MatchString(line)
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeftFunc(line, unicode.IsSpace))
}

type codeOmitter struct {
	code, drawing, page string
	view                func(source string) string
	finder              *drawingFinder
	out                 []string
}

func omitCode(s, code, drawing, page string, view func(source string) string) string {
	lines := strings.Split(s, "\n")
	rows := make([]row, len(lines))
	for i, line := range lines {
		rows[i] = row{text: line, written: line}
	}
	o := &codeOmitter{code: code, drawing: drawing, page: page, view: view, finder: newDrawingFinder(s, lines)}
	o.blocks(rows, 0)
	return strings.Join(o.out, "\n")
}

func (o *codeOmitter) omit(said string) { o.out = append(o.out, "", said, "") }

func (o *codeOmitter) keep(rows ...row) {
	for _, r := range rows {
		o.out = append(o.out, strings.ReplaceAll(r.written, "\x00", ""))
	}
}

func (o *codeOmitter) drawingAt(at, depth int, before []row) (next int, found bool) {
	if depth > 0 {
		return 0, false
	}
	return o.finder.at(at, before)
}

func (o *codeOmitter) blocks(rows []row, depth int) {
	if depth > maxBlockDepth {
		o.omit(o.code)
		return
	}
	for i := 0; i < len(rows); {
		line := rows[i].text
		if isBlank(line) {
			o.keep(rows[i])
			i++
			continue
		}
		if depth == 0 {
			if next, found := o.finder.pageAt(i); found {
				o.omit(o.page)
				i = next
				continue
			}
		}
		if next, found := o.drawingAt(i, depth, nil); found {
			o.omit(o.drawing)
			i = next
			continue
		}
		switch {
		case fenceRe.MatchString(line):
			i = o.fence(rows, i)
		case headingRe.MatchString(line) || lineRe.MatchString(line):
			o.keep(rows[i])
			i++
		case quoteRe.MatchString(line):
			i = o.quote(rows, i, depth)
		case indentRe.MatchString(line):
			for i < len(rows) && (isBlank(rows[i].text) || indentRe.MatchString(rows[i].text)) {
				i++
			}
			o.omit(o.code)
		case itemRe.MatchString(line):
			i = o.list(rows, i, depth)
		case tableAt(rows, i):
			i = o.table(rows, i)
		default:
			i = o.paragraph(rows, i, depth)
		}
	}
}

func (o *codeOmitter) fence(rows []row, i int) int {
	match := fenceRe.FindStringSubmatch(rows[i].text)
	run, info := match[1]+match[3], match[2]+match[4]
	i++
	start := i
	for i < len(rows) && !closesFence(rows[i].text, run) {
		i++
	}
	said := o.code
	switch {
	case isDrawingFence(info, rows[start:i]):
		said = o.drawing
	case i < len(rows) && isPageFence(info):
		said = o.page
	case i < len(rows) && isViewFence(info):
		said = cmp.Or(o.view(joinRows(rows[start:i])), o.code)
	}
	o.omit(said)
	return i + 1
}

func closesFence(line, run string) bool {
	trimmed := strings.TrimLeft(line, " ")
	rest := strings.TrimLeft(trimmed, run[:1])
	return len(line)-len(trimmed) <= 3 && len(trimmed)-len(rest) >= len(run) && strings.Trim(rest, " \t") == ""
}

func isViewFence(info string) bool {
	words := strings.Fields(info)
	return len(words) > 0 && strings.EqualFold(words[0], viewLang)
}

func isDrawingFence(info string, body []row) bool {
	words := strings.Fields(info)
	if len(words) == 0 {
		return false
	}
	if strings.EqualFold(words[0], "svg") {
		return true
	}
	if !strings.EqualFold(words[0], "xml") {
		return false
	}
	_, isSVG := svgRoot(joinRows(body), 0, false)
	return isSVG
}

func (o *codeOmitter) quote(rows []row, i, depth int) int {
	var body []row
	for ; i < len(rows) && !isBlank(rows[i].text); i++ {
		r := rows[i]
		mark := quoteRe.FindString(r.text)
		if mark == "" && startsBlock(r.text) {
			break
		}
		body = append(body, row{text: r.text[len(mark):], written: r.written, lazy: mark == ""})
	}
	o.blocks(body, depth+1)
	return i
}

func (o *codeOmitter) list(rows []row, i, depth int) int {
	first := itemRe.FindStringSubmatch(rows[i].text)
	indent, ordered := len(first[1]), first[2][0] >= '0' && first[2][0] <= '9'
	for i < len(rows) {
		next := i
		for next < len(rows) && isBlank(rows[next].text) {
			next++
		}
		if next > i && next < len(rows) {
			if m := itemRe.FindStringSubmatch(rows[next].text); m != nil && len(m[1]) == indent {
				o.keep(rows[i:next]...)
				i = next
			}
		}
		m := itemRe.FindStringSubmatch(rows[i].text)
		if m == nil || len(m[1]) != indent || (m[2][0] >= '0' && m[2][0] <= '9') != ordered {
			break
		}
		width := len(m[0])
		body := []row{{text: rows[i].text[width:], written: rows[i].written}}
		for i++; i < len(rows); i++ {
			r := rows[i]
			if isBlank(r.text) {
				if i+1 == len(rows) || isBlank(rows[i+1].text) || indentOf(rows[i+1].text) <= indent {
					break
				}
				body = append(body, row{written: r.written})
				continue
			}
			own := indentOf(r.text)
			if own <= indent && startsBlock(r.text) {
				break
			}
			if own > indent {
				r.text = r.text[min(own, width):]
				r.lazy = false
			} else {
				r.lazy = true
			}
			body = append(body, r)
		}
		o.blocks(body, depth+1)
	}
	return i
}

func columns(line string) int {
	line = strings.TrimPrefix(strings.TrimSpace(line), "|")
	if strings.HasSuffix(line, "|") && !strings.HasSuffix(line, `\|`) {
		line = line[:len(line)-1]
	}
	return min(maxColumns, 1+strings.Count(line, "|")-strings.Count(line, `\|`))
}

func tableAt(rows []row, i int) bool {
	return strings.Contains(rows[i].text, "|") && i+1 < len(rows) &&
		columnsRe.MatchString(rows[i+1].text) && columns(rows[i+1].text) == columns(rows[i].text)
}

func (o *codeOmitter) table(rows []row, i int) int {
	start := i
	for i += 2; i < len(rows) && strings.Contains(rows[i].text, "|") && !startsBlock(rows[i].text); i++ {
	}
	o.keep(rows[start:i]...)
	return i
}

func (o *codeOmitter) paragraph(rows []row, i, depth int) int {
	start := i
	for i++; i < len(rows) && !isBlank(rows[i].text); i++ {
		line := rows[i].text
		if !rows[i].lazy && setextRe.MatchString(line) {
			i++
			break
		}
		if !indentRe.MatchString(line) && (startsBlock(line) || tableAt(rows, i)) {
			break
		}
		if _, found := o.drawingAt(i, depth, rows[start:i]); found {
			break
		}
	}
	o.keep(rows[start:i]...)
	return i
}

func mayLeaveSpanOpen(s string) bool {
	once := closedSpanRe.ReplaceAllString(s, "$1$2")
	return undecidedRe.MatchString(closedSpanRe.ReplaceAllString(once, "$1$2"))
}
