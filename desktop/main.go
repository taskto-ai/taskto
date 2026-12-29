package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"taskto.ai/taskto/internal/nodeactivity"
)

func main() {
	program := flag.String("taskto", besideThisProgram(), "the taskto program to run as this computer's client")
	open := flag.Bool("open", false, "open the taskto window also at a start that would stay hidden")
	window := flag.String("window", "", "only show this server's window, until standard input closes (the app starts this itself)")
	apply := flag.Bool("apply-update", false, "finish the update the app has prepared (the app starts this itself)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if startedElevated() {
		os.Exit(1)
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *apply {
		if data, err := dataFolder(); err != nil || applyUpdate(data) != nil {
			os.Exit(1)
		}
		return
	}
	if problem := webviewProblem(); problem != "" {
		tellPerson(problem)
		os.Exit(1)
	}
	if err := start(*program, *window, *open, flag.Args()); err != nil {
		if *window != "" {
			tellPerson(windowFailure(err))
			os.Exit(1)
		}
		log.Fatal(err)
	}
}

func start(program, window string, open bool, args []string) error {
	data, err := dataFolder()
	if err != nil {
		return err
	}
	if window != "" {
		return runWindow(window, data, os.Stdin)
	}
	return run(program, data, open, args)
}

func dataFolder() (string, error) {
	config, err := os.UserConfigDir()
	return filepath.Join(config, "taskto-desktop"), err
}

func besideThisProgram() string {
	name := "taskto"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	self, err := os.Executable()
	if err != nil {
		return name
	}
	return filepath.Join(filepath.Dir(self), name)
}

type desktop struct {
	app    *application.App
	gate   *panelGate
	client *localClient
	panel  *Panel
	local  *application.WebviewWindow
	taskto *tasktoWindow
	tray   *tray
	quit   *ending
	stop   *ending
	trial  *trial
	signIn browserSignIn
	late   lateStart

	updating sync.WaitGroup
}

func run(program, data string, open bool, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	at := findPlace(self, os.Getenv)
	onTrial, outcome, goesOn := startAfterUpdate(data, at, linkIn(args) != nil)
	if !goesOn {
		return nil
	}
	stateDir, err := clientStateDir()
	if err != nil {
		return err
	}
	assets, err := panelAssets()
	if err != nil {
		return err
	}
	d := &desktop{gate: &panelGate{}, tray: newTray(systemWords()), trial: onTrial}
	d.client = newLocalClient(program, d.clientChanged)
	d.taskto = &tasktoWindow{program: self, output: os.Stderr, words: windowWords{wordThisComputer: d.showPanel, wordSignIn: d.signInWithBrowser, wordFolders: d.showFolders}, pair: d.askedToPair, gone: d.tasktoGone}
	d.signIn = browserSignIn{openPage: func(address string) error { return d.app.Browser.OpenURL(address) }, openWindow: d.taskto.openAt, limit: signInLimit}
	d.endings(d.askTo)
	d.panel = &Panel{openPage: func(address string) error { return d.app.Browser.OpenURL(address) }, client: d.client, stateDir: stateDir, settings: settingsFile{filepath.Join(data, "settings.json")}, openTaskto: d.openTaskto, hide: d.hidePanel, quit: d.quit.request, hasTray: saidOnce(panelShows, d.panelAsks), pairingOff: pairingIsOff, askFolder: d.chooseFolder}
	d.panel.serverKept = d.signIn.keepOnly
	d.taskto.here = d.panel.computerOn
	hidden, server := d.prepareUpdates(data, at, outcome), d.panel.Overview().Server
	first := atStart(hidden, d.trial, open, server, linkIn(args) != nil)
	title := d.tray.words.say("this_computer")
	if server == "" {
		title = "taskto"
	}
	following, stopFollowing := context.WithCancel(context.Background())
	defer stopFollowing()
	d.app = application.New(d.options(data, assets, stopFollowing, startsAgain(at, self, program)))
	if linkIn(args) == nil && d.installsAtStart() {
		return nil
	}
	d.local = d.app.Window.NewWithOptions(application.WebviewWindowOptions{Name: "panel", Title: title, Width: 760, Height: 720, URL: "/", Hidden: !first.panel})
	d.gate.allow(d.local.ID())
	d.onClose()
	d.askFromAppMenu()
	d.buildTray()
	d.app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) { d.launched([]string{e.Context().URL()}) })
	d.app.Event.RegisterApplicationEventHook(events.Mac.ApplicationShouldHandleReopen, func(e *application.ApplicationEvent) {
		e.Cancel()
		go d.launched(nil)
	})
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		d.begin(first, args)
		go orShow(d.beginClient, d.showPanelUnlessTaskto)
		d.updating.Go(func() { d.followUpdates(following) })
		go d.panel.followService(following, serviceEvery)
		go d.followTray(following)
		quitWhenTold(data, d.quit.request)
	})
	return d.app.Run()
}

