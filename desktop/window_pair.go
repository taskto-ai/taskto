package main

import (
	"encoding/json"
	"io"
	"net/url"
	"os"
	"strings"
)

const (
	wordPair    = "pair "
	longestLink = 1024
)

func (l pairLink) address() string {
	return "taskto://pair?" + url.Values{"server": {l.Server}, "code": {l.Code}}.Encode()
}

func readPairWord(line, server string) (pairLink, bool) {
	address, said := strings.CutPrefix(line, wordPair)
	if !said || len(address) > longestLink {
		return pairLink{}, false
	}
	link, err := parsePairLink(address)
	return link, err == nil && link.Server == server && link.address() == address
}

func sayPair(app io.Writer) func(pairLink) {
	return func(link pairLink) {
		letComeForward(os.Getppid())
		_, _ = io.WriteString(app, wordPair+link.address()+"\n")
	}
}

func (p windowPolicy) pairs(address, page string) (pairLink, bool) {
	link, err := parsePairLink(address)
	return link, err == nil && link.Server == p.server && sameOrigin(p.server, page)
}

func (p windowPolicy) pressedScript(address, page string) string {
	if _, allowed := p.pairs(address, page); !allowed {
		return ""
	}
	text, err := json.Marshal(address)
	if err != nil {
		return ""
	}
	return "[...document.querySelectorAll('a:hover, a:focus')].some((link) => link.href === " + string(text) + ")"
}

func (p windowPolicy) pressed(address, page string, say func(pairLink)) {
	if link, allowed := p.pairs(address, page); allowed {
		say(link)
	}
}

func windowMark() string { return "taskto-desktop/" + version }
