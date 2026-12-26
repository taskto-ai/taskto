package main

import "github.com/wailsapp/wails/v3/pkg/application"

type updateItem struct {
	item *application.MenuItem
	last string
}

func (w words) updateLabel(u Update) (label string, ready bool) {
	switch u.State {
	case updateReady, updateWaiting:
		return w.say("update_restart", "{version}", u.Available), true
	case updateManual, updateFailed:
		if u.Available != "" {
			return w.say("update_there", "{version}", u.Available), false
		}
	}
	return w.say("updates"), false
}

func (d *desktop) addUpdateItem(menu *application.Menu) {
	label, _ := d.tray.words.updateLabel(d.panel.updates.look())
	d.tray.update = updateItem{last: label, item: menu.Add(label).OnClick(func(*application.Context) {
		if _, ready := d.tray.words.updateLabel(d.panel.updates.look()); ready {
			d.panel.RestartToUpdate()
			return
		}
		d.showPanel()
	})}
}

func (i *updateItem) show(label string) {
	if label != i.last {
		i.last = label
		i.item.SetLabel(label)
	}
}
