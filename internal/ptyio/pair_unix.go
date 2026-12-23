//go:build linux || darwin

package ptyio

import (
	"os"

	"golang.org/x/sys/unix"
)

func OpenMaster() (*os.File, error) {
	return os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
}

func OpenPeer(master *os.File) (*os.File, error) {
	peer, err := openPeer(master)
	if err != nil {
		return nil, err
	}
	if err := peer.Chmod(0o600); err != nil {
		peer.Close()
		return nil, err
	}
	return peer, nil
}
