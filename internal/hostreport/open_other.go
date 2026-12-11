//go:build !unix

package hostreport

import "errors"

func readFile(string, string, uint32) ([]byte, error) {
	return nil, errors.New("the host report is not supported on this system")
}

func refusedOpen(error) bool { return false }
