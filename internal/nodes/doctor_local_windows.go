package nodes

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"strings"
)

var WindowsProtectedDoctor func(io.Writer) error

func nodeLocalDoctor(ctx context.Context) []DoctorLine {
	done := make(chan []DoctorLine, 1)
	go func() { done <- readLocalDoctor() }()
	select {
	case lines := <-done:
		return lines
	case <-ctx.Done():
		return nil
	}
}

func readLocalDoctor() []DoctorLine {
	var out bytes.Buffer
	switch {
	case refuseProtectedInstall() == nil:
		_ = DoctorNode(&out)
	case WindowsProtectedDoctor != nil:
		_ = WindowsProtectedDoctor(&out)
	default:
		return nil
	}
	return doctorLinesOf(windowsDoctorPairs(&out))
}

func windowsDoctorPairs(out io.Reader) [][2]string {
	var pairs [][2]string
	scanner := bufio.NewScanner(out)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		result, code := fields[0], fields[1]
		switch {
		case code == "installation":
			code = "install"
		case code == "install-complete":
			code, result = "install", "ok"
		case strings.HasPrefix(code, "install-") && code != "install-kind", code == "uninstall-pending":
			code, result = "install", "failed"
		}
		pairs = append(pairs, [2]string{code, result})
	}
	return pairs
}
