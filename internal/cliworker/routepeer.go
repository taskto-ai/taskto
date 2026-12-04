//go:build linux

package cliworker

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	tcpEstablished  = 1
	routePeerBudget = 2 * time.Second
)

var errRoutePeer = errors.New("the peer isn't the browser")

type tcpEntry struct {
	local, remote netip.AddrPort
	state         int
	uid           int
	inode         uint64
}

type routePeers struct {
	proc string
	uid  int
}

func socketInode(conn *net.TCPConn) (uint64, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var st unix.Stat_t
	var statErr error
	if err := raw.Control(func(fd uintptr) { statErr = unix.Fstat(int(fd), &st) }); err != nil {
		return 0, err
	}
	return st.Ino, statErr
}

func (p routePeers) authorize(conn *net.TCPConn, group int) error {
	deadline := time.Now().Add(routePeerBudget)
	own, err := socketInode(conn)
	if err != nil || own == 0 {
		return errRoutePeer
	}
	entries, err := readTCPTable(p.proc)
	if err != nil {
		return err
	}
	var mine *tcpEntry
	for i := range entries {
		if entries[i].inode == own {
			mine = &entries[i]
		}
	}
	if mine == nil || mine.state != tcpEstablished {
		return errRoutePeer
	}
	for _, e := range entries {
		if e.local == mine.remote && e.remote == mine.local {
			if e.state != tcpEstablished || e.uid != p.uid || e.inode == 0 {
				return errRoutePeer
			}
			return p.heldOnlyBy(e.inode, group, deadline)
		}
	}
	return errRoutePeer
}

func (p routePeers) heldOnlyBy(inode uint64, group int, deadline time.Time) error {
	if pgrp, _, ok := p.groups(group); !ok || pgrp != group {
		return errRoutePeer
	}
	target := "socket:[" + strconv.FormatUint(inode, 10) + "]"
	dirs, err := os.ReadDir(p.proc)
	if err != nil {
		return err
	}
	holders := 0
	for _, d := range dirs {
		if time.Now().After(deadline) {
			return errRoutePeer
		}
		pid, err := strconv.Atoi(d.Name())
		if err != nil || !holdsSocket(filepath.Join(p.proc, d.Name(), "fd"), target) {
			continue
		}
		if pgrp, session, ok := p.groups(pid); !ok || pgrp != group || session != group {
			return errRoutePeer
		}
		holders++
	}
	if holders == 0 {
		return errRoutePeer
	}
	return nil
}

func (p routePeers) groups(pid int) (pgrp, session int, ok bool) {
	b, err := os.ReadFile(filepath.Join(p.proc, strconv.Itoa(pid), "stat"))
	end := bytes.LastIndexByte(b, ')')
	if err != nil || end < 0 {
		return 0, 0, false
	}
	var state string
	var ppid int
	_, err = fmt.Sscanf(string(b[end+1:]), " %s %d %d %d", &state, &ppid, &pgrp, &session)
	return pgrp, session, err == nil
}

func holdsSocket(fdDir, target string) bool {
	fds, err := os.ReadDir(fdDir)
	if err != nil {
		return false
	}
	for _, fd := range fds {
		if link, err := os.Readlink(filepath.Join(fdDir, fd.Name())); err == nil && link == target {
			return true
		}
	}
	return false
}

func readTCPTable(proc string) ([]tcpEntry, error) {
	f, err := os.DirFS(proc).Open("net/tcp")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	if !sc.Scan() || !strings.HasPrefix(strings.TrimSpace(sc.Text()), "sl") {
		return nil, errors.New("the TCP table is unreadable")
	}
	var out []tcpEntry
	for sc.Scan() {
		e, ok := parseTCPEntry(sc.Text())
		if !ok {
			return nil, errors.New("the TCP table is unreadable")
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

func parseTCPEntry(line string) (tcpEntry, bool) {
	f := strings.Fields(line)
	if len(f) < 10 {
		return tcpEntry{}, false
	}
	local, ok1 := parseHexAddrPort(f[1])
	remote, ok2 := parseHexAddrPort(f[2])
	state, err1 := strconv.ParseInt(f[3], 16, 32)
	uid, err2 := strconv.Atoi(f[7])
	inode, err3 := strconv.ParseUint(f[9], 10, 64)
	if !ok1 || !ok2 || err1 != nil || err2 != nil || err3 != nil {
		return tcpEntry{}, false
	}
	return tcpEntry{local: local, remote: remote, state: int(state), uid: uid, inode: inode}, true
}

func parseHexAddrPort(s string) (netip.AddrPort, bool) {
	host, port, ok := strings.Cut(s, ":")
	if !ok || len(host) != 8 || len(port) != 4 {
		return netip.AddrPort{}, false
	}
	ip, err1 := strconv.ParseUint(host, 16, 32)
	p, err2 := strconv.ParseUint(port, 16, 16)
	if err1 != nil || err2 != nil {
		return netip.AddrPort{}, false
	}
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], uint32(ip))
	return netip.AddrPortFrom(netip.AddrFrom4(b), uint16(p)), true
}
