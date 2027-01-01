package main

import (
	"os"

	"taskto.ai/taskto/internal/winsec"
)

func renameFile(from, to string) error { return renameOnceFree(from, to, os.Rename) }

func renameOnceFree(from, to string, rename func(from, to string) error) error {
	return winsec.WaitShared(func() error { return rename(from, to) })
}
