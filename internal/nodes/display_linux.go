package nodes

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const maxCookieLength = 256

var ErrNoDisplay = errors.New("no display of the person's own session was found")

var (
	waylandSocket = regexp.MustCompile(`^wayland-[0-9]{1,4}$`)
	x11Socket     = regexp.MustCompile(`^X[0-9]{1,4}$`)
)

type displayEntry struct {
	mode fs.FileMode
	uid  uint32
}

type displaySystem interface {
	lstat(path string) (displayEntry, error)
	names(dir string) ([]string, error)
	accepts(path string) bool
	authenticates(path string, cookie []byte, owners ...uint32) bool
	read(base, rel string, uid uint32) ([]byte, error)
}

type cookieFile struct {
	base string
	rel  string
}

func (c cookieFile) path() string { return filepath.Join(c.base, c.rel) }

type displayPlaces struct {
	runUser string
	x11     string
	home    string
	host    string
	root    uint32
}

func discoverDisplay(sys displaySystem, places displayPlaces, uid uint32) ([]string, error) {
	runDir := filepath.Join(places.runUser, strconv.FormatUint(uint64(uid), 10))
	runOwned := ownedDir(sys, runDir, uid, 0o700)
	if runOwned {
		if env := waylandEnv(sys, runDir, uid); env != nil {
			return env, nil
		}
	}
	if !stickyDir(sys, places.x11, places.root) {
		return nil, ErrNoDisplay
	}
	var candidates []cookieFile
	if runOwned {
		candidates = append(candidates, cookieFile{runDir, filepath.Join("gdm", "Xauthority")})
		if names, err := sys.names(runDir); err == nil {
			slices.Sort(names)
			for _, name := range names {
				if strings.HasPrefix(name, ".mutter-Xwaylandauth.") {
					candidates = append(candidates, cookieFile{runDir, name})
				}
			}
		}
	}
	if places.home != "" {
		candidates = append(candidates, cookieFile{places.home, ".Xauthority"})
	}
	cookies := map[string][]byte{}
	for _, c := range candidates {
		if e, err := sys.lstat(c.path()); err == nil && e.mode.IsRegular() && e.uid == uid && e.mode.Perm()&0o022 == 0 {
			if data, err := sys.read(c.base, c.rel, uid); err == nil {
				cookies[c.path()] = data
			}
		}
	}
	names, err := sys.names(places.x11)
	if err != nil {
		return nil, ErrNoDisplay
	}
	slices.SortFunc(names, func(a, b string) int { return displayNumber(a) - displayNumber(b) })
	for _, name := range names {
		path := filepath.Join(places.x11, name)
		if e, err := sys.lstat(path); !x11Socket.MatchString(name) || err != nil || e.mode&fs.ModeSocket == 0 || e.mode&fs.ModeSymlink != 0 || (e.uid != uid && e.uid != places.root) {
			continue
		}
		for _, c := range candidates {
			if cookie, ok := cookieFor(cookies[c.path()], places.host, name[1:]); ok && sys.authenticates(path, cookie, uid, places.root) {
				return []string{"DISPLAY=:" + name[1:], "XAUTHORITY=" + c.path()}, nil
			}
		}
	}
	return nil, ErrNoDisplay
}

func cookieFor(data []byte, host, number string) ([]byte, bool) {
	next := func() ([]byte, bool) {
		if len(data) < 2 {
			return nil, false
		}
		n := int(data[0])<<8 | int(data[1])
		if len(data) < 2+n {
			return nil, false
		}
		field := data[2 : 2+n]
		data = data[2+n:]
		return field, true
	}
	for len(data) >= 2 {
		family := int(data[0])<<8 | int(data[1])
		data = data[2:]
		address, ok := next()
		if !ok {
			return nil, false
		}
		num, ok := next()
		if !ok {
			return nil, false
		}
		name, ok := next()
		if !ok {
			return nil, false
		}
		secret, ok := next()
		if !ok {
			return nil, false
		}
		forThisClient := family == 65535 || (family == 256 && string(address) == host)
		if forThisClient && string(name) == "MIT-MAGIC-COOKIE-1" && (len(num) == 0 || string(num) == number) {
			if len(secret) == 0 || len(secret) > maxCookieLength {
				return nil, false
			}
			return slices.Clone(secret), true
		}
	}
	return nil, false
}

