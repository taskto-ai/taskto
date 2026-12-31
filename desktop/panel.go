package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodereport"
)

var (
	errPaired   = errors.New("paired")
	errOffer    = errors.New("offer_changed")
	errPhrase   = errors.New("phrase_missing")
	errCode     = errors.New("code_invalid")
	errReply    = errors.New("reply_invalid")
	errClient   = errors.New("client_failed")
	errNotSaved = errors.New("not_saved")
	errWindow   = errors.New("window_failed")
	errPicker   = errors.New("picker_failed")

	errPairingOff = errors.New("pairing_off")
)

type Panel struct {
	client     *localClient
	stateDir   string
	settings   settingsFile
	openTaskto func(server string) error
	hide       func()
	quit       func()
	hasTray    func() bool
	updates    *updater
	trial      *trial
	openPage   func(address string) error
	pairingOff func(server string) bool
	askFolder  func() (string, error)
	serverKept func(server string)

	starting sync.Mutex

	saving sync.Mutex

	mu           sync.Mutex
	pending      *pairLink
	offers       int
	foldersAsked int
	whose        offerAccount

	stopAsking context.CancelFunc

	unsaved string

	startProblem string
	service      Service

	agents agentTools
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
	Folders int         `json:"folders"`

	offerAccount

	Activity *nodeactivity.Report `json:"activity"`
	Refuses  nodeactivity.Refusal `json:"refuses"`
	Update   Update               `json:"update"`
}

type Folder = nodereport.Folder

type Setting = nodereport.Setting

type SignIn = nodereport.SignIn

type Pairing struct {
	Phrase string `json:"phrase"`
}

type TerminalSwitch struct {
	On bool `json:"on"`
}

type Checks struct {
	OK     bool    `json:"ok"`
	Checks []Check `json:"checks"`
}

type Check struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	What   string `json:"what"`
	Note   string `json:"note"`
	Fix    string `json:"fix"`
}

func (p *Panel) Overview() Overview {
	state, log := p.client.snapshot()
	saved := p.settings.load()
	view := Overview{Server: saved.Server, Paired: paired(p.stateDir), Client: state, Log: log, Activity: p.client.doing(), Refuses: p.client.refuses(), Update: p.updates.look()}
	view.Update.Unread = saved.unread
	view.Update.Restarted = p.trial != nil && !p.trial.waits()
	status := readTunnel(p.stateDir, time.Now())
	if view.Paired && status.Server != "" {
		view.Server = status.Server
	}
	if state == clientRunning {
		view.Tunnel = status.Tunnel
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unsaved != "" && status.Server == "" {
		view.Server = p.unsaved
	}
	view.Problem, view.Folders = p.problem(state), p.foldersAsked
	if p.pending != nil {
		view.Pending, view.Offer, view.offerAccount = p.pending.Server, p.offers, p.whose
	}
	return view
}

func (p *Panel) problem(state clientState) string {
	switch {
	case state != clientRunning && p.startProblem != "":
		return p.startProblem
	case state == clientFailed:
		return p.client.lastFault()
	case p.unsaved != "":
		return errNotSaved.Error()
	}
	return ""
}

func (p *Panel) SetServer(address string) error {
	if paired(p.stateDir) {
		return errPaired
	}
	server, err := serverOrigin(address)
	if err != nil {
		return err
	}
	if p.keepServer(server) != nil {
		return errNotSaved
	}
	p.setUnsaved("")
	return nil
}

func (p *Panel) keepServer(server string) error {
	err := p.changeSettings(func(s *settings) { s.Server = server })
	if err == nil && p.serverKept != nil {
		p.serverKept(server)
	}
	return err
}

func (p *Panel) changeSettings(change func(*settings)) error {
	p.saving.Lock()
	defer p.saving.Unlock()
	now := p.settings.load()
	change(&now)
	return p.settings.save(now)
}

func (p *Panel) PairingOff(address string) (bool, error) {
	server, err := serverOrigin(address)
	if err != nil {
		return false, err
	}
	return p.pairingOff(server), nil
}

func (p *Panel) setUnsaved(server string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.unsaved = server
}

func (p *Panel) Stop(agreed bool) {
	if agreed {
		p.client.endsForGood()
	}
	p.client.stop()
	_ = p.noteStart(nil)
}

func (p *Panel) OpenTaskto() error {
	if p.openTaskto(p.Overview().Server) != nil {
		return errWindow
	}
	return nil
}

func (p *Panel) OpenServer(address string) error {
	if err := p.SetServer(address); err != nil {
		return err
	}
	if err := p.OpenTaskto(); err != nil {
		return err
	}
	p.hide()
	return nil
}

func (p *Panel) SetPaused(paused bool) error {
	word := "resume"
	if paused {
		word = "pause"
	}
	_, err := p.run("", word)
	return err
}

func (p *Panel) askForFolders() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.foldersAsked++
}

