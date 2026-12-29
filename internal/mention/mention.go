package mention

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var mentionPattern = regexp.MustCompile(`@\[[^\]\[\\\n]{1,200}\]\(user:([0-9]{1,18})\)`)

const maxMentions = 20

func Parse(body string) []int64 {
	var ids []int64
	seen := map[int64]bool{}
	for _, m := range mentionPattern.FindAllStringSubmatch(markdownText(body), -1) {
		id, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || id < 1 || seen[id] {
			continue
		}
		seen[id] = true
		if ids = append(ids, id); len(ids) == maxMentions {
			break
		}
	}
	return ids
}

var (
	reFence       = regexp.MustCompile("^ {0,3}(`{3,}[^`]*|~{3,}[^\\n]*)$")
	reHeading     = regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	reQuote       = regexp.MustCompile(`^ {0,3}> ?`)
	reItem        = regexp.MustCompile(`^( *)([-*+]|[0-9]{1,9}[.)])([ \t]+|$)`)
	reTable       = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$`)
	reUnderline   = regexp.MustCompile(`^ {0,3}(?:=+|-+)[ \t]*$`)
	reDigit       = regexp.MustCompile(`[0-9]`)
	linkTail      = regexp.MustCompile(`^(?:[ \t\n\r\f\v]+(?:"[^"]*"|'[^']*'))?[ \t\n\r\f\v]*\)`)
	reReference   = regexp.MustCompile(`^ {0,3}\[[^\]\[\n]+\]:[ \t]*`)
	mentionTarget = regexp.MustCompile(`^\(user:[0-9]{1,18}\)$`)
	autolink      = regexp.MustCompile(`(?i)^<(?:https?://|mailto:)[^\s<>]+>`)
	bareURL       = regexp.MustCompile("(?i)^https?://[^\\s<>\"'`]+")
	urlStart      = regexp.MustCompile(`(?i)^https?://[^/?#]`)
)

const (
	maxMarkdownDepth = 16
	maxTableColumns  = 64
	maxTableRows     = 1000
	maxLinkTarget    = 4096
	linkWhitespace   = " \t\n\r\f\v"
)

func fenceRun(line string) string {
	m := reFence.FindString(line)
	if m == "" {
		return ""
	}
	m = strings.TrimLeft(m, " ")
	i := 0
	for i < len(m) && m[i] == m[0] {
		i++
	}
	return m[:i]
}

func closesFence(line string, ch byte, n int) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 {
		return false
	}
	t = strings.TrimRight(t, " \t")
	return len(t) >= n && strings.Trim(t, string(ch)) == ""
}

func pageSpace(r rune) bool { return r == '\ufeff' || r != '\u0085' && unicode.IsSpace(r) }

func Trim(line string) string { return strings.TrimFunc(line, pageSpace) }

func blankLine(line string) bool { return Trim(line) == "" }

func isRule(line string) bool {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || t == "" || !strings.ContainsRune("-*_", rune(t[0])) {
		return false
	}
	n := 0
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case t[0]:
			n++
		case ' ', '\t':
		default:
			return false
		}
	}
	return n >= 3
}

func ReferenceLine(line string) bool {
	prefix := reReference.FindString(line)
	if prefix == "" || len(prefix) == len(line) {
		return false
	}
	target := "(" + line[len(prefix):] + ")"
	return linkTargetPrefix(target) == target && destinationEnd(target) == len(target)
}

func startsBlock(line string) bool {
	return reFence.MatchString(line) || reHeading.MatchString(line) || isRule(line) || reQuote.MatchString(line) || reItem.MatchString(line)
}

func splitRow(line string) []string {
	row := Trim(line)
	row = strings.TrimPrefix(row, "|")
	if strings.HasSuffix(row, "|") && !strings.HasSuffix(row, "\\|") {
		row = row[:len(row)-1]
	}
	var cells []string
	var cell strings.Builder
	for i := 0; i < len(row); i++ {
		switch {
		case row[i] == '\\' && i+1 < len(row) && row[i+1] == '|':
			cell.WriteByte('|')
			i++
		case row[i] == '|':
			cells = append(cells, strings.TrimSpace(cell.String()))
			cell.Reset()
		default:
			cell.WriteByte(row[i])
		}
	}
	cells = append(cells, strings.TrimSpace(cell.String()))
	return cells[:min(len(cells), maxTableColumns)]
}

func tableAt(lines []string, i int) bool {
	return strings.Contains(lines[i], "|") && i+1 < len(lines) && reTable.MatchString(lines[i+1]) &&
		len(splitRow(lines[i+1])) == len(splitRow(lines[i]))
}

func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " \t\n\r\v\f")) }

func indentedCode(line string) bool {
	trimmed := strings.TrimLeft(line, " ")
	return len(line)-len(trimmed) >= 4 || strings.HasPrefix(trimmed, "\t")
}

type markdownLines struct {
	text     []string
	lazy     map[int]bool
	moreCode func() bool
}

