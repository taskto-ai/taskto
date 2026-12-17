package winsec

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestRestrictMakesAnExistingPathPrivateAndVerifyPathRefusesTheOthers(t *testing.T) {
	p, dir := state(t)
	sd := descriptor(t, "O:"+p.Owner.String()+"D:P(A;;FA;;;"+p.Owner.String()+")(A;;FA;;;WD)")
	sa := &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, err := windows.UTF16PtrFromString(dir + `\open`)
	must(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, 0, 0)
	must(t, err)
	must(t, windows.CloseHandle(h))
	want(t, p.VerifyPath(dir+`\open`), ErrAccess)
	must(t, p.Restrict(dir+`\open`))
	must(t, p.VerifyPath(dir+`\open`))
	inherited := dir + `\inherited`
	must(t, os.WriteFile(inherited, nil, 0o600))
	want(t, p.VerifyPath(inherited), ErrAccess)
	must(t, p.Restrict(inherited))
	must(t, p.VerifyPath(inherited))
	want(t, Private{}.Restrict(inherited), ErrAccess)
	if err := p.Restrict(dir + `\missing`); err == nil {
		t.Fatal("restricted a path that is not there")
	}
}
