//go:build !unix

package cliworker

import "io"

func runPrecheck(helperRequest, Layout, io.Writer) error { return errUnsupported }
