//go:build !windows && !(darwin && cgo)

package main

import "os"

func systemLanguages() []string { return localeLanguages(os.Getenv) }
