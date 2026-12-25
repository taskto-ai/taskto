package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

var (
	errPaired = errors.New("this computer is paired: unpair it before choosing another server")
	errOffer  = errors.New("this offer has changed: open the link again")
	errPhrase = errors.New("this computer is paired, but its phrase can't be shown: compare the computer's name in Settings → Computers")
)

type Panel struct {
	client     *localClient
	stateDir   string
	settings   settingsFile
	openTaskto func(server string) error

	starting sync.Mutex

	mu      sync.Mutex
	pending *pairLink
	offers  int

	startProblem string
}

type Overview struct {
	Server  string      `json:"server"`
	Paired  bool        `json:"paired"`
	Client  clientState `json:"client"`
	Tunnel  string      `json:"tunnel"`
	Problem string      `json:"problem"`
	Log     []string    `json:"log"`
	Pending string      `json:"pending"`
	Offer   int         `json:"offer"`

	Activity *nodeactivity.Report `json:"activity"`
}

type Folder struct {
	ID    string `json:"id"`
	Mode  string `json:"mode"`
	Label string `json:"label"`
	Path  string `json:"path"`
}

func (p *Panel) Overview() Overview {
	state, log := p.client.snapshot()
	view := Overview{Server: p.settings.load().Server, Paired: paired(p.stateDir), Client: state, Log: log, Activity: p.client.doing()}
	status := readTunnel(p.stateDir, time.Now())
	if view.Paired && status.Server != "" {
		view.Server = status.Server
	}
	if state == clientRunning {
		view.Tunnel = status.Tunnel
	}
	if state == clientFailed {
		view.Problem = p.client.lastFault()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if view.Problem == "" && state != clientRunning {
		view.Problem = p.startProblem
	}
	if p.pending != nil {
		view.Pending, view.Offer = p.pending.Server, p.offers
	}
	return view
}

func (p *Panel) SetServer(address string) error {
	if paired(p.stateDir) {
		return errPaired
	}
	server, err := serverOrigin(address)
	if err != nil {
		return err
	}
	return p.settings.save(settings{Server: server})
}

func (p *Panel) OpenTaskto() error { return p.openTaskto(p.Overview().Server) }

func (p *Panel) Stop() {
	p.client.stop()
	_ = p.noteStart(nil)
}

func (p *Panel) SetPaused(paused bool) error {
	word := "resume"
	if paused {
		word = "pause"
	}
	_, err := p.run("", word)
	return err
}

func (p *Panel) offer(link pairLink) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending = &link
	p.offers++
}

func (p *Panel) takePending(offer int) *pairLink {
	p.mu.Lock()
	defer p.mu.Unlock()
	if offer != p.offers {
		return nil
	}
	link := p.pending
	p.pending = nil
	return link
}

func (p *Panel) DismissPairing(offer int) { p.takePending(offer) }

func (p *Panel) AcceptPairing(offer int) (string, error) {
	link := p.takePending(offer)
	if link == nil {
		return "", errOffer
	}
	return p.Pair(link.Server, link.Code)
}

func (p *Panel) Pair(address, code string) (string, error) {
	server, err := serverOrigin(address)
	if err != nil {
		return "", err
	}
	if code = strings.TrimSpace(code); !codeShape.MatchString(code) {
		return "", errLink
	}
	out, err := p.run(code+"\n", "pair", "--server", server)
	if err != nil {
		return "", err
	}
	if err := p.settings.save(settings{Server: server}); err != nil {
		return "", err
	}
	if err := p.Start(); err != nil && !errors.Is(err, errServiceUser) {
		return "", err
	}
	_, after, found := strings.Cut(out, "this phrase: ")
	phrase, _, _ := strings.Cut(after, "\n")
	if phrase = strings.TrimSpace(phrase); !found || phrase == "" {
		return "", errPhrase
	}
	return phrase, nil
}

func (p *Panel) Folders() ([]Folder, error) {
	out, err := p.run("", "folder", "list")
	folders := []Folder{}
	for line := range strings.Lines(out) {
		if part := strings.SplitN(strings.TrimRight(line, "\n"), "\t", 4); len(part) == 4 {
			folders = append(folders, Folder{ID: part[0], Mode: part[1], Label: part[2], Path: part[3]})
		}
	}
	return folders, err
}

func (p *Panel) AddFolder(path string, write bool) error {
	args := []string{"folder", "add", path}
	if write {
		args = append(args, "--write")
	}
	_, err := p.run("", args...)
	return err
}

func (p *Panel) RemoveFolder(id string) error {
	_, err := p.run("", "folder", "remove", id)
	return err
}

func (p *Panel) Terminal() (string, error) {
	out, err := p.run("", "terminal", "status")
	return strings.TrimSpace(out), err
}

func (p *Panel) SetTerminal(on bool) error {
	word := "off"
	if on {
		word = "on"
	}
	_, err := p.run("", "terminal", word)
	return err
}

func (p *Panel) Checks() ([]string, error) {
	out, err := p.run("", "doctor")
	lines := []string{}
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > 0 {
		return lines, nil
	}
	return nil, err
}

func (p *Panel) run(input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return p.client.command(ctx, input, args...)
}
