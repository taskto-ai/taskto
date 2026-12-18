//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"io"
)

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
	if host, err := productionUserDoctorHost(io.Discard); err == nil && refuseProtectedInstall(host.marker) == nil {
		host.update = nil
		_ = userDoctorOn(host, "", true, &out)
	} else {
		_ = Doctor("", true, &out)
	}
	lines, err := parseDoctorJSON(out.Bytes())
	if err != nil {
		return nil
	}
	return lines
}
