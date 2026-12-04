//go:build !linux && !darwin

package browser

import "errors"

var errUnsupportedSystem = errors.New("process records need Linux or macOS")

func processStart(int) (string, error) { return "", errUnsupportedSystem }

func bootID() (string, error) { return "", errUnsupportedSystem }
