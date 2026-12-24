package cliworker

import (
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/privcheck"
)

const terminalHomes = "/terminal-homes"

type terminalHost struct {
	initName   func() ([]byte, error)
	parent     int
	uid        int
	statfs     func(string, *unix.Statfs_t) error
	readDir    func(string) ([]os.DirEntry, error)
	interfaces func() ([]net.Interface, error)
	setuid     func() (found, unreadable []string, err error)
}

func thisTerminalHost() terminalHost {
	return terminalHost{
		initName:   func() ([]byte, error) { return os.ReadFile("/proc/1/comm") },
		parent:     os.Getppid(),
		uid:        os.Geteuid(),
		statfs:     unix.Statfs,
		readDir:    os.ReadDir,
		interfaces: net.Interfaces,
		setuid: func() ([]string, []string, error) {
			found, unreadable, _, err := privcheck.SetuidFiles("/", 1, "/proc", "/sys", "/dev")
			return found, unreadable, err
		},
	}
}

func terminalRefusal(check, reason string) error {
	return fmt.Errorf("%w: %s check failed: %s", ErrTerminalDisabled, check, reason)
}

func (h terminalHost) check() error {
	for _, check := range []func() error{h.checkInit, h.checkUser, h.checkRoot, h.checkHomes, h.checkNetwork, h.checkImage} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func (h terminalHost) checkInit() error {
	name, err := h.initName()
	if err != nil {
		return terminalRefusal("init", "the name of process 1 can't be read")
	}
	if init := strings.TrimSpace(string(name)); init != "tini" && init != "docker-init" {
		return terminalRefusal("init", "process 1 is not tini or docker-init")
	}
	if h.parent != 1 {
		return terminalRefusal("init", "the worker's parent is not process 1")
	}
	return nil
}

func (h terminalHost) checkUser() error {
	if h.uid != 0 {
		return terminalRefusal("user", "the worker is not the container's root")
	}
	return nil
}

func (h terminalHost) checkRoot() error {
	var root unix.Statfs_t
	if h.statfs("/", &root) != nil {
		return terminalRefusal("root filesystem", "its mount can't be read")
	}
	if root.Flags&unix.ST_RDONLY == 0 {
		return terminalRefusal("root filesystem", "it is not read-only")
	}
	return nil
}

func (h terminalHost) checkHomes() error {
	var homes unix.Statfs_t
	if h.statfs(terminalHomes, &homes) != nil {
		return terminalRefusal("homes", terminalHomes+" is missing or its mount can't be read")
	}
	if homes.Type != unix.TMPFS_MAGIC {
		return terminalRefusal("homes", terminalHomes+" is not a tmpfs")
	}
	entries, err := h.readDir(terminalHomes)
	if err != nil {
		return terminalRefusal("homes", terminalHomes+" can't be listed")
	}
	if len(entries) != 0 {
		return terminalRefusal("homes", terminalHomes+" is not empty")
	}
	return nil
}

func (h terminalHost) checkNetwork() error {
	interfaces, err := h.interfaces()
	if err != nil {
		return terminalRefusal("network", "the interfaces can't be listed")
	}
	if len(interfaces) != 1 {
		return terminalRefusal("network", fmt.Sprintf("found %d interfaces, want only loopback", len(interfaces)))
	}
	if interfaces[0].Flags&net.FlagLoopback == 0 {
		return terminalRefusal("network", "the only interface is not loopback")
	}
	return nil
}

func (h terminalHost) checkImage() error {
	found, unreadable, err := h.setuid()
	if err != nil {
		return terminalRefusal("image", "its files can't be scanned")
	}
	if len(found) != 0 {
		return terminalRefusal("image", "it has a setuid or setgid program")
	}
	if len(unreadable) != 0 {
		return terminalRefusal("image", "some of its files can't be read")
	}
	return nil
}
