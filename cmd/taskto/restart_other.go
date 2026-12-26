//go:build !unix

package main

import "errors"

const canRestart = false

func replaceProcess(string, []string, []string) error {
	return errors.New("this system can't replace a running program")
}