func waylandEnv(sys displaySystem, runDir string, uid uint32) []string {
	names, err := sys.names(runDir)
	if err != nil {
		return nil
	}
	slices.SortFunc(names, func(a, b string) int { return displayNumber(a) - displayNumber(b) })
	for _, name := range names {
		path := filepath.Join(runDir, name)
		if e, err := sys.lstat(path); waylandSocket.MatchString(name) && err == nil && e.mode&fs.ModeSocket != 0 && e.mode&fs.ModeSymlink == 0 && e.uid == uid && sys.accepts(path) {
			return []string{"WAYLAND_DISPLAY=" + name, "XDG_RUNTIME_DIR=" + runDir}
		}
	}
	return nil
}

func displayNumber(name string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(name, "wayland-"), "X"))
	if err != nil {
		return 1 << 20
	}
	return n
}

func ownedDir(sys displaySystem, path string, uid uint32, perm fs.FileMode) bool {
	e, err := sys.lstat(path)
	return err == nil && e.mode.IsDir() && e.uid == uid && e.mode.Perm() == perm
}

func stickyDir(sys displaySystem, path string, owner uint32) bool {
	e, err := sys.lstat(path)
	return err == nil && e.mode.IsDir() && e.uid == owner && e.mode&fs.ModeSticky != 0
}

type osDisplaySystem struct{}

func (osDisplaySystem) lstat(path string) (displayEntry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return displayEntry{}, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return displayEntry{}, errors.New("no owner")
	}
	return displayEntry{mode: info.Mode(), uid: stat.Uid}, nil
}

func (osDisplaySystem) names(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out, nil
}

func (osDisplaySystem) read(base, rel string, uid uint32) ([]byte, error) {
	dir, err := unix.Open(base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(rel, "/")
	for _, part := range parts[:len(parts)-1] {
		next, err := unix.Openat(dir, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(dir)
		if err != nil {
			return nil, err
		}
		dir = next
	}
	fd, err := unix.Openat(dir, parts[len(parts)-1], unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	_ = unix.Close(dir)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), "cookie")
	defer func() { _ = file.Close() }()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Uid != uid || stat.Mode&0o022 != 0 {
		return nil, errors.New("not the person's own cookie file")
	}
	return io.ReadAll(io.LimitReader(file, 64<<10))
}

func (osDisplaySystem) authenticates(path string, cookie []byte, owners ...uint32) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	if !peerIsOneOf(conn, owners) {
		return false
	}
	_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
	const protocol = "MIT-MAGIC-COOKIE-1"
	request := []byte{'l', 0, 11, 0, 0, 0}
	request = binary.LittleEndian.AppendUint16(request, uint16(len(protocol)&0xffff))
	request = binary.LittleEndian.AppendUint16(request, uint16(len(cookie)&0xffff))
	request = append(request, 0, 0)
	request = append(request, protocol...)
	request = append(request, make([]byte, (4-len(protocol)%4)%4)...)
	request = append(request, cookie...)
	request = append(request, make([]byte, (4-len(cookie)%4)%4)...)
	if _, err := conn.Write(request); err != nil {
		return false
	}
	var header [8]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return false
	}
	words := int(binary.LittleEndian.Uint16(header[6:8]))
	if header[0] != 1 || binary.LittleEndian.Uint16(header[2:4]) != 11 || words == 0 {
		return false
	}
	_, err = io.ReadFull(conn, make([]byte, words*4))
	return err == nil
}

func peerIsOneOf(conn net.Conn, owners []uint32) bool {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return false
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return false
	}
	return slices.Contains(owners, cred.Uid)
}

func (osDisplaySystem) accepts(path string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func DiscoverDisplay() ([]string, error) {
	uid := uint32(int64(os.Getuid()) & math.MaxUint32)
	home := ""
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil {
		home = u.HomeDir
	}
	host, _ := os.Hostname()
	return discoverDisplay(osDisplaySystem{}, displayPlaces{runUser: "/run/user", x11: "/tmp/.X11-unix", home: home, host: host}, uid)
}
