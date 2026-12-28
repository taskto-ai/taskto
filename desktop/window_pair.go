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
	foldersLink = "taskto://folders"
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

func sayPressed(app io.Writer) func(line string) {
	return func(line string) {
		letComeForward(os.Getppid())
		_, _ = io.WriteString(app, line+"\n")
	}
}

func (p windowPolicy) passesOn(address, page string) (line string, allowed bool) {
	if !sameOrigin(p.server, page) {
		return "", false
	}
	if address == foldersLink {
		return string(wordFolders), true
	}
	link, err := parsePairLink(address)
	if err != nil || link.Server != p.server {
		return "", false
	}
	return wordPair + link.address(), true
}

func (p windowPolicy) pressedScript(address, page string) string {
	if _, allowed := p.passesOn(address, page); !allowed {
		return ""
	}
	text, err := json.Marshal(address)
	if err != nil {
		return ""
	}
	return "[...document.querySelectorAll('a:hover, a:focus')].some((link) => link.href === " + string(text) + ")"
}

func (p windowPolicy) pressed(address, page string, say func(line string)) {
	if line, allowed := p.passesOn(address, page); allowed {
		say(line)
	}
}

func windowMark() string { return "taskto-desktop/" + version + " taskto-folders/1" }
