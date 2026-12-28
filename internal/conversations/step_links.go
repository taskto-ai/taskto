package conversations

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const linkRounds = 6

func (f *stepFilter) linksOnlyShared(text string) bool {
	if !strings.ContainsAny(text, `/\%&`) {
		return true
	}
	readings := []linkReading{{}, {joined: true}}
	if strings.ContainsAny(text, `\%&`) {
		readings = append(readings, linkReading{pairs: true}, linkReading{joined: true, pairs: true})
	}
	for _, reading := range readings {
		plain, settled := reading.plain(text)
		if !settled || !f.addressesShared(plain, !reading.joined) {
			return false
		}
	}
	return true
}

var wholeEntity = regexp.MustCompile(`&(?:#[0-9]{1,10}|#[xX][0-9a-fA-F]{1,8}|[a-zA-Z][a-zA-Z0-9]{1,31});`)

type linkReading struct{ joined, pairs bool }

func (l linkReading) plain(text string) (string, bool) {
	text = l.tidy(text)
	for range linkRounds {
		next := l.tidy(decodePercent(text))
		if next == text {
			next = l.tidy(decodeBackslash(text, l.pairs))
		}
		if next == text {
			next = l.tidy(wholeEntity.ReplaceAllStringFunc(text, html.UnescapeString))
		}
		if next == text {
			next = l.tidy(html.UnescapeString(text))
		}
		if next == text {
			return tidySlashes(text), true
		}
		text = next
	}
	return "", false
}

func (l linkReading) tidy(text string) string {
	text = dropInvisible(text)
	if l.joined {
		text = joinBreaks(text)
	}
	return text
}

func isInvisible(r rune) bool {
	return r > unicode.MaxASCII && (unicode.Is(unicode.Cf, r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector))
}

func dropInvisible(text string) string {
	if strings.IndexFunc(text, isInvisible) < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !isInvisible(r) {
			out.WriteString(text[i : i+size])
		}
		i += size
	}
	return out.String()
}

func decodePercent(text string) string {
	if !strings.Contains(text, "%") {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if text[i] == '%' && i+3 <= len(text) {
			if b, err := strconv.ParseUint(text[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(b))
				i += 2
				continue
			}
		}
		out.WriteByte(text[i])
	}
	return out.String()
}

func decodeBackslash(text string, pairs bool) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' || i+1 == len(text) {
			out.WriteByte(text[i])
			continue
		}
		if pairs && text[i+1] == '\\' {
			continue
		}
		if text[i+1] == 'u' && i+6 <= len(text) {
			if r, err := strconv.ParseUint(text[i+2:i+6], 16, 16); err == nil {
				out.WriteRune(rune(r))
				i += 5
				continue
			}
		}
		out.WriteByte('\\')
	}
	return out.String()
}

func isBreak(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }

func joins(r rune) bool { return r == '+' || isBreak(r) }

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isWord(b byte) bool { return isDigit(b) || b >= 'a' && b <= 'z' || b == '_' || b == '-' }

func joinBreaks(text string) string {
	if strings.IndexFunc(text, joins) < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	var last byte
	spaced, broken := false, false
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		part := text[i : i+size]
		i += size
		if joins(r) {
			spaced, broken = true, broken || r == '\t' || r == '\n' || r == '\r'
			continue
		}
		if spaced && !broken && isDigit(last) && isDigit(part[0]) {
			out.WriteByte(' ')
		}
		spaced, broken = false, false
		last = part[size-1]
		out.WriteString(part)
	}
	return out.String()
}

func tidySlashes(text string) string {
	var last rune
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\\':
			r = '/'
		case isBreak(r):
			r = ' '
		default:
			r = unicode.ToLower(r)
		}
		if r == '/' && last == '/' {
			return -1
		}
		last = r
		return r
	}, text)
}

func endsLink(r rune) bool { return strings.ContainsRune(" \"'`<>()[]|", r) }

