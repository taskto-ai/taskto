package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type fakeSigner struct {
	valid     bool
	runtime   bool
	taskAllow bool
	signed    int
	cdhash    string
}

func (f *fakeSigner) codesign(args ...string) (string, error) {
	switch args[0] {
	case "--verify":
		if !f.valid {
			return "", &toolExit{code: 1, out: "code object is not signed at all"}
		}
		return "", nil
	case "-d":
		if args[1] == "--entitlements" {
			if f.taskAllow {
				return "<plist><dict><key>com.apple.security.get-task-allow</key><true/></dict></plist>", nil
			}
			return "", nil
		}
		flags := "0x20002(adhoc,linker-signed)"
		if f.runtime {
			flags = "0x10002(adhoc,runtime)"
		}
		return "Executable=" + args[len(args)-1] + "\nCodeDirectory v=20500 size=300 flags=" + flags + " hashes=3+2 location=embedded\nCDHash=" + f.cdhash + "\nSignature=adhoc\n", nil
	case "--force":
		f.signed++
		f.valid, f.runtime, f.taskAllow = true, true, false
		f.cdhash = strings.Repeat("ab", 20)
		return "", nil
	}
	return "", errToolRefused
}

func TestAProgramWithTheRuntimeAndNoTaskAllowIsKeptAsItIs(t *testing.T) {
	f := &fakeSigner{valid: true, runtime: true, cdhash: strings.Repeat("0f", 20)}
	got, err := ensureHardenedProgram(f.codesign, "/x/taskto")
	if err != nil || got != f.cdhash || f.signed != 0 {
		t.Fatalf("%q %v signed %d", got, err, f.signed)
	}
}

func TestAProgramWithoutTheRuntimeOrWithTaskAllowOrUnsignedIsSignedAdHocWithTheRuntime(t *testing.T) {
	for name, f := range map[string]*fakeSigner{
		"linker signed only": {valid: true, cdhash: strings.Repeat("0f", 20)},
		"task allow":         {valid: true, runtime: true, taskAllow: true, cdhash: strings.Repeat("0f", 20)},
		"unsigned":           {},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ensureHardenedProgram(f.codesign, "/x/taskto")
			if err != nil || f.signed != 1 || got != strings.Repeat("ab", 20) {
				t.Fatalf("%q %v signed %d", got, err, f.signed)
			}
		})
	}
}

func TestAProgramThatSigningCannotMakeHardenedIsRefused(t *testing.T) {
	stubborn := func(args ...string) (string, error) {
		if args[0] == "--force" {
			return "", nil
		}
		return (&fakeSigner{valid: true, runtime: false, cdhash: strings.Repeat("0f", 20)}).codesign(args...)
	}
	if _, err := ensureHardenedProgram(stubborn, "/x/taskto"); !errors.Is(err, errProgramRuntime) {
		t.Fatalf("got %v", err)
	}
	broken := func(args ...string) (string, error) {
		if args[0] == "--force" {
			return "", &toolExit{code: 1}
		}
		return "", &toolExit{code: 1}
	}
	if _, err := ensureHardenedProgram(broken, "/x/taskto"); err == nil {
		t.Fatal("a program that cannot be signed was accepted")
	}
}

func TestCodesignOutputThatIsNotTheExpectedFormIsNotTrusted(t *testing.T) {
	for _, out := range []string{"", "CDHash=zz\n", "CodeDirectory v=1 flags=0x2(adhoc)\n", "CDHash=" + strings.Repeat("a", 40) + "\n"} {
		sign := func(args ...string) (string, error) {
			if args[0] == "-d" && args[1] == "--verbose=4" {
				return out, nil
			}
			return "", nil
		}
		if _, err := inspectProgram(sign, "/x/taskto"); !errors.Is(err, errProgramSignature) {
			t.Errorf("%q: %v", out, err)
		}
	}
}

