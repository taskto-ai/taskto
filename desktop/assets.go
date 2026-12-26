package main

import (
	"embed"
	"io/fs"
)

//go:embed all:panel/dist
var panelBuild embed.FS

//go:embed panel/placeholder
var panelPlaceholder embed.FS

func panelAssets() (fs.FS, error) {
	built, err := fs.Sub(panelBuild, "panel/dist")
	if err != nil {
		return nil, err
	}
	placeholder, err := fs.Sub(panelPlaceholder, "panel/placeholder")
	if err != nil {
		return nil, err
	}
	return pickPanel(built, placeholder), nil
}

func pickPanel(built, placeholder fs.FS) fs.FS {
	if _, err := fs.Stat(built, "index.html"); err == nil {
		return built
	}
	return placeholder
}
