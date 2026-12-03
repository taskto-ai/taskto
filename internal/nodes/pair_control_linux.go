package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	pairControlDir      = "/run/taskto-node"
	pairControlSocket   = "control.sock"
	pairControlLock     = "control.lock"
	pairControlTimeout  = 5 * time.Second
	pairSubmitTimeout   = 30 * time.Second
	pairControlReplyMax = pairSubmitTimeout + pairControlTimeout
)

const pairOutcomeUnknownText = "pairing failed or its outcome is unknown: if Settings shows this computer waiting, remove it there and make a new code; if this computer says it is already paired, run taskto node uninstall first"

var (
	errPairControl        = errors.New("untrusted pairing control socket")
	errPairOutcomeUnknown = errors.New("pairing outcome unknown")
)

type pairSubmit func(body []byte) (pairStatus, string)

func checkPairControlDir(dir string, owner uint32) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errPairControl
	}
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != owner || st.Mode&07777 != 0700 {
		return errPairControl
	}
	return nil
}

func listenPairControl(dir string, owner uint32) (net.Listener, error) {
	if err := unix.Mkdir(dir, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return nil, err
	}
	if err := checkPairControlDir(dir, owner); err != nil {
		return nil, err
	}
	lock, err := unix.Open(filepath.Join(dir, pairControlLock), unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	var held unix.Stat_t
	if unix.Fstat(lock, &held) != nil || held.Uid != owner || held.Mode&unix.S_IFMT != unix.S_IFREG || unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = unix.Close(lock)
		return nil, errPairControl
	}
	listener, err := listenOwnedPairControl(dir, owner)
	if err != nil {
		_ = unix.Close(lock)
		return nil, err
	}
	return pairListener{listener, os.NewFile(uintptr(lock), "pairing control lock")}, nil
}

type pairListener struct {
	net.Listener
	lock *os.File
}

func (l pairListener) Close() error {
	err := l.Listener.Close()
	return errors.Join(err, l.lock.Close())
}

func listenOwnedPairControl(dir string, owner uint32) (net.Listener, error) {
	path := filepath.Join(dir, pairControlSocket)
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err == nil {
		if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Uid != owner {
			return nil, errPairControl
		}
		probe, err := (&net.Dialer{Timeout: pairControlTimeout}).DialContext(context.Background(), "unix", path)
		if err == nil {
			_ = probe.Close()
			return nil, errPairControl
		}
		if !errors.Is(err, unix.ECONNREFUSED) {
			return nil, errPairControl
		}
		if err := unix.Unlink(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, unix.ENOENT) {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", path)
	if err != nil {
		return nil, err
	}
	if err := unix.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) { cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}

func servePairControl(ctx context.Context, listener net.Listener, owner uint32, submit pairSubmit) {
	go func() {
		<-ctx.Done()
		_ = listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go handlePairControl(conn, owner, pairControlTimeout, submit)
	}
}

func handlePairControl(conn net.Conn, owner uint32, timeout time.Duration, submit pairSubmit) {
	defer func() { _ = conn.Close() }()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	if uid, err := peerUID(unixConn); err != nil || uid != owner {
		return
	}
	if conn.SetReadDeadline(time.Now().Add(timeout)) != nil {
		return
	}
	body, err := readPairFrame(conn)
	if err != nil {
		return
	}
	var extra [1]byte
	if n, err := conn.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return
	}
	status, phrase := submit(body)
	reply, err := encodePairReply(status, phrase)
	if err != nil {
		reply, _ = encodePairReply(pairFailed, "")
	}
	if conn.SetWriteDeadline(time.Now().Add(timeout)) == nil {
		_, _ = conn.Write(reply)
	}
}

func sendPairRequestAt(dir string, owner uint32, body []byte) (pairStatus, string, error) {
	if err := checkPairControlDir(dir, owner); err != nil {
		return 0, "", err
	}
	conn, err := (&net.Dialer{Timeout: pairControlTimeout}).DialContext(context.Background(), "unix", filepath.Join(dir, pairControlSocket))
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = conn.Close() }()
	if uid, err := peerUID(conn.(*net.UnixConn)); err != nil || uid != owner {
		return 0, "", errPairControl
	}
	if err := conn.SetDeadline(time.Now().Add(pairControlReplyMax)); err != nil {
		return 0, "", err
	}
	status, phrase, err := exchangePairRequest(conn.(*net.UnixConn), body)
	if err != nil {
		return 0, "", errors.Join(errPairOutcomeUnknown, err)
	}
	return status, phrase, nil
}

func exchangePairRequest(conn *net.UnixConn, body []byte) (pairStatus, string, error) {
	if err := writePairFrame(conn, body); err != nil {
		return 0, "", err
	}
	if err := conn.CloseWrite(); err != nil {
		return 0, "", err
	}
	status, phrase, err := readPairReply(conn)
	if err != nil {
		return 0, "", err
	}
	var extra [1]byte
	if n, err := conn.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return 0, "", errPairControl
	}
	return status, phrase, nil
}

func Pair(server, code, name string, out func(string)) error {
	if os.Geteuid() != 0 {
		return errors.New("pairing needs root: run it with sudo")
	}
	return pairAt(pairControlDir, 0, server, code, name, out)
}

func pairAt(dir string, owner uint32, server, code, name string, out func(string)) error {
	body, err := encodePairRequest(pairRequest{Server: server, Code: code, Name: name})
	if err != nil {
		return err
	}
	status, phrase, err := sendPairRequestAt(dir, owner, body)
	if errors.Is(err, errPairOutcomeUnknown) {
		return errors.New(pairOutcomeUnknownText)
	}
	if err != nil {
		return errors.New("the node supervisor did not answer")
	}
	switch status {
	case pairPaired:
		out(fmt.Sprintf("Paired. Confirm the computer in Settings when it shows this phrase: %s", phrase))
		return nil
	case pairRefused:
		return errors.New("the server refused the code: it may be used, expired or wrong")
	case pairAlreadyPaired:
		return errors.New("this computer is already paired: run taskto node uninstall first")
	case pairBusy:
		return errors.New("another pairing is in progress")
	case pairNotRunning:
		return errors.New("the node is not running")
	}
	return errors.New(pairOutcomeUnknownText)
}
