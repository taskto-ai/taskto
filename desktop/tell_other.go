//go:build !windows && !darwin

package main

import (
	"fmt"
	"os"
)

func tellPerson(text string) { fmt.Fprintln(os.Stderr, text) }
