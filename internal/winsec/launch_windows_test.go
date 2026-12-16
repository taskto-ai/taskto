package winsec

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLaunchLifetime(t *testing.T) {
	p, dir := state(t)
	reader, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	must(t, err)
	l := launch{dir, "launch.json", p.Owner, reader}
	data := []byte("launch")
	f, err := l.publish(data)
	must(t, err)
	defer f.Close()
	got, err := l.read()
	must(t, err)
	if !bytes.Equal(data, got) {
		t.Fatal("unexpected data")
	}
	if duplicate, err := l.publish(data); err == nil {
		_ = duplicate.Close()
		t.Fatal("replaced live launch")
	}
	other := l
	other.reader, err = windows.CreateWellKnownSid(windows.WinNetworkServiceSid)
	must(t, err)
	if _, err := other.read(); !errors.Is(err, ErrAccess) {
		t.Fatal("wrong reader", err)
	}
	must(t, f.Close())
	if _, err := os.Stat(dir + "\\" + l.name); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("launch survived supervisor close", err)
	}
	must(t, p.WriteNew(dir, l.name, data))
	if _, err := l.read(); !errors.Is(err, ErrAccess) {
		t.Fatal("wrong descriptor", err)
	}
	if _, err := l.publish(data); err == nil {
		t.Fatal("claimed preexisting file")
	}
	checkFile(t, p, dir, l.name, "launch")
}

func TestLaunchLimits(t *testing.T) {
	p, dir := state(t)
	l := launch{dir, "launch.json", p.Owner, p.Owner}
	for _, data := range [][]byte{nil, make([]byte, launchLimit+1)} {
		_, err := l.publish(data)
		want(t, err, ErrWrite)
	}
	for _, id := range []string{"", "a", strings.Repeat("A", 65), strings.Repeat("A", 26) + ".", strings.Repeat("B", 26) + "\\name"} {
		_, err := machineLaunch(id, p.Owner)
		want(t, err, ErrName)
	}
	_, err := PublishLaunch(strings.Repeat("A", 26), p.Owner, []byte("test"))
	want(t, err, ErrAccess)
}
