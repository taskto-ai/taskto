package nodes

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/cliworker"
)

type protectedFixture struct {
	root       string
	dir        string
	program    string
	protection sourceProtection
}

func newProtectedFixture(t *testing.T) protectedFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "bin")
	if err = os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "taskto")
	if err = os.WriteFile(program, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	var rootStat unix.Stat_t
	if err = unix.Stat(root, &rootStat); err != nil {
		t.Fatal(err)
	}
	own := rootStat.Uid
	return protectedFixture{root: root, dir: dir, program: program, protection: sourceProtection{
		owner:         func(uid uint32) bool { return uid == own },
		pathACL:       cliworker.PathWritableByACL,
		descriptorACL: cliworker.DescriptorWritableByACL,
		top:           root,
	}}
}

func (f protectedFixture) refused(t *testing.T, what string) {
	t.Helper()
	file, err := f.protection.open(f.program)
	if err == nil {
		_ = file.Close()
		t.Fatalf("%s: the program was opened", what)
	}
	if !errors.Is(err, errSourceUnprotected) {
		t.Fatalf("%s: %v", what, err)
	}
}

func chmodACL(t *testing.T, path string, args ...string) {
	t.Helper()
	if out, err := exec.Command("/bin/chmod", append(args, path)...).CombinedOutput(); err != nil {
		t.Fatalf("chmod %v: %v: %s", args, err, out)
	}
}

