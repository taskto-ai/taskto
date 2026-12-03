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
	for {
		body, err := readPairFrame(request)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		status, phrase := pairFailed, ""
		if req, err := decodePairRequest(body); err == nil {
			status, phrase = handle(ctx, req)
		}
		out, err := encodePairReply(status, phrase)
		if err != nil {
			out, _ = encodePairReply(pairFailed, "")
		}
		if _, err := reply.Write(out); err != nil {
			return err
		}
	}
}

func gatePairIntake() error {
	request, reply, err := claimGatePairPipes()
	if err != nil {
		return err
	}
	defer func() { _ = request.Close() }()
	defer func() { _ = reply.Close() }()
	return servePairRequests(context.Background(), request, reply, func(context.Context, pairRequest) (pairStatus, string) {
		return pairFailed, ""
	})
}
