package speech

import (
	"regexp"
	"strings"
)

var (
	pageOpeningRe = regexp.MustCompile(`^(?i: {0,3}(?:<!doctype html>[ \t\n]*)?<html(?:[ \t\n][^<>]*)?>[ \t\n]*)<`)
	pageStopRe    = regexp.MustCompile("(?i)</html>|<html|\n {0,3}(?:```|~~~)")
)

func pageEnd(s string) (end int, isPage bool) {
	opening := pageOpeningRe.FindStringIndex(s)
	if opening == nil {
		return 0, false
	}
	from := opening[1] - 1
	stop := pageStopRe.FindStringIndex(s[from:])
	if stop == nil || !strings.EqualFold(s[from+stop[0]:from+stop[1]], "</html>") {
		return 0, false
	}
	end = from + stop[1]
	rest, _, _ := strings.Cut(s[end:], "\n")
	return end, strings.Trim(rest, " \t") == ""
}

func (f *drawingFinder) pageAt(line int) (next int, isPage bool) {
	start := f.starts[line]
	if line > 0 && strings.Trim(f.text[f.starts[line-1]:start-1], " \t") != "" {
		return 0, false
	}
	length, isPage := pageEnd(f.text[start:])
	if !isPage {
		return 0, false
	}
	next = line + 1
	for next < len(f.starts) && f.starts[next] < start+length {
		next++
	}
	return next, true
}

func isPageFence(info string) bool {
	words := strings.Fields(info)
	return len(words) > 0 && strings.EqualFold(words[0], "html")
}
