package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"taskto.ai/taskto/internal/gallery"
)

func main() {
	dir := flag.String("dir", ".", "repository containing manifest.json, apps and skills")
	previous := flag.String("previous", "", "last published catalog.json")
	first := flag.Bool("first", false, "initial publication without a previous catalog")
	check := flag.Bool("check", false, "check catalog.json against a fresh build")
	flag.Parse()
	if err := run(*dir, *previous, *first, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir, previous string, first, check bool) error {
	if first == (previous != "") {
		return errors.New("choose exactly one of -previous and -first")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var prior []byte
	if !first {
		prior, err = gallery.Previous(previous)
		if err != nil {
			return err
		}
	}
	raw, err := gallery.Build(root, prior, time.Now())
	if err != nil {
		return err
	}
	if check {
		return gallery.CheckBuild(root, raw)
	}
	_, err = os.Stdout.Write(raw)
	return err
}
