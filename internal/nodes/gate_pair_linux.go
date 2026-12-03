package nodes

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

var errGatePairPipes = errors.New("invalid gate pairing descriptors")

func checkGatePairPipe(fd int, access int) error {
	var fs unix.Statfs_t
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil || unix.Fstatfs(fd, &fs) != nil || fs.Type != unix.PIPEFS_MAGIC || flags&unix.O_PATH != 0 || flags&unix.O_ACCMODE != access {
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

func gatePairIntake(metadata gateMetadata) error {
	request, reply, err := claimGatePairPipes()
	if err != nil {
		return err
	}
	defer func() { _ = request.Close() }()
	defer func() { _ = reply.Close() }()
	return servePairRequests(context.Background(), request, reply, func(ctx context.Context, req pairRequest) (pairStatus, string) {
		state, err := openGateStateAt(GateStatePath, metadata.GateUID, metadata.GateGID)
		if err != nil {
			return pairFailed, ""
		}
		defer func() { _ = state.Close() }()
		return redeemAndKeep(ctx, gateCredentials{state}, req, redeemPairing)
	})
}

func encodeGateReply(seq uint64, status pairStatus, phrase string) ([]byte, error) {
	reply, err := encodePairReply(status, phrase)
	if err != nil {
		return nil, err
	}
	return append(binary.BigEndian.AppendUint64(nil, seq), reply...), nil
}

func readGateReply(r io.Reader, seq uint64) (pairStatus, string, error) {
	var head [8]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, "", err
	}
	if binary.BigEndian.Uint64(head[:]) != seq {
		return 0, "", errPairRequest
	}
	return readPairReply(r)
}
