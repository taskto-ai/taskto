//go:build !linux && !windows && !darwin

package main

import (
	"context"
	"errors"
	"io"
)

func findPlace(string, func(string) string) place { return place{} }

type systemPlatform struct{}

var errNoPlatform = errors.New("this system has no package")

func prepareUpdate(context.Context, journal, updateFolder) error { return errNoPlatform }

func (systemPlatform) replace(journal, updateFolder) error { return errNoPlatform }

func (systemPlatform) restore(journal, updateFolder) error { return errNoPlatform }

func (systemPlatform) launch(journal, io.Writer) (launched, error) {
	return launched{}, errNoPlatform
}

func startCommand(_ place, self string) (string, []string) { return self, nil }

func (systemPlatform) settled(journal, updateFolder) {}

func (systemPlatform) left() {}

func helperProgram(updateFolder) (string, error) { return "", errNoPlatform }

func cleanEnvironment(env []string) []string { return env }
