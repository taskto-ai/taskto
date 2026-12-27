package main

import (
	"io"
	"strings"
)

const longestPath = 2048

func (w *tasktoWindow) shows() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.child == nil || w.child.ended() {
		return ""
	}
	return w.server
}

func (w *tasktoWindow) openAt(server, path string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, inside := (windowPolicy{server}).address(path); !inside || w.child == nil || w.child.ended() || w.server != server {
		return errWindow
	}
	letComeForward(w.child.cmd.Process.Pid)
	_, err := io.WriteString(w.child.stdin, windowOpen+path+"\n"+windowShow+"\n")
	return err
}

func (p windowPolicy) address(path string) (string, bool) {
	if len(path) > longestPath || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsFunc(path, notInPath) {
		return "", false
	}
	address := p.server + path
	return address, sameOrigin(p.server, address)
}

func notInPath(r rune) bool { return r <= ' ' || r > '~' || r == '\\' }

func (p windowPolicy) opens(load func(address string)) func(path string) {
	return func(path string) {
		if address, inside := p.address(path); inside {
			load(address)
		}
	}
}