func (p *Panel) offered() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending != nil
}

func (p *Panel) takePending(offer int) *pairLink {
	p.mu.Lock()
	defer p.mu.Unlock()
	if offer != p.offers {
		return nil
	}
	link := p.pending
	p.pending = nil
	p.forgetAccount()
	return link
}

func (p *Panel) DismissPairing(offer int) { p.takePending(offer) }

func (p *Panel) isOffered(offer int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pending != nil && offer == p.offers
}

func (p *Panel) AcceptPairing(offer int) (Pairing, error) {
	if !p.isOffered(offer) {
		return Pairing{}, errOffer
	}
	if err := p.rulesUnaccepted(); err != nil {
		return Pairing{}, err
	}
	link, err := p.takeChecked(offer)
	if err != nil {
		return Pairing{}, err
	}
	return p.pair(link.Server, link.Code)
}

func (p *Panel) Pair(address, code string) (Pairing, error) {
	if err := p.rulesUnaccepted(); err != nil {
		return Pairing{}, err
	}
	return p.pair(address, code)
}

func (p *Panel) pair(address, code string) (Pairing, error) {
	if paired(p.stateDir) {
		return Pairing{}, errPaired
	}
	server, err := serverOrigin(address)
	if err != nil {
		return Pairing{}, err
	}
	if code = strings.TrimSpace(code); !codeShape.MatchString(code) {
		return Pairing{}, errCode
	}
	if p.pairingOff(server) {
		return Pairing{}, errPairingOff
	}
	out, err := p.run(code+"\n", "pair", "--server", server, nodereport.Flag)
	if err != nil {
		return Pairing{}, err
	}
	reply, unread := nodereport.Read[nodereport.Pairing](out)
	unsaved := ""
	if p.keepServer(server) != nil {
		unsaved = server
	}
	p.setUnsaved(unsaved)
	_ = p.Start()
	if unread != nil {
		return Pairing{}, errPhrase
	}
	return Pairing(reply), nil
}

func (p *Panel) Folders() ([]Folder, error) {
	reply, err := ask[nodereport.Folders](p, "folder", "list")
	return reply.Folders, err
}

func (p *Panel) ChooseFolder() (string, error) {
	path, err := p.askFolder()
	if err != nil {
		return "", errPicker
	}
	return path, nil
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

func (p *Panel) Terminal() (TerminalSwitch, error) {
	reply, err := ask[nodereport.Terminal](p, "terminal", "status")
	return TerminalSwitch{On: reply.On}, err
}

func (p *Panel) SetTerminal(on bool) error {
	word := "off"
	if on {
		word = "on"
	}
	_, err := p.run("", "terminal", word)
	return err
}

func (p *Panel) Checks() (Checks, error) {
	out, failure := p.run("", "doctor", nodereport.Flag)
	reply, err := nodereport.Read[nodereport.Doctor](out)
	if err != nil {
		if failure != nil {
			return Checks{}, failure
		}
		return Checks{}, errReply
	}
	found := Checks{OK: reply.OK && failure == nil, Checks: make([]Check, len(reply.Checks))}
	for i, check := range reply.Checks {
		found.Checks[i] = Check{ID: check.Code, Status: check.Result, What: check.What, Note: check.Note, Fix: check.Fix}
	}
	return found, nil
}

func (p *Panel) Settings() ([]Setting, error) {
	reply, err := ask[nodereport.Settings](p, "settings", "show")
	return reply.Settings, err
}

func (p *Panel) SetSetting(key, value string) error {
	args := []string{"settings", "set", key, value}
	if value == "" {
		args = []string{"settings", "unset", key}
	}
	_, err := p.run("", args...)
	return err
}

func (p *Panel) SignIns() ([]SignIn, error) {
	reply, err := ask[nodereport.SignIns](p, "clis")
	return reply.CLIs, err
}

func ask[T nodereport.Reply](p *Panel, args ...string) (T, error) {
	var none T
	out, err := p.run("", append(args, nodereport.Flag)...)
	if err != nil {
		return none, err
	}
	reply, err := nodereport.Read[T](out)
	if err != nil {
		return none, errReply
	}
	return reply, nil
}

func (p *Panel) run(input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return p.client.command(ctx, input, args...)
}
