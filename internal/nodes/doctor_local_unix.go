//go:build linux || darwin

package nodes

import (
	"bytes"
	"context"
	"encoding/json"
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

func parseDoctorJSON(data []byte) ([]DoctorLine, error) {
	var report struct {
		Checks []struct {
			Code   string `json:"code"`
			Result string `json:"result"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return nil, err
	}
	pairs := make([][2]string, len(report.Checks))
	for i, c := range report.Checks {
		pairs[i] = [2]string{c.Code, c.Result}
	}
	return doctorLinesOf(pairs), nil
}
