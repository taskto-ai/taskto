package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/sys/unix"
)

var fakeCookieSecret = strings.Join([]string{"0123", "4567", "89ab", "cdef"}, "")

type fakeDisplay struct {
	entries map[string]displayEntry
	live    map[string]bool
	content map[string][]byte
	expects map[string][]byte
}

func cookieRecord(host string, family uint16, number, name, secret string) []byte {
	field := func(b string) []byte { return append(binary.BigEndian.AppendUint16(nil, uint16(len(b)&0xffff)), b...) }
	out := binary.BigEndian.AppendUint16(nil, family)
	for _, f := range []string{host, number, name, secret} {
		out = append(out, field(f)...)
	}
	return out
}

func cookieEntry(family uint16, number, name string) []byte {
	return cookieRecord("host", family, number, name, fakeCookieSecret)
}

func (f fakeDisplay) read(base, rel string, _ uint32) ([]byte, error) {
	path := filepath.Join(base, rel)
	if data, ok := f.content[path]; ok {
		return data, nil
	}
	return cookieEntry(256, "", "MIT-MAGIC-COOKIE-1"), nil
}

func (f fakeDisplay) withContent(path string, data []byte) fakeDisplay {
	content := map[string][]byte{}
	for k, v := range f.content {
		content[k] = v
	}
	content[path] = data
	f.content = content
	return f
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

func (f fakeDisplay) authenticates(path string, cookie []byte, _ ...uint32) bool {
	if !f.live[path] {
		return false
	}
	want, ok := f.expects[path]
	return !ok || bytes.Equal(want, cookie)
}

func (f fakeDisplay) serverExpects(path string, cookie string) fakeDisplay {
	expects := map[string][]byte{}
	for k, v := range f.expects {
		expects[k] = v
	}
	expects[path] = []byte(cookie)
	f.expects = expects
	return f
}

const (
	fakeUID  = 1000
	fakeRoot = 0
)

var fakePlaces = displayPlaces{runUser: "/run/user", x11: "/tmp/.X11-unix", home: "/home/person", host: "host", root: fakeRoot}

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
	return fakeDisplay{entries: entries, live: liveNow, content: f.content, expects: f.expects}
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

func TestDisplayDiscoveryPairsTheSocketWithTheCookiesDisplay(t *testing.T) {
	const gdm = "/run/user/1000/gdm/Xauthority"
	base := withX11(sessionFiles()).
		with("/run/user/1000/gdm", fs.ModeDir|0o700, fakeUID, false).
		with(gdm, 0o600, fakeUID, false).
		with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeRoot, true).
		with("/tmp/.X11-unix/X1", fs.ModeSocket|0o777, fakeRoot, true)
	got, err := discoverDisplay(base.withContent(gdm, cookieEntry(256, "1", "MIT-MAGIC-COOKIE-1")), fakePlaces, fakeUID)
	if err != nil || !slices.Equal(got, []string{"DISPLAY=:1", "XAUTHORITY=" + gdm}) {
		t.Errorf("a cookie for :1 with sockets :0 and :1: %v, %v", got, err)
	}
	both := append(cookieEntry(256, "5", "MIT-MAGIC-COOKIE-1"), cookieEntry(65535, "0", "MIT-MAGIC-COOKIE-1")...)
	if got, err := discoverDisplay(base.withContent(gdm, both), fakePlaces, fakeUID); err != nil || got[0] != "DISPLAY=:0" {
		t.Errorf("a cookie with several entries: %v, %v", got, err)
	}
	for name, data := range map[string][]byte{
		"a cookie for another display": cookieEntry(256, "5", "MIT-MAGIC-COOKIE-1"),
		"another authorization name":   cookieEntry(256, "", "XDM-AUTHORIZATION-1"),
		"another family":               cookieEntry(0, "", "MIT-MAGIC-COOKIE-1"),
		"a truncated cookie":           cookieEntry(256, "", "MIT-MAGIC-COOKIE-1")[:12],
		"an empty cookie":              nil,
		"a field longer than the file": {1, 0, 0xff, 0xff, 'a'},
	} {
		if got, err := discoverDisplay(base.withContent(gdm, data), fakePlaces, fakeUID); !errors.Is(err, ErrNoDisplay) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestDisplayDiscoveryTakesAnX11SocketOnlyForACookieItAccepts(t *testing.T) {
	const gdm = "/run/user/1000/gdm/Xauthority"
	ours := fakeCookieSecret
	base := withX11(sessionFiles()).
		with("/run/user/1000/gdm", fs.ModeDir|0o700, fakeUID, false).
		with(gdm, 0o600, fakeUID, false).
		with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeRoot, true)
	if got, err := discoverDisplay(base.serverExpects("/tmp/.X11-unix/X0", "another session's"), fakePlaces, fakeUID); !errors.Is(err, ErrNoDisplay) || got != nil {
		t.Errorf("a server that refuses the cookie: %v, %v", got, err)
	}
	if got, err := discoverDisplay(base.serverExpects("/tmp/.X11-unix/X0", ours), fakePlaces, fakeUID); err != nil || got[0] != "DISPLAY=:0" {
		t.Errorf("a server that takes the cookie: %v, %v", got, err)
	}
	both := base.with("/tmp/.X11-unix/X1", fs.ModeSocket|0o777, fakeRoot, true).
		serverExpects("/tmp/.X11-unix/X0", "another session's").
		serverExpects("/tmp/.X11-unix/X1", ours)
	if got, err := discoverDisplay(both, fakePlaces, fakeUID); err != nil || !slices.Equal(got, []string{"DISPLAY=:1", "XAUTHORITY=" + gdm}) {
		t.Errorf("the second server takes it: %v, %v", got, err)
	}
}

const realX11Host = "workstation"

type realX11 struct {
	places displayPlaces
	run    string
	uid    uint32
}

func framedX11Reply(ok bool) []byte {
	header := []byte{0, 0, 11, 0, 0, 0, 0, 0}
	if ok {
		header[0] = 1
		header[6] = 2
		return append(header, make([]byte, 8)...)
	}
	return header
}

func serveFakeX11(t *testing.T, path string, cookie string, replies ...func(bool) []byte) *atomic.Int32 {
	t.Helper()
	reply := framedX11Reply
	if len(replies) > 0 {
		reply = replies[0]
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	received := new(atomic.Int32)
	pad := func(n int) int { return (n + 3) &^ 3 }
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				head := make([]byte, 12)
				if _, err := io.ReadFull(conn, head); err != nil {
					return
				}
				received.Add(1)
				name, data := int(head[6]), int(head[8])|int(head[9])<<8
				body := make([]byte, pad(name)+pad(data))
				if _, err := io.ReadFull(conn, body); err != nil {
					return
				}
				ok := string(body[:name]) == "MIT-MAGIC-COOKIE-1" && string(body[pad(name):pad(name)+data]) == cookie
				_, _ = conn.Write(reply(ok))
			}()
		}
	}()
	return received
}

