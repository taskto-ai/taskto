//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

var errGatePairPipes = errors.New("invalid gate pairing descriptors")

func checkGatePairPipe(fd int, access int) error {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || !descriptorIsPipe(fd) || flags&pathOpenFlag != 0 || flags&unix.O_ACCMODE != access {
		return errGatePairPipes
	}
	return nil
}

func checkGatePairPipes() error {
	if err := checkGatePairPipe(gatePairRequestFD, unix.O_RDONLY); err != nil {
		return err
	}
	if err := checkGatePairPipe(gatePairReplyFD, unix.O_WRONLY); err != nil {
		return err
	}
	var request, reply unix.Stat_t
	if unix.Fstat(gatePairRequestFD, &request) != nil || unix.Fstat(gatePairReplyFD, &reply) != nil || (request.Dev == reply.Dev && request.Ino == reply.Ino) {
		return errGatePairPipes
	}
	return nil
}

func claimGatePairPipes() (*os.File, *os.File, error) {
	if err := checkGatePairPipes(); err != nil {
		return nil, nil, err
	}
	for _, fd := range []int{gatePairRequestFD, gatePairReplyFD} {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			return nil, nil, errGatePairPipes
		}
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, flags|unix.FD_CLOEXEC); err != nil {
			return nil, nil, errGatePairPipes
		}
	}
	return os.NewFile(gatePairRequestFD, "gate pairing request"), os.NewFile(gatePairReplyFD, "gate pairing reply"), nil
}

type pairHandler func(context.Context, pairRequest) (pairStatus, string)

func servePairRequests(ctx context.Context, request io.Reader, reply io.Writer, handle pairHandler) error {
	var seq uint64
	for {
		body, err := readPairFrame(request)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		seq++
		status, phrase := pairFailed, ""
		if req, err := decodePairRequest(body); err == nil {
			status, phrase = handle(ctx, req)
		}
		out, err := encodeGateReply(seq, status, phrase)
		if err != nil {
			out, _ = encodeGateReply(seq, pairFailed, "")
		}
		if _, err := reply.Write(out); err != nil {
			return err
		}
	}
}

func gatePairHandler(metadata gateMetadata) pairHandler {
	return func(ctx context.Context, req pairRequest) (pairStatus, string) {
		state, err := openGateStateAt(GateStatePath, metadata.GateUID, metadata.GateGID)
		if err != nil {
			debugPair("open state: " + err.Error())
			return pairFailed, ""
		}
		defer func() { _ = state.Close() }()
		return redeemAndKeep(ctx, gateCredentials{state}, req, func(ctx context.Context, r pairRequest) (pairedNode, error) {
			n, err := redeemPairing(ctx, r)
			if err != nil {
				debugPair("redeem: " + err.Error())
			}
			return n, err
		})
	}
}

func debugPair(text string) {
	f, err := os.OpenFile("/private/tmp/taskto-gate-debug.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err == nil {
		_, _ = f.WriteString(text + "\n")
		_ = f.Close()
	}
}
