package nodes

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeDisplay struct {
	entries map[string]displayEntry
	live    map[string]bool
}

func (f fakeDisplay) lstat(path string) (displayEntry, error) {
	e, ok := f.entries[path]
	if !ok {
		return displayEntry{}, fs.ErrNotExist
	}
	return e, nil
}

func (f fakeDisplay) names(dir string) ([]string, error) {
	var out []string
	for path := range f.entries {
		if filepath.Dir(path) == dir {
			out = append(out, filepath.Base(path))
		}
	}
	slices.Sort(out)
	return out, nil
}

func (f fakeDisplay) accepts(path string) bool { return f.live[path] }

const (
	fakeUID  = 1000
	fakeRoot = 0
)

var fakePlaces = displayPlaces{runUser: "/run/user", x11: "/tmp/.X11-unix", home: "/home/person", root: fakeRoot}

func sessionFiles() fakeDisplay {
	return fakeDisplay{entries: map[string]displayEntry{
		"/run/user/1000": {mode: fs.ModeDir | 0o700, uid: fakeUID},
	}, live: map[string]bool{}}
}

func (f fakeDisplay) with(path string, mode fs.FileMode, uid uint32, live bool) fakeDisplay {
	entries := map[string]displayEntry{}
	for k, v := range f.entries {
		entries[k] = v
	}
	entries[path] = displayEntry{mode: mode, uid: uid}
	liveNow := map[string]bool{}
	for k, v := range f.live {
		liveNow[k] = v
	}
	liveNow[path] = live
	return fakeDisplay{entries: entries, live: liveNow}
}

func withX11(f fakeDisplay) fakeDisplay {
	return f.with("/tmp/.X11-unix", fs.ModeDir|fs.ModeSticky|0o777, fakeRoot, false)
}

func TestDisplayDiscoveryRules(t *testing.T) {
	wayland := sessionFiles().with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, true)
	x11 := withX11(sessionFiles()).
		with("/run/user/1000/gdm", fs.ModeDir|0o700, fakeUID, false).
		with("/run/user/1000/gdm/Xauthority", 0o600, fakeUID, false).
		with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID, true)
	for name, tc := range map[string]struct {
		sys  fakeDisplay
		want []string
	}{
		"wayland": {wayland, []string{"WAYLAND_DISPLAY=wayland-0", "XDG_RUNTIME_DIR=/run/user/1000"}},
		"the lowest wayland socket": {wayland.
			with("/run/user/1000/wayland-10", fs.ModeSocket|0o755, fakeUID, true).
			with("/run/user/1000/wayland-1", fs.ModeSocket|0o755, fakeUID, true), []string{"WAYLAND_DISPLAY=wayland-0", "XDG_RUNTIME_DIR=/run/user/1000"}},
		"wayland before x11":      {x11.with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, true), []string{"WAYLAND_DISPLAY=wayland-0", "XDG_RUNTIME_DIR=/run/user/1000"}},
		"x11 with the gdm cookie": {x11, []string{"DISPLAY=:0", "XAUTHORITY=/run/user/1000/gdm/Xauthority"}},
		"x11 with the home cookie": {withX11(sessionFiles()).
			with("/home/person/.Xauthority", 0o600, fakeUID, false).
			with("/tmp/.X11-unix/X1", fs.ModeSocket|0o777, fakeUID, true), []string{"DISPLAY=:1", "XAUTHORITY=/home/person/.Xauthority"}},
		"x11 with the mutter cookie": {withX11(sessionFiles()).
			with("/run/user/1000/.mutter-Xwaylandauth.ABC123", 0o600, fakeUID, false).
			with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID, true), []string{"DISPLAY=:0", "XAUTHORITY=/run/user/1000/.mutter-Xwaylandauth.ABC123"}},
		"the lowest x11 display":  {x11.with("/tmp/.X11-unix/X10", fs.ModeSocket|0o777, fakeUID, true).with("/tmp/.X11-unix/X2", fs.ModeSocket|0o777, fakeUID, true), []string{"DISPLAY=:0", "XAUTHORITY=/run/user/1000/gdm/Xauthority"}},
		"an x11 socket of root's": {x11.with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeRoot, true), []string{"DISPLAY=:0", "XAUTHORITY=/run/user/1000/gdm/Xauthority"}},
	} {
		got, err := discoverDisplay(tc.sys, fakePlaces, fakeUID)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	if got, err := discoverDisplay(sessionFiles(), fakePlaces, fakeUID); !errors.Is(err, ErrNoDisplay) || got != nil {
		t.Errorf("nothing there: %v, %v", got, err)
	}
}

