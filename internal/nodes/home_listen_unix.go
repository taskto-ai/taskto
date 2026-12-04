//go:build unix

package nodes

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var ErrHomeSocketInUse = errors.New("nodes: another server already listens on the home connection socket")

var errHomeSocketDir = errors.New("nodes: the home connection socket's directory is not the server's own and private")

const homeSocketProbe = time.Second

func ListenHomeSocket(path string) (net.Listener, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("nodes: the home connection socket needs an absolute, clean path")
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if dir != filepath.Dir(path) {
		return nil, errHomeSocketDir
	}
	if err := checkHomeSocketDir(dir, os.Geteuid()); err != nil {
		return nil, err
	}
	sock := filepath.Join(dir, filepath.Base(path))
	if err := clearDeadHomeSocket(sock); err != nil {
		return nil, err
	}
	ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", sock)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sock, 0o666); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

func clearDeadHomeSocket(sock string) error {
	info, err := os.Lstat(sock)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().Type() != fs.ModeSocket {
		return fmt.Errorf("nodes: %s exists and is not a socket", filepath.Base(sock))
	}
	conn, err := (&net.Dialer{Timeout: homeSocketProbe}).DialContext(context.Background(), "unix", sock)
	if err == nil {
		_ = conn.Close()
		return ErrHomeSocketInUse
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	return os.Remove(sock)
}

func checkHomeSocketDir(dir string, server int) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || int(stat.Uid) != server || info.Mode().Perm()&0o022 != 0 || info.Mode().Perm()&0o001 == 0 {
		return errHomeSocketDir
	}
	for parent := filepath.Dir(dir); ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || (int(stat.Uid) != 0 && int(stat.Uid) != server) {
			return errHomeSocketDir
		}
		if info.Mode().Perm()&0o001 == 0 {
			return errHomeSocketDir
		}
		if info.Mode().Perm()&0o022 != 0 && (info.Mode()&fs.ModeSticky == 0 || stat.Uid != 0) {
			return errHomeSocketDir
		}
		if parent == filepath.Dir(parent) {
			return nil
		}
	}
}
