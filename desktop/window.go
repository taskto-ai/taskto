package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	windowShow     = "show"
	windowOpen     = "open "
	windowStopWait = 5 * time.Second
)

type tasktoWindow struct {
	program string
	output  io.Writer
	words   windowWords
	pair    func(pairLink)
	gone    func(failed bool)
	here    func(server string) string

	mu     sync.Mutex
	server string
	child  *child
	told   string
	shut   bool
}

var errUpdating = errors.New("the app is being updated")

func (w *tasktoWindow) open(server string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.shut {
		return errUpdating
	}
	if w.child != nil && !w.child.ended() && w.server == server {
		letComeForward(w.child.cmd.Process.Pid)
		if _, err := io.WriteString(w.child.stdin, windowShow+"\n"); err == nil {
			return nil
		}
	}
	w.end()
	started, err := startChild(&wordListener{words: w.words, server: server, pair: w.pair}, w.output, w.program, "-window", server)
	if err != nil {
		return err
	}
	w.child, w.server, w.told = started, server, ""
	w.tellComputer()
	go w.follow(started)
	return nil
}

func (w *tasktoWindow) follow(started *child) {
	<-started.done
	w.mu.Lock()
	byItself := w.child == started
	if byItself {
		w.child = nil
	}
	w.mu.Unlock()
	if byItself && w.gone != nil {
		w.gone(started.err != nil)
	}
}

func (w *tasktoWindow) isOpen() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.child != nil && !w.child.ended()
}

func (w *tasktoWindow) keepShut(evenOpen bool) (open func(), shut bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !evenOpen && w.child != nil && !w.child.ended() {
		return nil, false
	}
	w.shut = true
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.shut = false
	}, true
}

func (w *tasktoWindow) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.end()
}

func (w *tasktoWindow) end() {
	if w.child != nil {
		w.child.end(windowStopWait)
		w.child = nil
	}
}

type windowPolicy struct{ server string }

func (p windowPolicy) stays(address string) bool {
	return address == "about:blank" || address == "about:srcdoc" || p.replacesPage(address)
}

func (p windowPolicy) replacesPage(address string) bool {
	return sameOrigin(p.server, strings.TrimPrefix(address, "blob:"))
}

func (p windowPolicy) title() string {
	u, err := url.Parse(p.server)
	if err != nil {
		return "taskto"
	}
	return "taskto · " + u.Host
}

func windowFailure(err error) string {
	w, reason := systemWords(), err.Error()
	if errors.Is(err, errServer) {
		reason = w.say("window_address")
	}
	return w.say("window_failure", "{reason}", reason)
}

func runWindow(address, data string, orders io.Reader) error {
	server, err := serverOrigin(address)
	if err != nil {
		return err
	}
	app, err := takeOutput()
	if err != nil {
		return err
	}
	dir := filepath.Join(data, "window")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	policy := windowPolicy{server}
	computer := &pageComputer{policy: policy, run: runInWindow}
	go followOrders(orders, raiseWindow, policy.opens(openInWindow), computer.set, func() {
		time.AfterFunc(windowStopWait, func() { os.Exit(0) })
		closeWindow()
	})
	go offerWhenAnswered(context.Background(), signInCheckEvery, func(ctx context.Context) (bool, bool) { return offersBrowserSignIn(ctx, server) }, offerSignIn)
	return hostWindow(policy, dir, frameControl{systemWords().say("this_computer"), sayTo(app, wordThisComputer), systemWords().say("sign_in"), sayTo(app, wordSignIn), sayPressed(app), computer.show})
}

func followOrders(orders io.Reader, show func(), open, computer func(string), end func()) {
	lines := bufio.NewScanner(orders)
	for lines.Scan() {
		if path, found := strings.CutPrefix(lines.Text(), windowOpen); found {
			open(path)
		} else if value, found := strings.CutPrefix(lines.Text(), windowComputer); found {
			computer(value)
		} else if lines.Text() == windowShow {
			show()
		}
	}
	end()
}
