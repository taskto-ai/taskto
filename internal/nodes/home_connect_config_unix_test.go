//go:build unix

package nodes

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeHomeFile(t *testing.T, dir, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, homeConnectionFile)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestNoHomeConnectionFileMeansOff(t *testing.T) {
	settings, err := loadHomeConnectionSettings(stateRoot(t, t.TempDir()))
	if err != nil || settings.AllowLAN || len(settings.AllowPorts) != 0 {
		t.Fatalf("%+v %v", settings, err)
	}
	h, err := newHomeConnection(homeTestIdentity, settings)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.counterSnapshot().Ports, []int{80, 443}) {
		t.Fatalf("ports %v", h.counterSnapshot().Ports)
	}
}

func TestAValidHomeConnectionFileIsRead(t *testing.T) {
	dir := t.TempDir()
	writeHomeFile(t, dir, `{"allow_lan": true, "allow_ports": [8080, 8443]}`, 0o600)
	settings, err := loadHomeConnectionSettings(stateRoot(t, dir))
	if err != nil || !settings.AllowLAN || !reflect.DeepEqual(settings.AllowPorts, []int{8080, 8443}) {
		t.Fatalf("%+v %v", settings, err)
	}
	other := t.TempDir()
	writeHomeFile(t, other, `{}`, 0o400)
	if settings, err := loadHomeConnectionSettings(stateRoot(t, other)); err != nil || settings.AllowLAN {
		t.Fatalf("%+v %v", settings, err)
	}
}

func TestADamagedHomeConnectionFileIsRefusedNeverTreatedAsFresh(t *testing.T) {
	tooMany := make([]string, 15)
	for i := range tooMany {
		tooMany[i] = "1" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "0"
	}
	for name, content := range map[string]string{
		"empty":            "",
		"not json":         "allow_lan",
		"truncated":        `{"allow_lan": tr`,
		"unknown field":    `{"allow_lan": true, "allow_lans": true}`,
		"trailing object":  `{"allow_lan": true}{"allow_lan": false}`,
		"trailing garbage": `{"allow_lan": true} x`,
		"wrong type":       `{"allow_lan": "yes"}`,
		"null ports item":  `{"allow_ports": [null]}`,
		"port zero":        `{"allow_ports": [0]}`,
		"port too big":     `{"allow_ports": [65536]}`,
		"negative port":    `{"allow_ports": [-1]}`,
		"duplicate port":   `{"allow_ports": [8080, 8080]}`,
		"too many ports":   `{"allow_ports": [` + strings.Join(tooMany, ",") + `]}`,
		"too large":        `{"allow_lan": true}` + strings.Repeat(" ", homeConnectionMaxBytes),
		"null":             `null`,
		"null padded":      " \n null \n",
		"an array":         `[]`,
		"a string":         `"allow_lan"`,
	} {
		dir := t.TempDir()
		writeHomeFile(t, dir, content, 0o600)
		if settings, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("%s: read as %+v", name, settings)
		}
	}
}

func TestTheHomeConnectionFileMustBeARegularPrivateFileOfThisUser(t *testing.T) {
	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o660, 0o700, 0o666} {
		dir := t.TempDir()
		writeHomeFile(t, dir, `{"allow_lan": true}`, mode)
		if _, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
			t.Errorf("mode %o was accepted", mode)
		}
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, homeConnectionFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
		t.Error("a directory was accepted")
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{"allow_lan": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(dir, homeConnectionFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
		t.Error("a symbolic link was accepted")
	}
	dir = t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, homeConnectionFile), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := make(chan error, 1)
	go func() {
		_, err := loadHomeConnectionSettings(stateRoot(t, dir))
		loaded <- err
	}()
	select {
	case err := <-loaded:
		if err == nil {
			t.Error("a named pipe was accepted")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a named pipe blocked the start")
	}
}

func TestAHomeConnectionFileOfAnotherUserIsRefused(t *testing.T) {
	dir := t.TempDir()
	writeHomeFile(t, dir, `{"allow_lan": true}`, 0o600)
	if err := os.Chown(filepath.Join(dir, homeConnectionFile), os.Getuid()+1234, -1); err != nil {
		t.Skip("cannot change an owner here: run as root in a Linux container")
	}
	if _, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
		t.Fatal("a file of another user was accepted")
	}
}

func TestTheHomeConnectionFileIsReadOnlyUpToItsLimit(t *testing.T) {
	dir := t.TempDir()
	writeHomeFile(t, dir, `{}`, 0o600)
	if err := os.Truncate(filepath.Join(dir, homeConnectionFile), 256<<20); err != nil {
		t.Skip("no sparse files here")
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
		t.Fatal("a file far over the limit was accepted")
	}
	runtime.ReadMemStats(&after)
	if grown := after.TotalAlloc - before.TotalAlloc; grown > 8<<20 {
		t.Fatalf("reading a file over the limit allocated %d bytes", grown)
	}
}

func TestAnOpenedFileThatIsNotARegularPrivateFileOfThisUserIsRefused(t *testing.T) {
	dir := t.TempDir()
	directory := filepath.Join(dir, "directory")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o600); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	regular := filepath.Join(dir, "regular")
	if err := os.WriteFile(regular, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"a directory": directory, "a named pipe": pipe} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if homeConnectionFileOK(info) {
			t.Errorf("%s of mode 0600 owned by this user was accepted", name)
		}
	}
	info, err := os.Stat(regular)
	if err != nil {
		t.Fatal(err)
	}
	if !homeConnectionFileOK(info) {
		t.Error("a regular private file of this user was refused")
	}
}

func TestASymbolicLinkToAValidFileIsRefusedWhateverTheOpenFlags(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(`{"allow_lan": true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", filepath.Join(dir, homeConnectionFile)); err != nil {
		t.Fatal(err)
	}
	if settings, err := loadHomeConnectionSettings(stateRoot(t, dir)); err == nil {
		t.Fatalf("a symbolic link to a valid file was read as %+v", settings)
	}
}
