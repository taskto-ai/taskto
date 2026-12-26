//go:build unix

package main

import "syscall"

const canRestart = true

func replaceProcess(program string, args, environ []string) error {
	return syscall.Exec(program, args, environ)
}
