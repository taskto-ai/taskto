package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"taskto.ai/taskto/internal/nodereport"
)

var (
	errPairAccountRequest = errors.New("the server's address or the pairing code is not valid: the address is https, and the code is eight groups of four")
	errPairAccountBusy    = errors.New("the server was asked too often: wait some minutes and try again")
)

func PairingCodeAccount(server, code string) (nodereport.PairingAccount, error) {
	ctx, cancel := context.WithTimeout(context.Background(), pairRedeemTimeout)
	defer cancel()
	return pairingCodeAccount(ctx, server, code, pairHTTPSClient, pairLoopbackClient)
}

func pairingCodeAccount(ctx context.Context, server, code string, secure, loopback *http.Client) (nodereport.PairingAccount, error) {
	var none nodereport.PairingAccount
	if !validPairCode(code) || validPairServer(server) != nil {
		return none, errPairAccountRequest
	}
	resp, err := postPairing(ctx, server, "/node/pair/account", map[string]any{"code": code}, secure, loopback)
	if err != nil {
		return none, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return decodePairingAccount(resp.Body)
	case http.StatusNotFound:
		return nodereport.PairingAccount{State: nodereport.CodeRefused}, nil
	case http.StatusMethodNotAllowed:
		return nodereport.PairingAccount{State: nodereport.CodeUnsupported}, nil
	case http.StatusTooManyRequests:
		return none, errPairAccountBusy
	}
	return none, errPairReply
}

func decodePairingAccount(r io.Reader) (nodereport.PairingAccount, error) {
	var none nodereport.PairingAccount
	data, err := io.ReadAll(io.LimitReader(r, pairReplyLimit+1))
	if err != nil || len(data) > pairReplyLimit {
		return none, errPairReply
	}
	fields, ok := readPairReplyFields(data, 1)
	found := nodereport.PairingAccount{State: nodereport.CodeValid}
	if !ok || json.Unmarshal(fields["account"], &found.Account) != nil || !nodereport.ValidAccount(found.Account) {
		return none, errPairReply
	}
	return found, nil
}
