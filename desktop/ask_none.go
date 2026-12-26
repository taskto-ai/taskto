//go:build !windows && !(darwin && cgo) && !(linux && gtk3)

package main

func askPerson(string, string, string, string) bool { return true }
