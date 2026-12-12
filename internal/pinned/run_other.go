//go:build !unix

package pinned

import "os/exec"

const groupsSupported = false

func NewGroup(*exec.Cmd) {}
