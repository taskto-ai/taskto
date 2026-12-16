package winsec

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestNamesOnDisk(t *testing.T) {
	p, dir := state(t)
	must(t, p.WriteNew(dir, "Record", []byte("original")))
	must(t, os.WriteFile(dir+`\Record:stream`, []byte("alternate"), 0600))
	for _, name := range []string{"record", "RECORD", "Record:stream", "Record::$DATA", "Record.", "Record ", "nul.txt", "COM1"} {
		_, err := p.Open(dir, name)
		want(t, err, ErrName)
		_, err = p.Lock(dir, name)
		want(t, err, ErrName)
		_, err = p.Create(dir, name)
		want(t, err, ErrName)
		want(t, p.Replace(dir, name, nil), ErrName)
	}
	want(t, p.EnsureDir(strings.TrimSuffix(dir, "state")+"State"), ErrName)
	for _, bad := range []string{dir + `\..`, `\\?\` + dir, `\\.\C:\x`, `C:relative`, `\\server\share`, dir + `\`} {
		want(t, p.CheckDir(bad), ErrName)
	}
	checkFile(t, p, dir, "Record", "original")
}

func TestHardLinkAndWrongKind(t *testing.T) {
	p, dir := state(t)
	must(t, p.WriteNew(dir, "one", []byte("original")))
	must(t, os.Link(dir+`\one`, dir+`\two`))
	for _, name := range []string{"one", "two"} {
		_, err := p.Open(dir, name)
		want(t, err, ErrObject)
		_, err = p.Lock(dir, name)
		want(t, err, ErrObject)
		_, err = OpenOwned(dir, name, p.Owner)
		want(t, err, ErrObject)
		want(t, p.Replace(dir, name, nil), ErrObject)
	}
	must(t, os.Remove(dir+`\two`))
	checkFile(t, p, dir, "one", "original")
	want(t, p.CheckDir(dir+`\one`), ErrObject)
	must(t, p.EnsureDir(dir+`\folder`))
	if _, err := p.Open(dir, "folder"); err == nil {
		t.Fatal("opened directory as file")
	}
}

func TestSymbolicLink(t *testing.T) {
	p, dir := state(t)
	must(t, p.WriteNew(dir, "real", []byte("original")))
	must(t, os.Symlink(dir+`\real`, dir+`\link`))
	_, err := p.Open(dir, "link")
	want(t, err, ErrObject)
	want(t, p.Replace(dir, "link", nil), ErrObject)
	checkFile(t, p, dir, "real", "original")
	must(t, os.Symlink(dir, dir+`\alias`))
	want(t, p.CheckDir(dir+`\alias`), ErrObject)
	_, err = p.Open(dir+`\alias`, "real")
	want(t, err, ErrObject)
}

func TestJunction(t *testing.T) {
	p, dir := state(t)
	target := temp(t)
	must(t, p.EnsureDir(target+`\child`))
	junction := dir + `\junction`
	cmd := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", junction, target)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	want(t, p.EnsureDir(junction), ErrObject)
	want(t, p.CheckDir(junction+`\child`), ErrObject)
	want(t, p.EnsureDir(junction+`\new`), ErrObject)
	want(t, p.WriteNew(junction+`\child`, "file", nil), ErrObject)
	_, err := os.Stat(target + `\new`)
	want(t, err, os.ErrNotExist)
}

func TestVolumeMountPoint(t *testing.T) {
	p, dir := state(t)
	mount := dir + `\mounted`
	must(t, os.Mkdir(mount, 0700))
	mountPath, err := windows.UTF16PtrFromString(mount + `\`)
	must(t, err)
	drive := `C:\`
	if strings.HasPrefix(dir, drive) {
		if _, err := os.Stat(`D:\`); err == nil {
			drive = `D:\`
		}
	}
	root, err := windows.UTF16PtrFromString(drive)
	must(t, err)
	var volume [windows.MAX_PATH]uint16
	must(t, windows.GetVolumeNameForVolumeMountPoint(root, &volume[0], uint32(len(volume))))
	must(t, windows.SetVolumeMountPoint(mountPath, &volume[0]))
	defer func() { must(t, windows.DeleteVolumeMountPoint(mountPath)) }()
	want(t, p.CheckDir(mount), ErrObject)
	want(t, p.CheckDir(mount+`\child`), ErrObject)
}

func TestExclusiveLock(t *testing.T) {
	p, dir := state(t)
	lock, err := p.Lock(dir, "lock")
	must(t, err)
	getInfo := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetHandleInformation")
	var flags uint32
	ok, _, err := getInfo.Call(lock.Fd(), uintptr(unsafe.Pointer(&flags)))
	if ok == 0 || flags&windows.HANDLE_FLAG_INHERIT != 0 {
		t.Fatalf("GetHandleInformation result %d, flags %d, last error %v", ok, flags, err)
	}
	_, err = p.Lock(dir, "lock")
	want(t, err, windows.ERROR_SHARING_VIOLATION)
	_, err = p.Open(dir, "lock")
	want(t, err, windows.ERROR_SHARING_VIOLATION)
	must(t, lock.Close())
	again, err := p.Lock(dir, "lock")
	must(t, err)
	must(t, again.Close())
}

func TestHeldPath(t *testing.T) {
	_, dir := state(t)
	var w walk
	defer w.close()
	h, err := w.directory(dir, nil)
	must(t, err)
	want(t, verify(h, w.path+"x", true), ErrName)
	if err := os.Rename(dir, dir+"-moved"); err == nil {
		t.Fatal("directory moved during walk")
	}
}

func TestAtomicWriteHoldsDestinationAgainstRename(t *testing.T) {
	p, dir := state(t)
	w := walk{atomicWrite: true}
	defer w.close()
	must(t, w.parent(dir, "record", p, true))
	h, err := open(w.path, true, windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_EXISTING, nil)
	must(t, err)
	must(t, windows.CloseHandle(h))
	if err := os.Rename(dir, dir+"-moved"); err == nil {
		t.Fatal("atomic write allowed destination directory rename")
	}
}

func TestHeldPrivateTreeAllowsAtomicUpdatesButNotRenames(t *testing.T) {
	p, dir := state(t)
	child := dir + `\Default`
	must(t, p.EnsureDir(child))
	release, err := p.HoldDir(child)
	must(t, err)
	defer release()
	for _, folder := range []string{dir, child} {
		must(t, p.WriteNew(folder, "record", []byte("first")))
		must(t, p.Replace(folder, "record", []byte("second")))
		checkFile(t, p, folder, "record", "second")
		if err := os.Rename(folder, folder+"-moved"); err == nil {
			t.Fatal("renamed a held folder")
		}
	}
}
