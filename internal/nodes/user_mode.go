package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"

	"taskto.ai/taskto/internal/cliowner"
)

const serveLockName = "serve.lock"

const userRecovery = "run taskto node unpair, then pair again"

const unpairedMessage = "This computer is no longer paired. Remove it in Settings too if it is still listed, then pair again with a new code."

var errServeRunning = errors.New("a taskto node is already running for this account (taskto node serve, or the protected install): stop it first")

var errUserModeProtected = errors.New("this computer has a protected install of the node: uninstall it first")

var errUserPairRequest = errors.New("the server address, the pairing code or the name is not valid")

const userInstall = "user"

func runUserMode(parent context.Context, sweep func() error, tunnel gateTunnel, node func(context.Context, net.Conn, cliowner.Account, pairingMark) error) error {
	if sweep != nil {
		if err := sweep(); err != nil {
			return fmt.Errorf("stop what an earlier run left: %w", err)
		}
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	gateSide, nodeSide := net.Pipe()
	gateEnd, nodeEnd := make(chan error, 1), make(chan error, 1)
	go func() { gateEnd <- tunnel.run(ctx, gateSide) }()
	go func() { nodeEnd <- serveUserNode(ctx, nodeSide, node) }()
	var first, second error
	select {
	case first = <-gateEnd:
		cancel()
		_ = nodeSide.Close()
		second = <-nodeEnd
	case first = <-nodeEnd:
		cancel()
		_ = gateSide.Close()
		second = <-gateEnd
	}
	if parent.Err() != nil {
		return nil
	}
	return errors.Join(ignoreCanceled(first), ignoreCanceled(second))
}

func serveUserNode(ctx context.Context, link net.Conn, node func(context.Context, net.Conn, cliowner.Account, pairingMark) error) error {
	account, mark, err := readPinFrame(link, pinCompleteWithin)
	if err != nil {
		_ = link.Close()
		return fmt.Errorf("read the paired account: %w", err)
	}
	return node(ctx, link, account, mark)
}

func ignoreCanceled(err error) error {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func redeemUserPairing(ctx context.Context, req pairRequest) (pairedNode, error) {
	return redeemPairingAs(ctx, req, pairHTTPSClient, pairLoopbackClient, userInstall)
}

func pairUserStore(ctx context.Context, store credentialStore, req pairRequest, out func(string), redeem func(context.Context, pairRequest) (pairedNode, error)) error {
	status, phrase := redeemAndKeep(ctx, store, req, redeem)
	switch status {
	case pairPaired:
		out(fmt.Sprintf("Paired. Confirm the computer in Settings when it shows this phrase: %s", phrase))
		out("Then run: taskto node serve")
		return nil
	case pairRefused:
		return errors.New("the server refused the code: it may be used, expired or wrong")
	case pairAlreadyPaired:
		return errors.New("this computer is already paired for this account: if it was rejected, removed or expired in Settings, run taskto node unpair, then pair again")
	case pairBusy:
		return errors.New("another pairing is in progress")
	}
	return errors.New("pairing failed: the server could not be reached or its reply was not valid")
}
