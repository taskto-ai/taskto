//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

var (
	errDoctorFailed     = errors.New("some checks failed")
	errDoctorNotChecked = errors.New("not checked")
	errDoctorServer     = errors.New("the server did not answer")
)

func probeServer(server string) error {
	return probeServerWith(pairHTTPSClient, pairLoopbackClient, server)
}

func probeServerWith(secure, loopback *http.Client, server string) error {
	if validPairServer(server) != nil {
		return errPairRequest
	}
	target, err := url.Parse(server)
	if err != nil {
		return err
	}
	client := secure
	if target.Scheme == "http" {
		client = loopback
	}
	ctx, cancel := context.WithTimeout(context.Background(), pairHTTPTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(server, "/")+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return errDoctorServer
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errDoctorServer
	}
	return nil
}
