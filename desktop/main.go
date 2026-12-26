package main

import (
	"context"
	"flag"
	"fmt"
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
	open := flag.Bool("open", false, "open the taskto window at start")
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

	updating sync.WaitGroup
}

func run(program, data string, open bool, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	at := findPlace(self, os.Getenv)
	onTrial, outcome, goesOn := startAfterUpdate(data, at)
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
	d := &desktop{gate: &panelGate{}, taskto: &tasktoWindow{program: self, output: os.Stderr}, tray: newTray(systemWords()), trial: onTrial}
	d.client = newLocalClient(program, d.clientChanged)
	d.endings(d.askTo)
	d.panel = &Panel{openPage: func(address string) error { return d.app.Browser.OpenURL(address) }, client: d.client, stateDir: stateDir, settings: settingsFile{filepath.Join(data, "settings.json")}, openTaskto: d.openTaskto, quit: d.quit.request, hasTray: saidOnce(panelShows, d.panelAsks), pairingOff: pairingIsOff}
	hidden := d.prepareUpdates(data, at, outcome)
	following, stopFollowing := context.WithCancel(context.Background())
	defer stopFollowing()
	d.app = application.New(application.Options{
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
	})
	d.local = d.app.Window.NewWithOptions(application.WebviewWindowOptions{Name: "panel", Title: d.tray.words.say("this_computer"), Width: 760, Height: 720, URL: "/", Hidden: hidden})
	d.gate.allow(d.local.ID())
	d.onClose()
	d.askFromAppMenu()
	d.buildTray()
	d.app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) { d.launched([]string{e.Context().URL()}) })
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		if !hidden {
			d.launched(args)
		}
		go orShow(d.beginClient, d.showPanel)
		d.updating.Go(func() { d.followUpdates(following) })
		go d.panel.followService(following, serviceEvery)
		go d.followTray(following)
		if open || d.trial != nil && d.trial.journal.Window {
			_ = d.panel.OpenTaskto()
		}
	})
	return d.app.Run()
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
	closed := &closing{shown: trayShown, hide: func() { d.local.Hide() }, quit: d.quit.request}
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
	d.quit = &ending{question: asked, running: d.client.doing, ask: ask("quit"), end: func(agreed bool) { d.endsForGood(agreed); d.app.Quit() }}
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

func (d *desktop) launched(args []string) {
	for _, arg := range args {
		if link, err := parsePairLink(arg); err == nil {
			d.panel.offer(link)
			log.Print("a pairing link arrived")
			d.tray.refresh()
			break
		}
	}
	d.showPanel()
}

func (d *desktop) showPanel() {
	d.local.Show()
	d.local.Focus()
}

func (d *desktop) openTaskto(server string) error {
	if server == "" {
		d.showPanel()
		return nil
	}
	return d.taskto.open(server)
}

func (d *desktop) shutdown() {
	var ending sync.WaitGroup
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
