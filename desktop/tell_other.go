//go:build !windows && !darwin && !(linux && gtk3)

package main

import (
	"fmt"
	"os"
)

func tellPerson(text string) { fmt.Fprintln(os.Stderr, text) }
