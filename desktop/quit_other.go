//go:build !(darwin && cgo)

package main

func personQuits() bool { return false }
