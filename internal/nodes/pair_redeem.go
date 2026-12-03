package nodes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"

	"taskto.ai/taskto/internal/egress"
)

const (
	pairReplyLimit        = 4096
	pairHTTPTimeout       = 15 * time.Second
	pairCredentialLength  = 43
	pairProtocol          = 1
	pairLoopbackAddresses = "127.0.0.0/8,::1/128"
	pairRedeemTimeout     = 20 * time.Second
)

var (
	GateVersion               = "unknown"
	errPairServerRefused      = errors.New("the server refused the code")
	errPairReply              = errors.New("invalid pairing reply")
	errGateCredentialExists   = errors.New("a credential already exists")
	errGateCredentialUnusable = errors.New("the credential entry is not a file")
	errGatePairBusy           = errors.New("another pairing is in progress")
	pairHTTPSPolicy           = egress.MustParse("public," + pairLoopbackAddresses)
	pairLoopbackPolicy        = egress.MustParse(pairLoopbackAddresses)
	pairHTTPSClient           = pairHTTPSPolicy.Client(pairHTTPTimeout)
	pairLoopbackClient        = pairLoopbackPolicy.Client(pairHTTPTimeout)
)

type credentialStore interface {
	lock() (func(), error)
	exists() (bool, error)
	write(credential string) error
}

type pairedNode struct {
	credential string
	phrase     string
}

func redeemPairing(ctx context.Context, req pairRequest) (pairedNode, error) {
	return redeemPairingWith(ctx, req, pairHTTPSClient, pairLoopbackClient)
}

func redeemPairingWith(ctx context.Context, req pairRequest, secure, loopback *http.Client) (pairedNode, error) {
	if err := req.validate(); err != nil {
		return pairedNode{}, err
	}
	target, err := url.Parse(req.Server)
	if err != nil {
		return pairedNode{}, errPairRequest
	}
	client := secure
	if target.Scheme == "http" {
		client = loopback
	}
	body, err := json.Marshal(map[string]any{"code": req.Code, "name": req.Name, "os": runtime.GOOS, "arch": runtime.GOARCH, "version": GateVersion, "protocol": pairProtocol})
	if err != nil {
		return pairedNode{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(req.Server, "/")+"/node/pair", bytes.NewReader(body))
	if err != nil {
		return pairedNode{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	resp, err := client.Do(httpReq)
	if err != nil {
		return pairedNode{}, errors.New("the server could not be reached")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return pairedNode{}, errPairServerRefused
	}
	if resp.StatusCode != http.StatusCreated {
		return pairedNode{}, errPairReply
	}
	return decodePairReply(io.LimitReader(resp.Body, pairReplyLimit+1))
}

func decodePairReply(r io.Reader) (pairedNode, error) {
	data, err := io.ReadAll(r)
	if err != nil || len(data) > pairReplyLimit {
		return pairedNode{}, errPairReply
	}
	var reply struct {
		NodeID     int64  `json:"node_id"`
		Credential string `json:"credential"`
		Phrase     string `json:"phrase"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&reply); err != nil {
		return pairedNode{}, errPairReply
	}
	if _, err := d.Token(); err != io.EOF {
		return pairedNode{}, errPairReply
	}
	_, err = base64.RawURLEncoding.Strict().DecodeString(reply.Credential)
	if reply.NodeID <= 0 || err != nil || len(reply.Credential) != pairCredentialLength || !validPairPhrase(reply.Phrase) {
		return pairedNode{}, errPairReply
	}
	return pairedNode{reply.Credential, reply.Phrase}, nil
}

func redeemAndKeep(ctx context.Context, state credentialStore, req pairRequest, redeem func(context.Context, pairRequest) (pairedNode, error)) (pairStatus, string) {
	unlock, err := state.lock()
	if errors.Is(err, errGatePairBusy) {
		return pairBusy, ""
	}
	if err != nil {
		return pairFailed, ""
	}
	defer unlock()
	exists, err := state.exists()
	if err != nil {
		return pairFailed, ""
	}
	if exists {
		return pairAlreadyPaired, ""
	}
	ctx, cancel := context.WithTimeout(ctx, pairRedeemTimeout)
	defer cancel()
	node, err := redeem(ctx, req)
	if errors.Is(err, errPairServerRefused) {
		return pairRefused, ""
	}
	if err != nil {
		return pairFailed, ""
	}
	switch err := state.write(node.credential); {
	case errors.Is(err, errGateCredentialExists):
		return pairAlreadyPaired, ""
	case err != nil:
		return pairFailed, ""
	}
	return pairPaired, node.phrase
}
