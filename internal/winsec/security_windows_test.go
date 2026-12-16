package winsec

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, err, expected error) {
	t.Helper()
	if !errors.Is(err, expected) {
		t.Fatalf("got %v, want %v", err, expected)
	}
}

func policy(t *testing.T) Private {
	t.Helper()
	sid, err := UserSID(windows.GetCurrentProcessToken())
	must(t, err)
	return Private{Owner: sid}
}

func temp(t *testing.T) string {
	t.Helper()
	f, err := os.Open(t.TempDir())
	must(t, err)
	defer f.Close()
	h := windows.Handle(f.Fd())
	var fs [32]uint16
	must(t, windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))))
	if windows.UTF16ToString(fs[:]) != "NTFS" {
		t.Fatal("these tests require NTFS")
	}
	path, err := finalPath(h)
	must(t, err)
	return strings.TrimPrefix(path, `\\?\`)
}

func state(t *testing.T) (Private, string) {
	t.Helper()
	p := policy(t)
	dir := temp(t) + `\state`
	must(t, p.EnsureDir(dir))
	return p, dir
}

func descriptor(t *testing.T, sddl string) *windows.SECURITY_DESCRIPTOR {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	must(t, err)
	return sd
}

func TestPrivateDescriptor(t *testing.T) {
	p := policy(t)
	owner := p.Owner.String()
	allow := "(A;;FA;;;" + owner + ")"
	for _, tc := range []struct {
		name, sddl string
		gate, ok   bool
	}{
		{"only owner", "O:" + owner + "D:P" + allow, false, true},
		{"owner system admins", "O:" + owner + "D:P" + allow + "(A;;FA;;;SY)(A;;FA;;;BA)", false, true},
		{"gate", "O:" + owner + "D:P" + allow + "(A;;FA;;;SY)", true, true},
		{"gate with admins", "O:" + owner + "D:P" + allow + "(A;;FR;;;BA)", true, false},
		{"wrong owner", "O:BAD:P" + allow, false, false},
		{"unprotected", "O:" + owner + "D:" + allow, false, false},
		{"inherited", "O:" + owner + "D:P" + allow + "(A;ID;FA;;;SY)", false, false},
		{"deny", "O:" + owner + "D:P(D;;FW;;;WD)" + allow, false, false},
		{"allow everyone", "O:" + owner + "D:P" + allow + "(A;;FR;;;WD)", false, false},
		{"users", "O:" + owner + "D:P" + allow + "(A;;FR;;;BU)", false, false},
		{"authenticated users", "O:" + owner + "D:P" + allow + "(A;;FR;;;AU)", false, false},
		{"other account", "O:" + owner + "D:P" + allow + "(A;;FR;;;LS)", false, false},
		{"trusted installer", "O:" + owner + "D:P" + allow + "(A;;FR;;;" + trustedInstaller + ")", false, false},
		{"absent", "O:" + owner, false, false},
		{"null", "O:" + owner + "D:NO_ACCESS_CONTROL", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := p
			q.Gate = tc.gate
			err := q.checkDescriptor(descriptor(t, tc.sddl), true)
			if tc.ok {
				must(t, err)
			} else {
				want(t, err, ErrAccess)
			}
		})
	}
}

func TestOwnedNotWritable(t *testing.T) {
	p := policy(t)
	inherited := descriptor(t, "O:SYD:(A;OICIIO;GA;;;CO)(A;;FA;;;SY)(A;;FRFX;;;BU)")
	must(t, p.checkDescriptor(inherited, false))
	want(t, p.checkDescriptor(descriptor(t, "O:SYD:(A;OICI;GA;;;WD)(A;;FA;;;SY)"), false), ErrAccess)
	for _, sid := range []string{"SY", "BA", trustedInstaller, p.Owner.String()} {
		sd := descriptor(t, "O:"+sid+"D:(D;;FW;;;WD)(A;;FA;;;"+sid+")(A;;FRFX;;;WD)")
		must(t, p.checkDescriptor(sd, false))
	}
	for _, sddl := range []string{"O:LSD:(A;;FR;;;WD)", "O:SY", "O:SYD:NO_ACCESS_CONTROL"} {
		want(t, p.checkDescriptor(descriptor(t, sddl), false), ErrAccess)
	}
	for _, mask := range []uint32{
		windows.FILE_WRITE_DATA, windows.FILE_APPEND_DATA, windows.FILE_WRITE_EA,
		windows.FILE_WRITE_ATTRIBUTES, 0x40, windows.DELETE, windows.WRITE_DAC,
		windows.WRITE_OWNER, windows.GENERIC_WRITE, windows.GENERIC_ALL,
	} {
		t.Run(fmt.Sprintf("mask-%x", mask), func(t *testing.T) {
			sd := descriptor(t, fmt.Sprintf("O:SYD:(A;;0x%x;;;WD)", mask))
			want(t, p.checkDescriptor(sd, false), ErrAccess)
		})
	}
}

func TestPrivateAtCreationAndExistingDirectory(t *testing.T) {
	for _, gate := range []bool{false, true} {
		p := policy(t)
		p.Gate = gate
		dir := temp(t) + `\private`
		must(t, p.EnsureDir(dir))
		must(t, p.EnsureDir(dir))
		must(t, p.CheckDir(dir))
		must(t, CheckOwnedDir(dir, p.Owner))
		f, err := p.Create(dir, "file")
		must(t, err)
		h := windows.Handle(f.Fd())
		must(t, p.check(h, true))
		sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		must(t, err)
		list, _, err := sd.DACL()
		must(t, err)
		expected := uint16(3)
		if gate {
			expected = 2
		}
		if list.AceCount != expected {
			t.Fatalf("gate=%v: got %d entries, want %d", gate, list.AceCount, expected)
		}
		must(t, f.Close())
		f, err = OpenOwned(dir, "file", p.Owner)
		must(t, err)
		must(t, f.Close())
		other, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
		must(t, err)
		want(t, (Private{Owner: other}).EnsureDir(dir), ErrAccess)
		if !gate {
			want(t, (Private{Owner: p.Owner, Gate: true}).CheckDir(dir), ErrAccess)
		}
	}
}

func TestEveryoneOnDisk(t *testing.T) {
	p, dir := state(t)
	sd := descriptor(t, "O:"+p.Owner.String()+"D:P(A;;FA;;;"+p.Owner.String()+")(A;;FA;;;WD)")
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(dir + `\bad`)
	must(t, err)
	must(t, windows.CreateDirectory(name, sa))
	want(t, p.EnsureDir(dir+`\bad`), ErrAccess)
	want(t, CheckOwnedDir(dir+`\bad`, p.Owner), ErrAccess)
	_, err = p.Create(dir+`\bad`, "file")
	want(t, err, ErrAccess)
	file, err := windows.UTF16PtrFromString(dir + `\file`)
	must(t, err)
	h, err := windows.CreateFile(file, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, 0, 0)
	must(t, err)
	must(t, windows.CloseHandle(h))
	_, err = p.Open(dir, "file")
	want(t, err, ErrAccess)
	_, err = p.Lock(dir, "file")
	want(t, err, ErrAccess)
	_, err = OpenOwned(dir, "file", p.Owner)
	want(t, err, ErrAccess)
	want(t, p.Replace(dir, "file", nil), ErrAccess)
}

func TestPrivatePipe(t *testing.T) {
	if r, w, err := (Private{}).Pipe(); !errors.Is(err, ErrAccess) || r != nil || w != nil {
		t.Fatal("accepted a missing owner", err)
	}
	p := policy(t)
	r, w, err := p.Pipe()
	must(t, err)
	defer r.Close()
	defer w.Close()
	_, err = w.Write([]byte("ok"))
	must(t, err)
	var b [2]byte
	n, err := r.Read(b[:])
	must(t, err)
	if n != 2 || string(b[:]) != "ok" {
		t.Fatal("unexpected pipe data")
	}
}