func newRealX11(t *testing.T, serverCookie string, replies ...func(bool) []byte) realX11 {
	t.Helper()
	root, err := os.MkdirTemp(os.Getenv("TMPDIR"), "x")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	uid := uint32(int64(os.Getuid()) & math.MaxUint32)
	run := filepath.Join(root, "run", strconv.Itoa(os.Getuid()))
	x11 := filepath.Join(root, "x11")
	for dir, mode := range map[string]os.FileMode{run: 0o700, x11: 0o777 | os.ModeSticky} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
	}
	serveFakeX11(t, filepath.Join(x11, "X0"), serverCookie, replies...)
	return realX11{places: displayPlaces{runUser: filepath.Dir(run), x11: x11, host: realX11Host, root: uid}, run: run, uid: uid}
}

func (r realX11) discover() ([]string, error) {
	return discoverDisplay(osDisplaySystem{}, r.places, r.uid)
}

func TestDisplayDiscoveryReadsACookieWithoutFollowingAnyLink(t *testing.T) {
	secret := fakeCookieSecret
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, cookieRecord(realX11Host, 256, "", "MIT-MAGIC-COOKIE-1", secret), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sys := osDisplaySystem{}
	me := uint32(int64(os.Getuid()) & math.MaxUint32)
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "cookie"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "cookie"), filepath.Join(base, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "dir"), filepath.Join(base, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "dir", "cookie"), []byte("y"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := sys.read(base, "cookie", me); err != nil || string(data) != "x" {
		t.Errorf("a regular file: %q, %v", data, err)
	}
	if data, err := sys.read(base, "dir/cookie", me); err != nil || string(data) != "y" {
		t.Errorf("a file in a directory: %q, %v", data, err)
	}
	if data, err := sys.read(base, "link", me); err == nil {
		t.Errorf("a link was followed: %q", data)
	}
	if data, err := sys.read(base, "dirlink/cookie", me); err == nil {
		t.Errorf("a directory link was followed: %q", data)
	}
	for name, tc := range map[string]struct {
		build func(t *testing.T, r realX11)
		ok    bool
	}{
		"a regular cookie": {func(t *testing.T, r realX11) { write(t, filepath.Join(r.run, "gdm", "Xauthority")) }, true},
		"a cookie that is a link": {func(t *testing.T, r realX11) {
			write(t, filepath.Join(r.run, "elsewhere"))
			if err := os.MkdirAll(filepath.Join(r.run, "gdm"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(r.run, "elsewhere"), filepath.Join(r.run, "gdm", "Xauthority")); err != nil {
				t.Fatal(err)
			}
		}, false},
		"a directory on the way that is a link": {func(t *testing.T, r realX11) {
			write(t, filepath.Join(r.run, "elsewhere", "Xauthority"))
			if err := os.Symlink(filepath.Join(r.run, "elsewhere"), filepath.Join(r.run, "gdm")); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		r := newRealX11(t, secret)
		tc.build(t, r)
		got, err := r.discover()
		if tc.ok != (err == nil) || (err != nil && !errors.Is(err, ErrNoDisplay)) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
		if tc.ok && (len(got) != 2 || got[0] != "DISPLAY=:0" || got[1] != "XAUTHORITY="+filepath.Join(r.run, "gdm", "Xauthority")) {
			t.Errorf("%s: %v", name, got)
		}
	}
	r := newRealX11(t, "the cookie of another session")
	write(t, filepath.Join(r.run, "gdm", "Xauthority"))
	if got, err := r.discover(); !errors.Is(err, ErrNoDisplay) {
		t.Errorf("a server that refuses the cookie: %v, %v", got, err)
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
	if err != nil || entry.mode&fs.ModeSocket == 0 || int(entry.uid) != os.Getuid() {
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

func TestDisplayDiscoveryReadsOnlyThePersonsOwnQuietCookieFile(t *testing.T) {
	sys := osDisplaySystem{}
	me := uint32(int64(os.Getuid()) & math.MaxUint32)
	base := t.TempDir()
	for name, mode := range map[string]os.FileMode{"mine": 0o600, "open": 0o666, "group": 0o620} {
		path := filepath.Join(base, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(base, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(base, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := sys.read(base, "mine", me); err != nil || string(data) != "x" {
		t.Errorf("their own file: %q, %v", data, err)
	}
	if _, err := sys.read(base, "open", me); err == nil {
		t.Error("a file others can write was read")
	}
	if _, err := sys.read(base, "group", me); err == nil {
		t.Error("a file the group can write was read")
	}
	if _, err := sys.read(base, "mine", me+1); err == nil {
		t.Error("a file of another person's was read")
	}
	if _, err := sys.read(base, "directory", me); err == nil {
		t.Error("a directory was read")
	}
	if _, err := sys.read(base, "pipe", me); err == nil {
		t.Error("a pipe was read")
	}
}

func TestDisplayDiscoveryFindsTheSameCookieTheClientWillPick(t *testing.T) {
	const gdm = "/run/user/1000/gdm/Xauthority"
	records := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	mit := "MIT-MAGIC-COOKIE-1"
	base := withX11(sessionFiles()).
		with("/run/user/1000/gdm", fs.ModeDir|0o700, fakeUID, false).
		with(gdm, 0o600, fakeUID, false).
		with("/tmp/.X11-unix/X0", fs.ModeSocket|0o777, fakeRoot, true)
	data := records(
		cookieRecord("elsewhere", 256, "", mit, "other host's"),
		cookieRecord("host", 256, "7", mit, "other display's"),
		cookieRecord("host", 256, "", "XDM-AUTHORIZATION-1", "another scheme's"),
		cookieRecord("host", 256, "", mit, "first"),
		cookieRecord("host", 256, "", mit, "second"),
	)
	if _, err := discoverDisplay(base.withContent(gdm, data).serverExpects("/tmp/.X11-unix/X0", "second"), fakePlaces, fakeUID); !errors.Is(err, ErrNoDisplay) {
		t.Errorf("a server that takes only the record the client would not pick: %v", err)
	}
	if got, err := discoverDisplay(base.withContent(gdm, data).serverExpects("/tmp/.X11-unix/X0", "first"), fakePlaces, fakeUID); err != nil || got[0] != "DISPLAY=:0" {
		t.Errorf("a server that takes the record the client picks: %v, %v", got, err)
	}
	wild := records(cookieRecord("elsewhere", 65535, "", mit, "wild"))
	if got, err := discoverDisplay(base.withContent(gdm, wild).serverExpects("/tmp/.X11-unix/X0", "wild"), fakePlaces, fakeUID); err != nil || got[0] != "DISPLAY=:0" {
		t.Errorf("a record for any host: %v, %v", got, err)
	}
}

func TestACookieIsNeitherEmptyNorLongerThanTheLimit(t *testing.T) {
	mit := "MIT-MAGIC-COOKIE-1"
	for name, tc := range map[string]struct {
		data []byte
		ok   bool
	}{
		"a cookie":                    {cookieRecord("host", 256, "", mit, "abc"), true},
		"the longest cookie":          {cookieRecord("host", 256, "", mit, strings.Repeat("a", maxCookieLength)), true},
		"an empty cookie":             {cookieRecord("host", 256, "", mit, ""), false},
		"a cookie past the limit":     {cookieRecord("host", 256, "", mit, strings.Repeat("a", maxCookieLength+1)), false},
		"an empty one before a good":  {append(cookieRecord("host", 256, "", mit, ""), cookieRecord("host", 256, "", mit, "abc")...), false},
		"a cookie for another host":   {cookieRecord("other", 256, "", mit, "abc"), false},
		"a cookie for another number": {cookieRecord("host", 256, "3", mit, "abc"), false},
	} {
		if _, ok := cookieFor(tc.data, "host", "0"); ok != tc.ok {
			t.Errorf("%s: %v", name, ok)
		}
	}
}

func TestDisplayDiscoveryRefusesAnX11ReplyThatIsNotAFramedSuccess(t *testing.T) {
	mit := "MIT-MAGIC-COOKIE-1"
	write := func(t *testing.T, r realX11) {
		t.Helper()
		path := filepath.Join(r.run, "gdm", "Xauthority")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, cookieRecord(realX11Host, 256, "", mit, fakeCookieSecret), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		reply func(bool) []byte
		ok    bool
	}{
		"a framed success":              {framedX11Reply, true},
		"one byte":                      {func(bool) []byte { return []byte{1} }, false},
		"a header and no body":          {func(bool) []byte { return []byte{1, 0, 11, 0, 0, 0, 2, 0} }, false},
		"a success with no data":        {func(bool) []byte { return []byte{1, 0, 11, 0, 0, 0, 0, 0} }, false},
		"another protocol major number": {func(bool) []byte { return append([]byte{1, 0, 9, 0, 0, 0, 2, 0}, make([]byte, 8)...) }, false},
		"a refusal":                     {func(bool) []byte { return framedX11Reply(false) }, false},
		"a refusal with a reason":       {func(bool) []byte { return append([]byte{0, 5, 11, 0, 0, 0, 2, 0}, make([]byte, 8)...) }, false},
	} {
		r := newRealX11(t, fakeCookieSecret, tc.reply)
		write(t, r)
		got, err := r.discover()
		if tc.ok != (err == nil) {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

func TestTheCookieIsOnlyEverSentToAServerOfTheAllowedOwners(t *testing.T) {
	dir, err := os.MkdirTemp(os.Getenv("TMPDIR"), "p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "X0")
	received := serveFakeX11(t, path, fakeCookieSecret)
	me := uint32(int64(os.Getuid()) & math.MaxUint32)
	sys := osDisplaySystem{}
	if sys.authenticates(path, []byte(fakeCookieSecret), me+1, me+2) {
		t.Error("a server of another owner took the cookie")
	}
	if n := received.Load(); n != 0 {
		t.Errorf("the cookie was sent to a server of another owner (%d requests)", n)
	}
	if !sys.authenticates(path, []byte(fakeCookieSecret), me+1, me) {
		t.Error("a server of an allowed owner refused the cookie")
	}
	if received.Load() != 1 {
		t.Errorf("%d requests", received.Load())
	}
}
