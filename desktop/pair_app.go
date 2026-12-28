package main

import "log"

func (d *desktop) askedToPair(link pairLink) {
	d.panel.offer(link)
	log.Print("a pairing link arrived")
	d.tray.refresh()
	d.showPanel()
}

func (d *desktop) showFolders() {
	d.panel.askForFolders()
	d.showPanel()
}
