//go:build linux || darwin || windows

package main

const withAppFlag = "--with-app"

func servesTheApp(args []string) ([]string, bool) {
	if len(args) > 0 && args[0] == withAppFlag {
		return args[1:], true
	}
	return args, false
}
