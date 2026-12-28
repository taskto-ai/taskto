package main

import (
	"io"
	"os"
)

type windowWord string

const (
	wordThisComputer windowWord = "this_computer"
	wordSignIn       windowWord = "sign_in"
	wordFolders      windowWord = "folders"
)

const longestLine = len(wordPair) + longestLink

type windowWords map[windowWord]func()

type wordListener struct {
	words  windowWords
	server string
	pair   func(pairLink)
	line   []byte
}

func (l *wordListener) Write(said []byte) (int, error) {
	for _, b := range said {
		if b != '\n' {
			if len(l.line) <= longestLine {
				l.line = append(l.line, b)
			}
			continue
		}
		if act, known := l.words[windowWord(l.line)]; known {
			go act()
		} else if link, asked := readPairWord(string(l.line), l.server); asked && l.pair != nil {
			go l.pair(link)
		}
		l.line = l.line[:0]
	}
	return len(said), nil
}

func sayTo(app io.Writer, word windowWord) func() {
	return func() {
		letComeForward(os.Getppid())
		_, _ = io.WriteString(app, string(word)+"\n")
	}
}

type frameControl struct {
	label string
	press func()

	signInLabel string
	signIn      func()

	pass func(line string)

	loaded func()
}