func (l *markdownLines) codeAt(i int) bool {
	return i < len(l.text) || l.moreCode != nil && l.moreCode()
}

func inlineTexts(lines *markdownLines, depth int, out *[]string) {
	if depth > maxMarkdownDepth {
		return
	}
	i := 0
	for i < len(lines.text) {
		line := lines.text[i]
		if blankLine(line) || ReferenceLine(line) || isRule(line) {
			i++
			continue
		}
		if f := fenceRun(line); f != "" {
			i++
			for lines.codeAt(i) && !closesFence(lines.text[i], f[0], len(f)) {
				i++
			}
			i++
			continue
		}
		if h := reHeading.FindStringSubmatch(line); h != nil {
			*out = append(*out, h[2])
			i++
			continue
		}
		if reQuote.MatchString(line) {
			body := &markdownLines{lazy: map[int]bool{}}
			for i < len(lines.text) && !blankLine(lines.text[i]) && (reQuote.MatchString(lines.text[i]) || !startsBlock(lines.text[i])) {
				if !reQuote.MatchString(lines.text[i]) {
					body.lazy[len(body.text)] = true
				}
				body.text = append(body.text, reQuote.ReplaceAllString(lines.text[i], ""))
				i++
			}
			inlineTexts(body, depth+1, out)
			continue
		}
		if indentedCode(line) {
			for i < len(lines.text) && (blankLine(lines.text[i]) || indentedCode(lines.text[i])) {
				i++
			}
			continue
		}
		if reItem.MatchString(line) {
			i = listTexts(lines, i, depth, out)
			continue
		}
		if tableAt(lines.text, i) {
			head := splitRow(line)
			*out = append(*out, head...)
			i += 2
			rows := 0
			for i < len(lines.text) && !blankLine(lines.text[i]) && strings.Contains(lines.text[i], "|") && !startsBlock(lines.text[i]) {
				if rows < maxTableRows {
					cells := splitRow(lines.text[i])
					*out = append(*out, cells[:min(len(cells), len(head))]...)
					rows++
				}
				i++
			}
			continue
		}
		i = paragraphText(lines, i, out)
	}
}

func paragraphText(lines *markdownLines, i int, out *[]string) int {
	var para []string
	for ; i < len(lines.text) && !blankLine(lines.text[i]); i++ {
		line := lines.text[i]
		if len(para) > 0 {
			if !lines.lazy[i] && reUnderline.MatchString(line) {
				i++
				break
			}
			if !indentedCode(line) && (startsBlock(line) || tableAt(lines.text, i)) {
				break
			}
		}
		para = append(para, strings.TrimSpace(line))
	}
	*out = append(*out, strings.Join(para, "\n"))
	return i
}

func listTexts(lines *markdownLines, i, depth int, out *[]string) int {
	first := reItem.FindStringSubmatch(lines.text[i])
	indent, ordered := len(first[1]), reDigit.MatchString(first[2])
	for i < len(lines.text) {
		next := i
		for next < len(lines.text) && blankLine(lines.text[next]) {
			next++
		}
		if next > i && next < len(lines.text) {
			if m := reItem.FindStringSubmatch(lines.text[next]); m != nil && len(m[1]) == indent {
				i = next
			}
		}
		m := reItem.FindStringSubmatch(lines.text[i])
		if m == nil || len(m[1]) != indent || reDigit.MatchString(m[2]) != ordered {
			break
		}
		item := &listItem{from: lines, next: i + 1, indent: indent, width: len(m[0])}
		item.body = markdownLines{text: []string{lines.text[i][len(m[0]):]}, lazy: map[int]bool{}, moreCode: item.takeCodeAfterGap}
		item.takeLines()
		inlineTexts(&item.body, depth+1, out)
		i = item.next
	}
	return i
}

type listItem struct {
	from                *markdownLines
	next, indent, width int
	body                markdownLines
}

func (t *listItem) takeLines() {
	for ; t.next < len(t.from.text); t.next++ {
		line := t.from.text[t.next]
		if blankLine(line) {
			after := t.next + 1
			if after == len(t.from.text) || blankLine(t.from.text[after]) || indentOf(t.from.text[after]) <= t.indent {
				return
			}
			t.body.text = append(t.body.text, "")
			continue
		}
		if own := indentOf(line); own > t.indent {
			line = line[min(own, t.width):]
		} else if startsBlock(line) {
			return
		} else {
			t.body.lazy[len(t.body.text)] = true
		}
		t.body.text = append(t.body.text, line)
	}
}

func (t *listItem) takeCodeAfterGap() bool {
	if !t.from.codeAt(t.next) {
		return false
	}
	after := t.next
	for after < len(t.from.text) && blankLine(t.from.text[after]) {
		after++
	}
	if after == t.next || after == len(t.from.text) || indentOf(t.from.text[after]) <= t.indent {
		return false
	}
	for ; t.next < after; t.next++ {
		t.body.text = append(t.body.text, "")
	}
	t.takeLines()
	return true
}