func (d *desktop) options(data string, assets fs.FS, stopFollowing func(), startAgain func(link string) error) application.Options {
	return application.Options{
		Name:        "taskto",
		Description: "taskto on this computer",
		Services:    []application.Service{application.NewService(d.panel)},
		Assets:      application.AssetOptions{Handler: application.BundledAssetFileServer(assets), Middleware: d.gate.middleware},
		Linux:       application.LinuxOptions{DisableQuitOnLastWindowClosed: true, ProgramName: "ai.taskto.desktop"},
		Windows:     application.WindowsOptions{DisableQuitOnLastWindowClosed: true, WebviewUserDataPath: filepath.Join(data, "panel")},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               "ai.taskto.desktop",
			OnSecondInstanceLaunch: func(second application.SecondInstanceData) { d.launched(second.Args) },
		},
		ShouldQuit: func() bool { return d.quit.allows(personQuits()) },
		OnShutdown: func() {
			d.trial.quits()
			stopFollowing()
			d.shutdown()
		},
		PostShutdown: func() { d.late.again(startAgain) },
	}
}

const panelShows = "the panel shows this computer"

func saidOnce(line string, ask func() bool) func() bool {
	say := sync.OnceFunc(func() { log.Print(line) })
	return func() bool {
		say()
		return ask()
	}
}

func (d *desktop) onClose() {
	closed := &closing{shown: func() bool { return d.withoutPanel(trayShown()) }, hide: d.hidePanel, quit: d.quit.request}
	d.local.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		go closed.request()
	})
}

func (d *desktop) askFromAppMenu() {
	if runtime.GOOS != "darwin" {
		return
	}
	menu := application.DefaultApplicationMenu()
	askInMenu(menu, d.tray.words.say("quit_taskto"), d.quit.request)
	d.app.Menu.Set(menu)
}

func askInMenu(menu *application.Menu, label string, quit func()) {
	for item := menu.FindByRole(application.Quit); item != nil; item = menu.FindByRole(application.Quit) {
		item.SetRole(application.NoRole).SetLabel(label).SetAccelerator("CmdOrCtrl+q").OnClick(func(*application.Context) { go quit() })
	}
}

func (d *desktop) endings(ask func(end string) func(*nodeactivity.Report) bool) {
	asked := &oneQuestion{}
	d.quit = &ending{question: asked, running: d.client.doing, ask: ask("quit"), end: func(agreed bool) {
		d.endsForGood(agreed)
		d.quitsNow(quitLimit, func() { endLate(lateToQuit); d.app.Quit() })
	}}
	d.stop = &ending{question: asked, running: d.client.doing, ask: ask("stop"), end: func(agreed bool) { d.panel.Stop(agreed) }}
}

func (d *desktop) endsForGood(agreed bool) {
	if agreed {
		d.client.endsForGood()
	}
}

func (d *desktop) askTo(end string) func(running *nodeactivity.Report) bool {
	w := d.tray.words
	return func(running *nodeactivity.Report) bool {
		return askPerson(w.say(end+"_title"), w.endQuestion(end, running), w.say(end), w.say("cancel"))
	}
}

func orShow(work func() error, show func()) {
	if work() != nil {
		show()
	}
}

func (d *desktop) togglePause() {
	if doing := d.client.doing(); doing != nil {
		if d.panel.SetPaused(!doing.Paused) != nil {
			d.showPanel()
		}
	}
}

func linkIn(args []string) *pairLink {
	if link, err := parsePairLink(linkArgument(args)); err == nil {
		return &link
	}
	return nil
}

func linkArgument(args []string) string {
	for _, arg := range args {
		if _, err := parsePairLink(arg); err == nil {
			return arg
		}
	}
	return ""
}

func (d *desktop) launched(args []string) {
	if d.late.takes(args) {
		return
	}
	link := linkIn(args)
	if link == nil {
		d.showTaskto()
		return
	}
	d.askedToPair(*link)
}

func (d *desktop) begin(first opening, args []string) {
	if linkIn(args) != nil {
		d.launched(args)
	}
	if first.taskto && !d.panel.offered() {
		d.showTaskto()
	}
}

func (d *desktop) showTaskto() {
	if d.panel.OpenTaskto() != nil {
		d.showPanel()
	}
}

func (d *desktop) tasktoGone(failed bool) {
	d.signIn.end()
	if failed || !d.inReach(trayShown()) {
		d.showPanel()
	}
}

func (d *desktop) inReach(tray bool) bool {
	return d.withoutPanel(tray) || d.local.IsVisible()
}

func (d *desktop) withoutPanel(tray bool) bool { return tray || d.taskto.isOpen() }

func (d *desktop) showPanelUnlessTaskto() { unless(d.taskto.isOpen, d.showPanel) }

func unless(holds func() bool, act func()) {
	if !holds() {
		act()
	}
}

func (d *desktop) showPanel() {
	d.local.Show()
	d.local.Focus()
}

func (d *desktop) hidePanel() {
	d.local.Hide()
	d.local.SetTitle(d.tray.words.say("this_computer"))
}

func (d *desktop) openTaskto(server string) error {
	if server == "" {
		d.showPanel()
		return nil
	}
	d.signIn.keepOnly(server)
	return d.taskto.open(server)
}

func (d *desktop) shutdown() {
	var ending sync.WaitGroup
	ending.Go(d.signIn.end)
	ending.Go(d.taskto.close)
	ending.Go(d.client.stop)
	ending.Go(func() { waitAtMost(&d.updating, updateStopWait) })
	ending.Wait()
}

const updateStopWait = 5 * time.Second

func waitAtMost(work *sync.WaitGroup, limit time.Duration) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		work.Wait()
	}()
	select {
	case <-done:
	case <-time.After(limit):
	}
}
