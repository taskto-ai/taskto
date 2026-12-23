package nodes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	relayPostTimeout = 60 * time.Second
	relayPollTimeout = 15 * time.Second
)

var errRelayRefused = errors.New("the relay call was refused")

type gatePin struct {
	account cliowner.Account
	origin  string
	mark    pairingMark
}

func pinOf(record gateRecord) gatePin {
	return gatePin{account: record.account, origin: strings.TrimSuffix(record.server, "/"), mark: pairingMarkOf(record.credential)}
}

type gateRelay struct {
	load             func() (gateRecord, recordState)
	secure, loopback *http.Client
	post, poll       time.Duration
}

func productionGateRelay(load func() (gateRecord, recordState)) *gateRelay {
	return &gateRelay{load: load, secure: pairHTTPSClient, loopback: pairLoopbackClient, post: relayPostTimeout, poll: relayPollTimeout}
}

func (r *gateRelay) operations(pinned func() gatePin) gateOperations {
	return gateOperations{
		relayOpMCP: func(ctx context.Context, body []byte) ([]byte, error) {
			call, ok := decodeMCPBody(body)
			if !ok {
				return nil, errRelayRefused
			}
			return r.send(ctx, pinned, call, "/node/mcp", call.message, r.post)
		},
		relayOpApproval: func(ctx context.Context, body []byte) ([]byte, error) {
			call, ok := decodePollBody(body)
			if !ok {
				return nil, errRelayRefused
			}
			return r.send(ctx, pinned, call, "/node/mcp/approvals/"+call.approval, nil, r.poll)
		},
	}
}

func (r *gateRelay) send(ctx context.Context, pinned func() gatePin, call relayCall, path string, body []byte, limit time.Duration) ([]byte, error) {
	pin := pinned()
	record, state := r.load()
	if state != recordPaired || pinOf(record) != pin {
		return nil, errRelayRefused
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pin.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, errRelayRefused
	}
	req.Header.Set("Authorization", "Bearer "+record.credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Taskto-Tools-Token", call.token)
	if call.approval != "" && path == "/node/mcp" {
		req.Header.Set("X-Taskto-Approval", call.approval)
	}
	client := r.secure
	if req.URL.Scheme == "http" {
		client = r.loopback
	}
	unbounded := *client
	unbounded.Timeout = 0
	resp, err := unbounded.Do(req)
	if err != nil {
		return nil, errRelayRefused
	}
	defer func() { _ = resp.Body.Close() }()
	if !validRelayStatus(resp.StatusCode) {
		return nil, errRelayRefused
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, relayReplyLimit+1))
	if err != nil || bytes.Contains(data, []byte(record.credential)) || bytes.Contains(data, []byte(call.token)) {
		return nil, errRelayRefused
	}
	return encodeRelayReply(resp.StatusCode, data), nil
}
