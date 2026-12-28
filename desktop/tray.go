package main

import (
	"context"
	"embed"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	trayEvery      = 5 * time.Second
	trayLostChecks = 2
)

//go:embed tray/*.png
var trayPictures embed.FS

func trayPicture(kind string, state trayState) []byte {
	data, err := trayPictures.ReadFile("tray/" + kind + "-" + string(state) + ".png")
	if err != nil {
		return nil
	}
	return data
}

type tray struct {
	words words
	icon  *application.SystemTray
	line  *application.MenuItem
	pause *application.MenuItem
	start *application.MenuItem
	stop  *application.MenuItem
	kick  chan struct{}
	last  trayLook

	update updateItem
}

func newTray(w words) *tray { return &tray{words: w, kick: make(chan struct{}, 1)} }

func (t *tray) refresh() {
	select {
	case t.kick <- struct{}{}:
	default:
	}
}

func (t *tray) follow(ctx context.Context, every time.Duration, check func()) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		check()
		select {
		case <-ctx.Done():
			return
		case <-t.kick:
		case <-ticker.C:
		}
	}
}

func (t *tray) show(look trayLook) {
	if look == t.last {
		return
	}
	before := t.last
	t.last = look
	t.line.SetLabel(look.line)
	t.pause.SetLabel(look.pause).SetEnabled(look.canPause)
	t.start.SetEnabled(look.canStart)
	t.stop.SetEnabled(look.canStop)
	if look.shown {
		t.icon.SetTooltip(look.tooltip)
		if look.state != before.state || !before.shown {
			setTrayIcon(t.icon, look.state)
		}
	}
}

func (d *desktop) buildTray() {
	w, menu := d.tray.words, d.app.NewMenu()
	look := w.lookBeside(d.facts(), d.panel.beside(), true)
	d.tray.line = menu.Add(look.line).SetEnabled(false)
	menu.AddSeparator()
	menu.Add(w.say("open_taskto")).OnClick(func(*application.Context) { go d.showTaskto() })
	menu.Add(w.say("this_computer")).OnClick(func(*application.Context) { d.showPanel() })
	menu.AddSeparator()
	d.tray.start = menu.Add(w.say("start_client")).SetEnabled(look.canStart).OnClick(func(*application.Context) { go orShow(d.panel.Start, d.showPanel) })
	d.tray.pause = menu.Add(look.pause).SetEnabled(look.canPause).OnClick(func(*application.Context) { go d.togglePause() })
	d.tray.stop = d.addStop(func(label string, click func()) *application.MenuItem {
		return menu.Add(label).SetEnabled(look.canStop).OnClick(func(*application.Context) { go click() })
	})
	menu.AddSeparator()
	d.addUpdateItem(menu)
	menu.Add(w.say("quit")).OnClick(func(*application.Context) { go d.quit.request() })
	d.tray.icon = d.app.SystemTray.New()
	nameTray(d.tray.icon)
	setTrayIcon(d.tray.icon, look.state)
	d.tray.icon.SetMenu(menu)
	d.tray.icon.SetTooltip(look.tooltip)
	if runtime.GOOS != "darwin" {
		d.tray.icon.OnClick(func() { go d.showTaskto() })
	}
}

func (d *desktop) addStop(add func(label string, click func()) *application.MenuItem) *application.MenuItem {
	return add(d.tray.words.say("stop_client"), d.stop.request)
}

func (d *desktop) facts() trayFacts {
	view := d.panel.Overview()
	return trayFacts{paired: view.Paired, offered: view.Pending != "", client: view.Client, tunnel: view.Tunnel, doing: view.Activity, refuses: view.Refuses}
}

func (d *desktop) followTray(ctx context.Context) {
	var lost trayLoss
	d.tray.follow(ctx, trayEvery, func() {
		shown := trayShown()
		look := d.tray.words.lookBeside(d.facts(), d.panel.beside(), shown)
		label, _ := d.tray.words.updateLabel(d.panel.updates.look())
		application.InvokeAsync(func() {
			if ctx.Err() == nil {
				d.tray.show(look)
				d.tray.update.show(label)
			}
		})
		d.taskto.sayComputer()
		if lost.see(d.inReach(shown), time.Now()) {
			d.local.Show()
		}
	})
}

type trayLoss struct {
	missed int
	since  time.Time
}

func (l *trayLoss) see(shown bool, now time.Time) bool {
	if shown {
		l.missed = 0
		return false
	}
	if l.missed > 0 && now.Sub(l.since) < trayEvery/2 {
		return false
	}
	l.missed++
	l.since = now
	return l.missed == trayLostChecks
}

type closing struct {
	shown func() bool
	hide  func()
	quit  func()
}

func (c *closing) request() {
	if c.shown() {
		c.hide()
		return
	}
	c.quit()
}
