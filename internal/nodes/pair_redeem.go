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

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/egress"
)

const (
	pairReplyLimit        = 4096
	pairHTTPTimeout       = 15 * time.Second
	pairCredentialLength  = 43
	pairProtocol          = cliworker.NodeProtocol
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
	errGateFolderBusy         = errors.New("another program is using the folder of the pairing record")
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
	account    cliowner.Account
}

func redeemPairing(ctx context.Context, req pairRequest) (pairedNode, error) {
	return redeemPairingWith(ctx, req, pairHTTPSClient, pairLoopbackClient)
}

func redeemPairingWith(ctx context.Context, req pairRequest, secure, loopback *http.Client) (pairedNode, error) {
	return redeemPairingAs(ctx, req, secure, loopback, "")
}

func redeemPairingAs(ctx context.Context, req pairRequest, secure, loopback *http.Client, install string) (pairedNode, error) {
	if err := req.validate(); err != nil {
		return pairedNode{}, err
	}
	fields := map[string]any{"code": req.Code, "name": req.Name, "os": runtime.GOOS, "arch": runtime.GOARCH, "version": GateVersion, "protocol": pairProtocol}
	if install != "" {
		fields["install"] = install
	}
	resp, err := postPairing(ctx, req.Server, "/node/pair", fields, secure, loopback)
	if err != nil {
		return pairedNode{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return pairedNode{}, errPairServerRefused
	}
	if resp.StatusCode != http.StatusCreated {
		return pairedNode{}, errPairReply
	}
	return decodePairReply(resp.Body)
}

func postPairing(ctx context.Context, server, path string, fields map[string]any, secure, loopback *http.Client) (*http.Response, error) {
	target, err := url.Parse(server)
	if err != nil {
		return nil, errPairRequest
	}
	client := secure
	if target.Scheme == "http" {
		client = loopback
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(server, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("the server could not be reached")
	}
	return resp, nil
}

func decodePairReply(r io.Reader) (pairedNode, error) {
	data, err := io.ReadAll(io.LimitReader(r, pairReplyLimit+1))
	if err != nil || len(data) > pairReplyLimit {
		return pairedNode{}, errPairReply
	}
	fields, ok := readPairReplyFields(data, 5)
	if !ok {
		return pairedNode{}, errPairReply
	}
	var nodeID int64
	var credential, phrase string
	var account cliowner.Account
	if json.Unmarshal(fields["node_id"], &nodeID) != nil || json.Unmarshal(fields["credential"], &credential) != nil || json.Unmarshal(fields["phrase"], &phrase) != nil || json.Unmarshal(fields["user_id"], &account.User) != nil || json.Unmarshal(fields["identity"], &account.Identity) != nil {
		return pairedNode{}, errPairReply
	}
	if nodeID <= 0 || !validPairCredential(credential) || !validPairPhrase(phrase) || !account.Valid() {
		return pairedNode{}, errPairReply
	}
	return pairedNode{credential: credential, phrase: phrase, account: account}, nil
}

func readPairReplyFields(data []byte, count int) (map[string]json.RawMessage, bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	for d.More() {
		tok, err := d.Token()
		key, isString := tok.(string)
		if err != nil || !isString {
			return nil, false
		}
		if _, duplicate := fields[key]; duplicate {
			return nil, false
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, false
		}
		fields[key] = value
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	return fields, len(fields) == count
}

func validPairCredential(credential string) bool {
	if len(credential) != pairCredentialLength {
		return false
	}
	for i := 0; i < len(credential); i++ {
		c := credential[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(credential)
	return err == nil
}

var pairLockWait = 5 * time.Second

const pairLockRetry = 20 * time.Millisecond

func lockBusy(err error) bool {
	return errors.Is(err, errGatePairBusy) || errors.Is(err, errGateFolderBusy)
}

func lockWithin(ctx context.Context, state credentialStore, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		unlock, err := state.lock()
		if !lockBusy(err) || !time.Now().Before(deadline) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(pairLockRetry):
		}
	}
}

func redeemAndKeep(ctx context.Context, state credentialStore, req pairRequest, redeem func(context.Context, pairRequest) (pairedNode, error)) (pairStatus, string) {
	unlock, err := lockWithin(ctx, state, pairLockWait)
	if lockBusy(err) {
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
	switch err := state.write(gateRecord{credential: node.credential, server: req.Server, account: node.account}.encode()); {
	case errors.Is(err, errGateCredentialExists):
		return pairAlreadyPaired, ""
	case err != nil:
		return pairFailed, ""
	}
	return pairPaired, node.phrase
}
