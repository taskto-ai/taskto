//go:build !unix

package cliworker

import (
	"io"
	"os"
)

const supported = false

func socketPair() (*os.File, *os.File, error) { return nil, nil, errUnsupported }

func setUmask(int) {}

func ownedBy(string, int, bool) bool { return false }

func chdirHeld() error { return errUnsupported }

func (*Worker) checkLegacyOwners(int) error { return errUnsupported }

func runFilesOp(helperRequest, Layout, *os.File, io.Writer) error { return errUnsupported }