func TestTheClosedToolsRefuseAnythingOutsideTheirList(t *testing.T) {
	for _, args := range [][]string{{}, {"load", "/x"}, {"submit", "-l", "x"}, {"print", ""}, {"print", "system/x\nbootout"}} {
		if _, err := runLaunchctl(args...); !errors.Is(err, errToolRefused) {
			t.Errorf("launchctl %q: %v", args, err)
		}
	}
	for _, args := range [][]string{{}, {"/x"}, {"--sign", "evil", "/x"}, {"-s", "-", "--force", "/x"}, {"--verify", "--strict", "relative"}, {"--force", "--options", "runtime", "-s", "-"}, {"--force", "--options", "runtime", "-s", "Developer", "/x"}, {"--force", "--options", "runtime", "--identifier", "other", "-s", "-", "/x"}} {
		if _, err := runCodesign(args...); !errors.Is(err, errToolRefused) {
			t.Errorf("codesign %q: %v", args, err)
		}
	}
}

func TestTheJobFactsComeFromTheTopLevelLinesOfLaunchctlPrint(t *testing.T) {
	running := "ai.taskto.node = {\n\tactive count = 1\n\tstate = running\n\n\tprogram = /x\n\tpid = 4242\n\tendpoints = {\n\t\t\"a\" = {\n\t\t\tpid = 9\n\t\t}\n\t}\n}\n"
	if pid, ok := systemJobProcess(running); !ok || pid != 4242 {
		t.Fatalf("%d %v", pid, ok)
	}
	for name, text := range map[string]string{
		"waiting":   "ai.taskto.node = {\n\tstate = waiting\n}\n",
		"nested":    "x = {\n\tstate = running\n\t\tpid = 7\n}\n",
		"no pid":    "x = {\n\tstate = running\n}\n",
		"launchd":   "x = {\n\tstate = running\n\tpid = 1\n}\n",
		"not a pid": "x = {\n\tstate = running\n\tpid = abc\n}\n",
	} {
		if pid, ok := systemJobProcess(text); ok {
			t.Errorf("%s: %d", name, pid)
		}
	}
}

func TestADisabledBackgroundItemIsReadFromPrintDisabled(t *testing.T) {
	list := func(text string) toolFunc { return func(...string) (string, error) { return text, nil } }
	for text, want := range map[string]bool{
		"disabled services = {\n\t\"ai.taskto.node\" => disabled\n}\n": true,
		"disabled services = {\n\t\"ai.taskto.node\" => enabled\n}\n":  false,
		"disabled services = {\n\t\"other\" => disabled\n}\n":          false,
		"": false,
	} {
		if got, err := list(text).disabled("system", "ai.taskto.node"); err != nil || got != want {
			t.Errorf("%q: %v %v", text, got, err)
		}
	}
	if _, err := toolFunc(func(...string) (string, error) { return "", errors.New("x") }).disabled("system", "x"); err == nil {
		t.Fatal("a failed listing was read as enabled")
	}
}

