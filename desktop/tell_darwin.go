package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

func tellPerson(text string) {
	fmt.Fprintln(os.Stderr, text)
	_ = exec.Command("/usr/bin/osascript", "-e", "display alert \"taskto\" message "+strconv.Quote(text)+" giving up after 60").Run()
}
