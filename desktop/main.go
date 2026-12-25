package main

import (
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed panel
var panelFiles embed.FS

func main() {
	program := flag.String("taskto", besideThisProgram(), "the taskto program to run as this computer's client")
	open := flag.Bool("open", false, "open the taskto window at start")
	window := flag.String("window", "", "only show this server's window, until standard input closes (the app starts this itself)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if startedElevated() {
		os.Exit(1)
	}
	if *showVersion {
		fmt.Println(version)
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
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	data := filepath.Join(config, "taskto-desktop")
	if window != "" {
		return runWindow(window, data, os.Stdin)
	}
	return run(program, data, open, args)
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
	state  *application.MenuItem
	pause  *application.MenuItem
}

func run(program, data string, open bool, args []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	stateDir, err := clientStateDir()
	if err != nil {
		return err
	}
	assets, err := fs.Sub(panelFiles, "panel")
	if err != nil {
		return err
	}
	d := &desktop{gate: &panelGate{}, taskto: &tasktoWindow{program: self, output: os.Stderr}}
	d.client = newLocalClient(program, func() { d.refresh() })
	d.panel = &Panel{client: d.client, stateDir: stateDir, settings: settingsFile{filepath.Join(data, "settings.json")}, openTaskto: d.openTaskto}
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
		OnShutdown: d.shutdown,
	})
	d.local = d.app.Window.NewWithOptions(application.WebviewWindowOptions{Name: "panel", Title: "This computer", Width: 760, Height: 720, URL: "/"})
	d.gate.allow(d.local.ID())
	hideOnClose(d.local)
	d.tray()
	d.app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) { d.launched([]string{e.Context().URL()}) })
	d.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		if paired(stateDir) {
			_ = d.client.start()
		}
		d.launched(args)
		if open {
			_ = d.panel.OpenTaskto()
		}
	})
	return d.app.Run()
}

func hideOnClose(window *application.WebviewWindow) {
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
	})
}

func (d *desktop) tray() {
	menu := d.app.NewMenu()
	d.state = menu.Add("Client: stopped").SetEnabled(false)
	menu.AddSeparator()
	menu.Add("Open taskto").OnClick(func(*application.Context) { go func() { _ = d.panel.OpenTaskto() }() })
	menu.Add("This computer").OnClick(func(*application.Context) { d.showPanel() })
	menu.AddSeparator()
	menu.Add("Start client").OnClick(func(*application.Context) { go func() { _ = d.client.start() }() })
	d.pause = menu.Add(pauseLabel(nil)).SetEnabled(false).OnClick(func(*application.Context) { go d.togglePause() })
	menu.Add("Stop client").OnClick(func(*application.Context) { go d.client.stop() })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { d.app.Quit() })
	tray := d.app.SystemTray.New()
	setTrayIcon(tray)
	tray.SetMenu(menu)
	tray.SetTooltip("taskto")
}

func (d *desktop) refresh() {
	if d.state == nil {
		return
	}
	application.InvokeAsync(func() {
		state, _ := d.client.snapshot()
		doing := d.client.doing()
		d.state.SetLabel(clientLabel(state, doing))
		d.pause.SetLabel(pauseLabel(doing)).SetEnabled(doing != nil)
	})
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
	ending.Wait()
}
