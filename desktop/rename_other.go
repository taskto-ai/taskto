//go:build !windows

package main

import "os"

var renameFile = os.Rename
