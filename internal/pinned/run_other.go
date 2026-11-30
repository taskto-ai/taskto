//go:build !unix

package pinned

import "os/exec"

const groupsSupported = false

func newGroup(*exec.Cmd) {}