func closes(rest string) bool {
	for _, r := range rest {
		if endsLink(r) {
			return true
		}
		if strings.ContainsRune(`/\%{`, r) || r == utf8.RuneError || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func climbs(rest string) bool {
	if strings.HasPrefix(rest, "./") {
		return true
	}
	after, dots := strings.CutPrefix(rest, "..")
	return dots && (after == "" || after[0] != '.' && !isWord(after[0]))
}

func rootBefore(text string) (root string, rooted bool) {
	for _, root := range []string{"w", "api"} {
		before, ok := strings.CutSuffix(text, root)
		if ok && (before == "" || !isWord(before[len(before)-1]) || before[len(before)-1] == '-') {
			return root, strings.HasSuffix(before, "/")
		}
	}
	return "", false
}

func (f *stepFilter) addressesShared(text string, strict bool) bool {
	ours, near := false, false
	for i := range len(text) {
		if endsLink(rune(text[i])) {
			near = false
		}
		if text[i] != '/' {
			continue
		}
		rest := text[i+1:]
		root, rooted := rootBefore(text[:i])
		if (ours || near || root != "") && climbs(rest) {
			return false
		}
		if root == "" {
			continue
		}
		found, shown := f.webAddress(rest, strict && rooted)
		if root == "api" {
			found, shown = f.apiAddress(rest, strict && rooted)
		}
		if !shown {
			return false
		}
		ours, near = ours || found || root == "w" && rooted, true
	}
	return true
}

func leadingWord(text string) (word, rest string) {
	end := 0
	for end < len(text) && isWord(text[end]) {
		end++
	}
	return text[:end], text[end:]
}

func leadingNumber(text string) (n int64, rest string, found bool) {
	digits, rest := leadingDigits(text)
	if digits == "" {
		return 0, text, false
	}
	for strings.HasPrefix(rest, " ") {
		more, after := leadingDigits(rest[1:])
		if more == "" || after != "" && after[0] >= 'a' && after[0] <= 'z' {
			break
		}
		digits, rest = digits+more, after
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		n = -1
	}
	return n, rest, true
}

func leadingDigits(text string) (digits, rest string) {
	end := 0
	for end < len(text) && isDigit(text[end]) {
		end++
	}
	return text[:end], text[end:]
}

func (f *stepFilter) webAddress(text string, strict bool) (ours, shown bool) {
	workspace, rest, found := leadingNumber(text)
	if !found {
		foreign := closes(text) || text[0] >= 'a' && text[0] <= 'z'
		return false, foreign || !strict
	}
	if !strings.HasPrefix(rest, "/") {
		return false, closes(rest) || !strict
	}
	section, rest := leadingWord(rest[1:])
	item, known := webItems[section]
	if !known {
		return strict, section == "" && closes(rest) || !strict
	}
	if workspace != f.shared.workspace {
		return true, false
	}
	named, deeper := strings.CutPrefix(rest, "/")
	if closes(named) {
		return true, true
	}
	if !deeper {
		return true, !strict
	}
	return true, item(f, named, strict)
}

type itemCheck func(f *stepFilter, item string, strict bool) bool

var webItems = map[string]itemCheck{
	"home":          (*stepFilter).pageItem,
	"notifications": (*stepFilter).pageItem,
	"settings":      (*stepFilter).pageItem,
	"admin":         (*stepFilter).pageItem,
	"server":        (*stepFilter).pageItem,
	"knowledge":     (*stepFilter).documentItem,
	"boards":        (*stepFilter).boardItem,
	"apps":          (*stepFilter).appItem,
	"run":           (*stepFilter).runItem,
	"conversations": (*stepFilter).conversationItem,
	"files":         (*stepFilter).fileItem,
}

func (f *stepFilter) spaceThen(item, separators string, strict bool) bool {
	space, rest, found := leadingNumber(item)
	if !found {
		return !strict
	}
	known := closes(rest) || strings.IndexByte(separators, rest[0]) >= 0
	return (known || !strict) && f.isShared(space)
}

func (f *stepFilter) pageItem(item string, strict bool) bool {
	page, rest := leadingWord(item)
	if !strict {
		_, after, numbered := leadingNumber(item)
		return !numbered || after == "" || after[0] != ':' && after[0] != '-'
	}
	return page != "" && closes(strings.TrimPrefix(rest, "/"))
}

func (f *stepFilter) documentItem(item string, strict bool) bool {
	return f.spaceThen(strings.TrimPrefix(item, "folder:"), ":", strict)
}

func (f *stepFilter) boardItem(item string, strict bool) bool { return f.spaceThen(item, ":", strict) }

func (f *stepFilter) runItem(item string, strict bool) bool {
	_, rest, found := leadingNumber(item)
	if found && !strings.HasPrefix(rest, "-") && strict {
		return false
	}
	return f.spaceThen(item, "-", strict)
}

func (f *stepFilter) appItem(item string, strict bool) bool {
	for _, prefix := range []string{"build-in-", "templates-in-"} {
		if space, ok := strings.CutPrefix(item, prefix); ok {
			return f.spaceThen(space, "", strict)
		}
	}
	for _, prefix := range []string{"build-", "result-"} {
		if id, ok := strings.CutPrefix(item, prefix); ok {
			return !strict && (id == "" || !isDigit(id[0]))
		}
	}
	for _, prefix := range []string{"edit-", "installed-"} {
		if app, ok := strings.CutPrefix(item, prefix); ok {
			return f.runItem(app, strict)
		}
	}
	if page, rest := leadingWord(item); page == "build" || page == "templates" {
		return !strict || closes(strings.TrimPrefix(rest, "/"))
	}
	return f.runItem(item, strict)
}

func (f *stepFilter) conversationItem(item string, strict bool) bool {
	page, rest := leadingWord(item)
	if page == "routines" || page == "browser" {
		return closes(strings.TrimPrefix(rest, "/")) || !strict && !strings.HasPrefix(rest, ":")
	}
	return !strict && !isDigit(item[0]) && !strings.HasPrefix(item, "new-")
}

func (f *stepFilter) fileItem(item string, strict bool) bool {
	return !strict && !isDigit(item[0]) && !strings.HasPrefix(item, "folder:") && !strings.HasPrefix(item, "source:")
}

func carriesMore(rest string) bool {
	if deeper, ok := strings.CutPrefix(rest, "/"); ok {
		return !closes(deeper) && !strings.HasPrefix(deeper, "w/") && !strings.HasPrefix(deeper, "api/")
	}
	query, ok := strings.CutPrefix(rest, "?")
	field, value := leadingWord(query)
	return ok && field != "" && strings.HasPrefix(value, "=")
}

func (f *stepFilter) apiAddress(text string, strict bool) (ours, shown bool) {
	root, rest := leadingWord(text)
	switch root {
	case "workspaces":
		return true, f.workspaceAddress(rest, strict)
	case "me", "organization":
		for strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "/w/") && !strings.HasPrefix(rest, "/api/") {
			var page string
			if page, rest = leadingWord(rest[1:]); page == "" || isDigit(page[0]) {
				break
			}
		}
		return true, closes(rest) || !strict && !carriesMore(rest)
	}
	return false, true
}

func (f *stepFilter) workspaceAddress(text string, strict bool) bool {
	rest, deeper := strings.CutPrefix(text, "/")
	if closes(rest) {
		return true
	}
	workspace, rest, found := leadingNumber(rest)
	if !deeper || !found {
		return !strict
	}
	if workspace != f.shared.workspace {
		return false
	}
	rest, deeper = strings.CutPrefix(rest, "/")
	if closes(rest) {
		return true
	}
	if !deeper {
		return !strict
	}
	kind, rest := leadingWord(rest)
	rest, deeper = strings.CutPrefix(rest, "/")
	switch {
	case closes(rest):
		return true
	case !deeper:
		return !strict && !carriesMore(rest)
	case kind == "spaces":
		return f.spaceThen(rest, "/?#", strict)
	case kind == "conversations":
		return !strict && !isDigit(rest[0])
	}
	return !strict && !carriesMore("/"+rest)
}