func TestAProgramInAChainOnlyRootCanWriteIsOpened(t *testing.T) {
	f := newProtectedFixture(t)
	file, err := f.protection.open(f.program)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err = unix.Fstat(int(file.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		t.Fatalf("%v %o", err, st.Mode)
	}
}

func TestAProgramThatAnotherAccountCouldReplaceIsRefused(t *testing.T) {
	cases := []struct {
		name    string
		breakIt func(t *testing.T, f *protectedFixture)
	}{
		{"a group-writable directory", func(t *testing.T, f *protectedFixture) {
			if err := os.Chmod(f.dir, 0775); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory others can write", func(t *testing.T, f *protectedFixture) {
			if err := os.Chmod(f.dir, 0757); err != nil {
				t.Fatal(err)
			}
		}},
		{"a group-writable ancestor above the directory", func(t *testing.T, f *protectedFixture) {
			if err := os.Chmod(f.root, 0775); err != nil {
				t.Fatal(err)
			}
		}},
		{"a program the group can write", func(t *testing.T, f *protectedFixture) {
			if err := os.Chmod(f.program, 0775); err != nil {
				t.Fatal(err)
			}
		}},
		{"a program others can write", func(t *testing.T, f *protectedFixture) {
			if err := os.Chmod(f.program, 0757); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory that is not root's", func(t *testing.T, f *protectedFixture) {
			f.protection.owner = func(uint32) bool { return false }
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newProtectedFixture(t)
			c.breakIt(t, &f)
			f.refused(t, c.name)
		})
	}
}

func TestAnAccessListOnTheDirectoryAboveTheProgramIsRefused(t *testing.T) {
	for _, right := range []string{"add_file", "add_subdirectory", "delete_child", "writeattr", "writeextattr", "writesecurity", "chown"} {
		t.Run(right, func(t *testing.T) {
			f := newProtectedFixture(t)
			if file, err := f.protection.open(f.program); err != nil {
				t.Fatal(err)
			} else {
				_ = file.Close()
			}
			chmodACL(t, f.dir, "+a", "everyone allow "+right)
			f.refused(t, right)
			chmodACL(t, f.dir, "-N")
			file, err := f.protection.open(f.program)
			if err != nil {
				t.Fatalf("after the list was removed: %v", err)
			}
			_ = file.Close()
		})
	}
}

func TestAnAccessListOnAnAncestorHigherUpIsRefused(t *testing.T) {
	f := newProtectedFixture(t)
	chmodACL(t, f.root, "+a", "everyone allow delete_child")
	f.refused(t, "an ancestor's access list")
}

func TestAnAccessListOnTheProgramItselfIsRefused(t *testing.T) {
	for _, right := range []string{"write", "append", "writeattr", "writeextattr", "writesecurity", "chown", "delete"} {
		t.Run(right, func(t *testing.T) {
			f := newProtectedFixture(t)
			chmodACL(t, f.program, "+a", "everyone allow "+right)
			f.refused(t, right)
		})
	}
}

func TestADenyOrInheritOnlyEntryDoesNotRefuseTheProgram(t *testing.T) {
	f := newProtectedFixture(t)
	chmodACL(t, f.dir, "+a", "everyone deny add_file")
	chmodACL(t, f.dir, "+a", "everyone allow add_file,file_inherit,only_inherit")
	file, err := f.protection.open(f.program)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
}

func TestAnAccessListThatCannotBeReadRefusesTheProgram(t *testing.T) {
	f := newProtectedFixture(t)
	f.protection.pathACL = func(string) (bool, error) { return false, errors.New("unreadable") }
	f.refused(t, "an unreadable path list")
	f = newProtectedFixture(t)
	f.protection.descriptorACL = func(int) (bool, error) { return false, errors.New("unreadable") }
	f.refused(t, "an unreadable descriptor list")
}

func TestTheOpenedFileMustBeTheRunningProgram(t *testing.T) {
	f := newProtectedFixture(t)
	var st unix.Stat_t
	if err := unix.Stat(f.program, &st); err != nil {
		t.Fatal(err)
	}
	same := identityOf(&st)
	f.protection.startup = &same
	file, err := f.protection.open(f.program)
	if err != nil {
		t.Fatalf("the running program itself: %v", err)
	}
	_ = file.Close()
	other := filepath.Join(f.dir, "other")
	if err = os.WriteFile(other, []byte("different"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(other, f.program); err != nil {
		t.Fatal(err)
	}
	f.refused(t, "a file that replaced the running program")
}

func TestAFileOpenedBeforeItsPathWasSwappedIsRefused(t *testing.T) {
	f := newProtectedFixture(t)
	other := filepath.Join(f.dir, "other")
	if err := os.WriteFile(other, []byte("different"), 0755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(f.program)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if err = f.protection.checkOpened(int(file.Fd()), f.program); err != nil {
		t.Fatalf("the same file: %v", err)
	}
	if err = f.protection.checkOpened(int(file.Fd()), other); !errors.Is(err, errSourceUnprotected) {
		t.Fatalf("a path that names another file: %v", err)
	}
}

func TestALinkToAProtectedProgramIsFollowedAndItsTargetChecked(t *testing.T) {
	f := newProtectedFixture(t)
	elsewhere := filepath.Join(f.root, "elsewhere")
	if err := os.Mkdir(elsewhere, 0777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(elsewhere, 0777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(elsewhere, "taskto")
	if err := os.Symlink(f.program, link); err != nil {
		t.Fatal(err)
	}
	file, err := f.protection.open(link)
	if err != nil {
		t.Fatalf("a link in an open directory to a protected program: %v", err)
	}
	_ = file.Close()
	if err = os.Chmod(f.dir, 0777); err != nil {
		t.Fatal(err)
	}
	if file, err = f.protection.open(link); err == nil {
		_ = file.Close()
		t.Fatal("a link to a program in an open directory was opened")
	}
}

func TestTheProductionCheckOpensASystemProgramAndRefusesOneOfTheCaller(t *testing.T) {
	system := productionSourceProtection()
	system.startup = nil
	file, err := system.open("/bin/ls")
	if err != nil {
		t.Fatalf("a program of the system: %v", err)
	}
	_ = file.Close()
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if file, err = productionSourceProtection().open(own); err == nil {
		_ = file.Close()
		t.Fatal("a program in the caller's own directory was opened")
	}
}