func markdownText(body string) string {
	var texts []string
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(body), "\n")
	inlineTexts(&markdownLines{text: lines}, 0, &texts)
	for i, t := range texts {
		texts[i] = maskInline(t)
	}
	return strings.Join(texts, "\n")
}

func isEscapable(c byte) bool {
	return c >= 0x21 && c <= 0x2f || c >= 0x3a && c <= 0x40 || c >= 0x5b && c <= 0x60 || c >= 0x7b && c <= 0x7e
}

func linkAt(text string, at int) (dest, end int, ok bool) {
	const maxLabel = 999
	depth := 0
	j := at
	stop := min(len(text), at+maxLabel+2)
	for ; j < stop; j++ {
		if text[j] == '\\' {
			j++
		} else if text[j] == '[' {
			depth++
		} else if text[j] == ']' {
			depth--
			if depth == 0 {
				break
			}
		}
	}
	if j >= stop || j+1 >= len(text) || text[j+1] != '(' {
		return 0, 0, false
	}
	target := linkTargetPrefix(text[j+1:])
	end = destinationEnd(target)
	if end == 0 {
		return 0, 0, false
	}
	return j + 1, j + 1 + end, true
}

func linkTargetPrefix(text string) string {
	if len(text) <= maxLinkTarget {
		return text
	}
	units := 0
	for i, r := range text {
		units++
		if r > 0xffff {
			units++
		}
		if units > maxLinkTarget {
			return text[:i]
		}
	}
	return text
}

func destinationEnd(s string) int {
	i := 1
	for i < len(s) && strings.IndexByte(linkWhitespace, s[i]) >= 0 {
		i++
	}
	depth := 0
	angle := i < len(s) && s[i] == '<'
	if angle {
		i++
	}
	for i < len(s) {
		c := s[i]
		if c == '\\' && i+1 < len(s) && isEscapable(s[i+1]) {
			i += 2
			continue
		}
		if angle {
			if c == '>' {
				i++
				break
			}
			if c == '<' || c == '\n' {
				return 0
			}
		} else {
			if c == '(' {
				depth++
			} else if c == ')' {
				if depth == 0 {
					break
				}
				depth--
			} else if strings.IndexByte(linkWhitespace, c) >= 0 {
				break
			}
		}
		i++
	}
	if depth != 0 || angle && (i == 0 || s[i-1] != '>') {
		return 0
	}
	rest := s[i:]
	m := linkTail.FindString(rest)
	if m == "" {
		return 0
	}
	return i + len(m)
}

func wordBefore(text string, i int) bool {
	if i == 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(text[:i])
	return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r)
}

func bareAddress(text string) string {
	u := bareURL.FindString(text)
	if u == "" {
		return ""
	}
	const trail = ".,;:!?*_~"
	u = strings.TrimRight(u, trail)
	for strings.HasSuffix(u, ")") && strings.Count(u, "(") < strings.Count(u, ")") {
		u = strings.TrimRight(u[:len(u)-1], trail)
	}
	if !urlStart.MatchString(u) {
		return ""
	}
	return u
}

func exactBackticks(text string, size int) int {
	for i := 0; i < len(text); {
		if text[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(text) && text[j] == '`' {
			j++
		}
		if j-i == size {
			return i
		}
		i = j
	}
	return -1
}

func maskInline(text string) string {
	b := []byte(text)
	blankRange := func(from, to int) {
		for k := from; k < to; k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	for i := 0; i < len(b); {
		switch {
		case b[i] == '\\' && i+1 < len(b) && isEscapable(b[i+1]):
			blankRange(i, i+2)
			i += 2
		case b[i] == '`':
			j := i
			for j < len(b) && b[j] == '`' {
				j++
			}
			run := text[i:j]
			if end := exactBackticks(text[j:], len(run)); end >= 0 {
				blankRange(i, j+end+len(run))
				i = j + end + len(run)
			} else {
				i = j
			}
		case b[i] == '<' && autolink.MatchString(text[i:min(len(text), i+4096)]):
			end := i + len(autolink.FindString(text[i:min(len(text), i+4096)]))
			blankRange(i, end)
			i = end
		case (b[i] == 'h' || b[i] == 'H') && !wordBefore(text, i):
			if u := bareAddress(text[i:min(len(text), i+4096)]); u != "" {
				blankRange(i, i+len(u))
				i += len(u)
			} else {
				i++
			}
		case b[i] == '!' && i+1 < len(b) && b[i+1] == '[':
			if _, end, ok := linkAt(string(b), i+1); ok {
				blankRange(i, end)
				i = end
			} else {
				i++
			}
		case b[i] == '[':
			dest, end, ok := linkAt(string(b), i)
			switch {
			case !ok:
				i++
			case i > 0 && b[i-1] == '@' && mentionTarget.MatchString(string(b[dest:end])):
				i = end
			default:
				blankRange(dest, end)
				i++
			}
		default:
			i++
		}
	}
	return string(b)
}