func TestALoginDomainWhoseListingIsLongerThanTheCapExistsAndAMissingOneDoesNot(t *testing.T) {
	for name, tc := range map[string]struct {
		err     error
		want    bool
		wantErr bool
	}{
		"printed":        {nil, true, false},
		"too long":       {errDsclOutput, true, false},
		"refused":        {&toolExit{code: 113}, false, false},
		"no domain":      {&toolExit{code: 112}, false, false},
		"another status": {&toolExit{code: 1}, false, true},
		"killed":         {&toolExit{code: -1}, false, true},
		"broken":         {errors.New("x"), false, true},
	} {
		run := toolFunc(func(...string) (string, error) { return "", tc.err })
		got, err := run.domainExists("gui/501")
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

func TestAStagedProgramIsCopiedSignedAndRenamedOverTheInstalledOneWithNothingLeftBehind(t *testing.T) {
	p := fixturePaths(t)
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("program"), 0700); err != nil {
		t.Fatal(err)
	}
	signer := &fakeSigner{}
	open := func() *os.File {
		f, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	staged, err := p.stageProgram(signer.codesign, open())
	if err != nil || staged.cdhash != signer.cdhash || signer.signed != 1 {
		t.Fatalf("%+v %v", staged, err)
	}
	if err = p.commitProgram(signer.codesign, staged, nil); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err = unix.Lstat(p.program, &st); err != nil || st.Mode&0777 != programMode || st.Nlink != 1 {
		t.Fatalf("%v %o", err, st.Mode)
	}
	if got, _ := os.ReadFile(p.program); string(got) != "program" {
		t.Fatalf("%q", got)
	}
	if left := names(t, p.copyDir); len(left) != 1 || left[0] != "taskto" {
		t.Fatalf("left behind %v", left)
	}
	second, err := p.stageProgram(signer.codesign, open())
	if err != nil {
		t.Fatal(err)
	}
	p.discardProgram(second)
	if left := names(t, p.copyDir); len(left) != 1 {
		t.Fatalf("a discarded copy was kept: %v", left)
	}
	if err = p.removeProgram(daemonRecord{Program: staged.digest}); err != nil {
		t.Fatal(err)
	}
	if err = p.removeProgram(daemonRecord{Program: staged.digest}); err != nil {
		t.Fatalf("the second removal: %v", err)
	}
	if left := names(t, p.copyDir); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

func TestACommitThatFindsAnotherSignatureThanTheStagedOneIsRefused(t *testing.T) {
	p := fixturePaths(t)
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("program"), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	signer := &fakeSigner{}
	staged, err := p.stageProgram(signer.codesign, file)
	if err != nil {
		t.Fatal(err)
	}
	signer.cdhash = strings.Repeat("cd", 20)
	var replaced *programReplacedError
	if err = p.commitProgram(signer.codesign, staged, nil); !errors.Is(err, errProgramSignature) || !errors.As(err, &replaced) {
		t.Fatalf("got %v", err)
	}
}

func TestACommitThatFailsBeforeTheRenameIsNotAReplacement(t *testing.T) {
	p := fixturePaths(t)
	var replaced *programReplacedError
	if err := p.commitProgram(func(...string) (string, error) { return "", nil }, stagedProgram{name: ".stage-missing"}, nil); err == nil || errors.As(err, &replaced) {
		t.Fatalf("got %v", err)
	}
}

func TestALoadedJobIsOnlyAbsentWhenLaunchctlSaysThereIsNoSuchDomainOrService(t *testing.T) {
	for name, tc := range map[string]struct {
		out     string
		err     error
		there   bool
		wantErr bool
	}{
		"printed":        {"job", nil, true, false},
		"too long":       {"", errDsclOutput, true, false},
		"no service":     {"", &toolExit{code: 113}, false, false},
		"no domain":      {"", &toolExit{code: 112}, false, false},
		"another status": {"", &toolExit{code: 1}, false, true},
		"killed":         {"", &toolExit{code: -1}, false, true},
		"not started":    {"", errors.New("x"), false, true},
	} {
		run := toolFunc(func(...string) (string, error) { return tc.out, tc.err })
		_, there, err := run.loaded("system/x")
		if there != tc.there || (err != nil) != tc.wantErr {
			t.Errorf("%s: %v %v", name, there, err)
		}
	}
}

func TestAProgramThatCannotBeSignedLeavesNoStagedFile(t *testing.T) {
	p := fixturePaths(t)
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("program"), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err = p.stageProgram(func(...string) (string, error) { return "", &toolExit{code: 1} }, file); err == nil {
		t.Fatal("an unsignable program was staged")
	}
	if left := names(t, p.copyDir); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

func stagedFrom(t *testing.T, p daemonPaths, signer *fakeSigner, content string) stagedProgram {
	t.Helper()
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	staged, err := p.stageProgram(signer.codesign, file)
	if err != nil {
		t.Fatal(err)
	}
	return staged
}

func TestAProgramAtTheDestinationIsReplacedOnlyWhenItsHashIsRecorded(t *testing.T) {
	p := fixturePaths(t)
	signer := &fakeSigner{}
	if err := os.WriteFile(p.program, []byte("somebody else's"), 0755); err != nil {
		t.Fatal(err)
	}
	staged := stagedFrom(t, p, signer, "ours")
	for name, owned := range map[string][]string{"nothing recorded": nil, "another hash": {sha256Hex([]byte("other"))}} {
		if err := p.commitProgram(signer.codesign, staged, owned); !errors.Is(err, errUnrecorded) {
			t.Fatalf("%s: %v", name, err)
		}
		if got, _ := os.ReadFile(p.program); string(got) != "somebody else's" {
			t.Fatalf("%s: a foreign program was replaced: %q", name, got)
		}
	}
	if err := p.commitProgram(signer.codesign, staged, []string{sha256Hex([]byte("somebody else's"))}); err != nil {
		t.Fatalf("a recorded hash: %v", err)
	}
	if got, _ := os.ReadFile(p.program); string(got) != "ours" || staged.digest != sha256Hex([]byte("ours")) {
		t.Fatalf("the program holds %q, staged digest %s", got, staged.digest)
	}
}

func TestANewProgramIsPublishedWithoutReplacingWhatAppearedAfterTheCheck(t *testing.T) {
	p := fixturePaths(t)
	dirFD, err := openRootDirectory(p.copyDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(dirFD) }()
	if err = os.WriteFile(filepath.Join(p.copyDir, "staged"), []byte("ours"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p.program, []byte("somebody else's"), 0755); err != nil {
		t.Fatal(err)
	}
	if err = publishRootFile(dirFD, "staged", filepath.Base(p.program), false); !errors.Is(err, unix.EEXIST) {
		t.Fatalf("got %v", err)
	}
	if got, _ := os.ReadFile(p.program); string(got) != "somebody else's" {
		t.Fatalf("the program holds %q", got)
	}
	if err = publishRootFile(dirFD, "staged", filepath.Base(p.program), true); err != nil {
		t.Fatal(err)
	}
}

func TestTheProgramIsRemovedOnlyWhenTheRecordHoldsItsHash(t *testing.T) {
	p := fixturePaths(t)
	if err := os.WriteFile(p.program, []byte("somebody else's"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, rec := range map[string]daemonRecord{
		"no hash":      {},
		"another hash": {Program: sha256Hex([]byte("other")), UpdatingProgram: sha256Hex([]byte("another"))},
	} {
		if err := p.removeProgram(rec); !errors.Is(err, errProgramChanged) {
			t.Fatalf("%s: %v", name, err)
		}
		if got, _ := os.ReadFile(p.program); string(got) != "somebody else's" {
			t.Fatalf("%s: the program was removed or changed: %q", name, got)
		}
	}
	for name, rec := range map[string]daemonRecord{
		"the installed hash": {Program: sha256Hex([]byte("somebody else's"))},
		"the pending hash":   {Program: sha256Hex([]byte("old")), UpdatingProgram: sha256Hex([]byte("somebody else's"))},
	} {
		if err := os.WriteFile(p.program, []byte("somebody else's"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := p.removeProgram(rec); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := os.Lstat(p.program); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", name, err)
		}
		if err := p.removeProgram(rec); err != nil {
			t.Fatalf("%s, again: %v", name, err)
		}
	}
}

func TestTheStagedProgramIsSyncedAfterItIsSignedAndBeforeItsDigest(t *testing.T) {
	p := fixturePaths(t)
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("program"), 0700); err != nil {
		t.Fatal(err)
	}
	signer := &fakeSigner{}
	previous := syncStagedFile
	t.Cleanup(func() { syncStagedFile = previous })
	signedAtSync := -1
	syncStagedFile = func(fd int) error {
		signedAtSync = signer.signed
		return previous(fd)
	}
	file, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	staged, err := p.stageProgram(signer.codesign, file)
	if err != nil || staged.digest == "" {
		t.Fatalf("%+v %v", staged, err)
	}
	if signedAtSync != 1 {
		t.Fatalf("synced with %d signatures made", signedAtSync)
	}
	failed := errors.New("sync failed")
	syncStagedFile = func(int) error { return failed }
	again, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = again.Close() })
	if _, err = p.stageProgram(signer.codesign, again); !errors.Is(err, failed) {
		t.Fatalf("got %v", err)
	}
	if left := names(t, p.copyDir); len(left) != 1 {
		t.Fatalf("a failed copy was kept: %v", left)
	}
}
