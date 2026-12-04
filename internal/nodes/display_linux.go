package nodes

import (
	"context"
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
)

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
	read(path string) ([]byte, error)
}

type displayPlaces struct {
	runUser string
	x11     string
	home    string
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
	var candidates []string
	if runOwned {
		candidates = append(candidates, filepath.Join(runDir, "gdm", "Xauthority"))
		if names, err := sys.names(runDir); err == nil {
			slices.Sort(names)
			for _, name := range names {
				if strings.HasPrefix(name, ".mutter-Xwaylandauth.") {
					candidates = append(candidates, filepath.Join(runDir, name))
				}
			}
		}
	}
	if places.home != "" {
		candidates = append(candidates, filepath.Join(places.home, ".Xauthority"))
	}
	cookies := map[string][]byte{}
	for _, path := range candidates {
		if e, err := sys.lstat(path); err == nil && e.mode.IsRegular() && e.uid == uid && e.mode.Perm()&0o022 == 0 {
			if data, err := sys.read(path); err == nil {
				cookies[path] = data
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
		if e, err := sys.lstat(path); !x11Socket.MatchString(name) || err != nil || e.mode&fs.ModeSocket == 0 || e.mode&fs.ModeSymlink != 0 || (e.uid != uid && e.uid != places.root) || !sys.accepts(path) {
			continue
		}
		for _, cookie := range candidates {
			if data, ok := cookies[cookie]; ok && cookieCovers(data, name[1:]) {
				return []string{"DISPLAY=:" + name[1:], "XAUTHORITY=" + cookie}, nil
			}
		}
	}
	return nil, ErrNoDisplay
}

func cookieCovers(data []byte, number string) bool {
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
		if _, ok := next(); !ok {
			return false
		}
		num, ok := next()
		if !ok {
			return false
		}
		name, ok := next()
		if !ok {
			return false
		}
		if _, ok := next(); !ok {
			return false
		}
		if (family == 256 || family == 65535) && string(name) == "MIT-MAGIC-COOKIE-1" && (len(num) == 0 || string(num) == number) {
			return true
		}
	}
	return false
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

func (osDisplaySystem) read(path string) ([]byte, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	return io.ReadAll(io.LimitReader(file, 64<<10))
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
	return discoverDisplay(osDisplaySystem{}, displayPlaces{runUser: "/run/user", x11: "/tmp/.X11-unix", home: home}, uid)
}
