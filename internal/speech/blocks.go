package speech

import (
	"cmp"
	"regexp"
	"strings"

	"taskto.ai/taskto/internal/mention"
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
	columnsRe = regexp.MustCompile(`^[ \t]*(?:\|[ \t]*)?:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*(?:\|[ \t]*)?$`)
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

type source struct {
	rows     []row
	moreCode func() bool
}

func (s *source) codeAt(i int) bool {
	return i < len(s.rows) || s.moreCode != nil && s.moreCode()
}

func joinRows(rows []row) string {
	lines := make([]string, len(rows))
	for i, r := range rows {
		lines[i] = r.text
	}
	return strings.Join(lines, "\n")
}

func isBlank(line string) bool { return mention.Trim(line) == "" }

func startsBlock(line string) bool {
	return fenceRe.MatchString(line) || headingRe.MatchString(line) || lineRe.MatchString(line) ||
		quoteRe.MatchString(line) || itemRe.MatchString(line)
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " \t\r\v\f"))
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
	o.blocks(&source{rows: rows}, 0)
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

func (o *codeOmitter) blocks(from *source, depth int) {
	if depth > maxBlockDepth {
		o.omit(o.code)
		return
	}
	for i := 0; i < len(from.rows); {
		rows := from.rows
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
		case mention.ReferenceLine(line):
			o.keep(row{})
			i++
		case fenceRe.MatchString(line):
			i = o.fence(from, i)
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
			i = o.list(from, i, depth)
		case tableAt(rows, i):
			i = o.table(rows, i)
		default:
			i = o.paragraph(rows, i, depth)
		}
	}
}

func (o *codeOmitter) fence(from *source, i int) int {
	match := fenceRe.FindStringSubmatch(from.rows[i].text)
	run, info := match[1]+match[3], match[2]+match[4]
	i++
	start := i
	for from.codeAt(i) && !closesFence(from.rows[i].text, run) {
		i++
	}
	rows := from.rows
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
	o.blocks(&source{rows: body}, depth+1)
	return i
}

func (o *codeOmitter) list(from *source, i, depth int) int {
	first := itemRe.FindStringSubmatch(from.rows[i].text)
	indent, ordered := len(first[1]), isOrdered(first[2])
	for i < len(from.rows) {
		next := i
		for next < len(from.rows) && isBlank(from.rows[next].text) {
			next++
		}
		if next > i && next < len(from.rows) {
			if m := itemRe.FindStringSubmatch(from.rows[next].text); m != nil && len(m[1]) == indent {
				o.keep(from.rows[i:next]...)
				i = next
			}
		}
		r := from.rows[i]
		m := itemRe.FindStringSubmatch(r.text)
		if m == nil || len(m[1]) != indent || isOrdered(m[2]) != ordered {
			break
		}
		item := &listItem{from: from, next: i + 1, indent: indent, width: len(m[0])}
		item.body = source{rows: []row{{text: r.text[len(m[0]):], written: r.written}}, moreCode: item.takeCodeAfterGap}
		item.takeRows()
		o.blocks(&item.body, depth+1)
		i = item.next
	}
	return i
}

func isOrdered(mark string) bool { return mark[0] >= '0' && mark[0] <= '9' }

type listItem struct {
	from                *source
	next, indent, width int
	body                source
}

func (t *listItem) takeRows() {
	for ; t.next < len(t.from.rows); t.next++ {
		r := t.from.rows[t.next]
		if isBlank(r.text) {
			after := t.next + 1
			if after == len(t.from.rows) || isBlank(t.from.rows[after].text) || indentOf(t.from.rows[after].text) <= t.indent {
				return
			}
			t.body.rows = append(t.body.rows, row{written: r.written})
			continue
		}
		own := indentOf(r.text)
		if own <= t.indent && startsBlock(r.text) {
			return
		}
		r.lazy = own <= t.indent
		if !r.lazy {
			r.text = r.text[min(own, t.width):]
		}
		t.body.rows = append(t.body.rows, r)
	}
}

func (t *listItem) takeCodeAfterGap() bool {
	if !t.from.codeAt(t.next) {
		return false
	}
	after := t.next
	for after < len(t.from.rows) && isBlank(t.from.rows[after].text) {
		after++
	}
	if after == t.next || after == len(t.from.rows) || indentOf(t.from.rows[after].text) <= t.indent {
		return false
	}
	for ; t.next < after; t.next++ {
		t.body.rows = append(t.body.rows, row{written: t.from.rows[t.next].written})
	}
	t.takeRows()
	return true
}

func columns(line string) int {
	line = strings.TrimPrefix(mention.Trim(line), "|")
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