func TestDisplayDiscoveryRefusesForeignAndStaleSockets(t *testing.T) {
	x11 := func(f fakeDisplay) fakeDisplay {
		return withX11(f).with("/run/user/1000/gdm/Xauthority", 0o600, fakeUID, false).with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID, true)
	}
	for name, sys := range map[string]fakeDisplay{
		"a wayland socket of another user":          sessionFiles().with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID+1, true),
		"a stale wayland socket":                    sessionFiles().with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, false),
		"a link named like a wayland socket":        sessionFiles().with("/run/user/1000/wayland-0", fs.ModeSymlink|fs.ModeSocket|0o777, fakeUID, true),
		"a file named like a wayland socket":        sessionFiles().with("/run/user/1000/wayland-0", 0o600, fakeUID, true),
		"a wayland name with a lock suffix":         sessionFiles().with("/run/user/1000/wayland-0.lock", fs.ModeSocket|0o755, fakeUID, true),
		"a runtime directory of another user":       sessionFiles().with("/run/user/1000", fs.ModeDir|0o700, fakeUID+1, false).with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, true),
		"a runtime directory others can enter":      sessionFiles().with("/run/user/1000", fs.ModeDir|0o755, fakeUID, false).with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, true),
		"a runtime directory that is a link":        sessionFiles().with("/run/user/1000", fs.ModeSymlink|0o700, fakeUID, false).with("/run/user/1000/wayland-0", fs.ModeSocket|0o755, fakeUID, true),
		"an x11 directory that is not sticky":       x11(sessionFiles()).with("/tmp/.X11-unix", fs.ModeDir|0o777, fakeRoot, false),
		"an x11 directory of another user":          x11(sessionFiles()).with("/tmp/.X11-unix", fs.ModeDir|fs.ModeSticky|0o777, fakeUID, false),
		"an x11 socket of another user":             x11(sessionFiles()).with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID+1, true),
		"a stale x11 socket":                        x11(sessionFiles()).with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID, false),
		"a link named like an x11 socket":           x11(sessionFiles()).with("/tmp/.X11-unix/X0", fs.ModeSymlink|fs.ModeSocket|0o777, fakeUID, true),
		"an x11 cookie of another user":             x11(sessionFiles()).with("/run/user/1000/gdm/Xauthority", 0o600, fakeUID+1, false),
		"an x11 cookie that is a link":              x11(sessionFiles()).with("/run/user/1000/gdm/Xauthority", fs.ModeSymlink|0o777, fakeUID, false),
		"an x11 cookie others can write":            x11(sessionFiles()).with("/run/user/1000/gdm/Xauthority", 0o666, fakeUID, false),
		"an x11 cookie the group can write":         x11(sessionFiles()).with("/run/user/1000/gdm/Xauthority", 0o620, fakeUID, false),
		"an x11 cookie that is a directory":         x11(sessionFiles()).with("/run/user/1000/gdm/Xauthority", fs.ModeDir|0o700, fakeUID, false),
		"an x11 socket and no cookie":               withX11(sessionFiles()).with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeUID, true),
		"an x11 cookie in a runtime dir not theirs": x11(sessionFiles()).with("/run/user/1000", fs.ModeDir|0o755, fakeUID, false),
	} {
		got, err := discoverDisplay(sys, fakePlaces, fakeUID)
		if !errors.Is(err, ErrNoDisplay) || got != nil {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	if _, err := discoverDisplay(x11(sessionFiles()), fakePlaces, fakeUID+1); !errors.Is(err, ErrNoDisplay) {
		t.Errorf("another person's session: %v", err)
	}
}

func TestDisplayDiscoveryTakesAConnectingSocket(t *testing.T) {
	dir, err := os.MkdirTemp(os.Getenv("TMPDIR"), "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	sys := osDisplaySystem{}
	if !sys.accepts(path) {
		t.Fatal("a listening socket was refused")
	}
	entry, err := sys.lstat(path)
	if err != nil || entry.mode&fs.ModeSocket == 0 || entry.uid != uint32(os.Getuid()) {
		t.Fatalf("%+v, %v", entry, err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = listener.Close()
	if sys.accepts(path) {
		t.Fatal("a socket nobody listens on was taken")
	}
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if sys.accepts(file) || sys.accepts(filepath.Join(dir, "missing")) {
		t.Fatal("something that is not a socket was taken")
	}
	names, err := sys.names(dir)
	if err != nil || !slices.Equal(names, []string{"f", "s"}) {
		t.Fatalf("%v, %v", names, err)
	}
	if strings.Contains(strings.Join(names, ""), "/") {
		t.Fatal("names carry a path")
	}
}
