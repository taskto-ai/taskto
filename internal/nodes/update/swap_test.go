package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
)

var errCut = errors.New("cut here")

func cutAt(step string) func(string) error {
	return func(at string) error {
		if at == step {
			return errCut
		}
		return nil
	}
}

func put(t *testing.T, root *os.Root, name, body string) {
	t.Helper()
	if err := root.WriteFile(name, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root *os.Root, name string) string {
	t.Helper()
	body, err := root.ReadFile(name)
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(body)
}

func TestUnixSwapKeepsThePreviousProgramAndReplacesAtomically(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto", "old")
	put(t, root, "taskto.new", "new")
	if err := (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("new")); err != nil {
		t.Fatal(err)
	}
	if got := read(t, root, "taskto"); got != "new" {
		t.Errorf("taskto = %q", got)
	}
	if got := read(t, root, PreviousName); got != "old" {
		t.Errorf("previous = %q", got)
	}
	if _, err := root.Lstat("taskto.new"); err == nil {
		t.Error("taskto.new is still there")
	}
}

func TestUnixSwapInterruptedAtEveryStepLeavesAWorkingProgramAndRetries(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"keep-previous", "replace", "sync"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			root := tempRoot(t)
			put(t, root, "taskto", "old")
			put(t, root, "taskto.new", "new")
			err := (Steps{Root: root, Hook: cutAt(step)}).SwapUnix("taskto", "taskto.new", sumOf("new"))
			if !errors.Is(err, errCut) {
				t.Fatalf("err = %v", err)
			}
			if got := read(t, root, "taskto"); got != "old" && got != "new" {
				t.Fatalf("after the cut the program is %q", got)
			}
			if _, err := root.Lstat("taskto.new"); err != nil && read(t, root, "taskto") != "new" {
				t.Fatal("the staged program is gone and the program is not the new one")
			}
			if read(t, root, "taskto") == "old" {
				if err := (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("new")); err != nil {
					t.Fatalf("retry: %v", err)
				}
			}
			if got := read(t, root, "taskto"); got != "new" {
				t.Errorf("after the retry the program is %q", got)
			}
			if got := read(t, root, PreviousName); got != "old" {
				t.Errorf("previous = %q", got)
			}
		})
	}
}

func TestUnixSwapNeedsAStagedProgram(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto", "old")
	wantCode(t, (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("new")), CodeNotStaged)
	if got := read(t, root, "taskto"); got != "old" {
		t.Errorf("taskto = %q", got)
	}
	if err := root.Symlink("taskto", "taskto.new"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("new")), CodeNotStaged)
}

func TestUnixSwapReplacesAnOlderPrevious(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto", "two")
	put(t, root, PreviousName, "one")
	put(t, root, "taskto.new", "three")
	if err := (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("three")); err != nil {
		t.Fatal(err)
	}
	if read(t, root, PreviousName) != "two" || read(t, root, "taskto") != "three" {
		t.Errorf("previous %q, program %q", read(t, root, PreviousName), read(t, root, "taskto"))
	}
}

func TestWindowsSwapInterruptedAtEveryStepIsRepairedAndRetried(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"retire-current", "promote", "sync"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			root := tempRoot(t)
			put(t, root, "taskto.exe", "old")
			put(t, root, "taskto.new", "new")
			err := (Steps{Root: root, Hook: cutAt(step)}).SwapWindows("taskto.exe", "taskto.new", sumOf("new"))
			if !errors.Is(err, errCut) {
				t.Fatalf("err = %v", err)
			}
			if err := RepairWindows(root, "taskto.exe"); err != nil {
				t.Fatal(err)
			}
			if got := read(t, root, "taskto.exe"); got != "old" && got != "new" {
				t.Fatalf("after the repair the program is %q", got)
			}
			if read(t, root, "taskto.exe") == "old" {
				if err := (Steps{Root: root}).SwapWindows("taskto.exe", "taskto.new", sumOf("new")); err != nil {
					t.Fatalf("retry: %v", err)
				}
			}
			if got := read(t, root, "taskto.exe"); got != "new" {
				t.Errorf("after the retry the program is %q", got)
			}
			if got := read(t, root, "taskto.exe.old"); got != "old" {
				t.Errorf(".old = %q", got)
			}
		})
	}
}

func TestWindowsRepairPutsOldBackWhenTheProgramIsMissing(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe.old", "old")
	put(t, root, "taskto.new", "new")
	if err := RepairWindows(root, "taskto.exe"); err != nil {
		t.Fatal(err)
	}
	if read(t, root, "taskto.exe") != "old" {
		t.Errorf("taskto.exe = %q", read(t, root, "taskto.exe"))
	}
	if read(t, root, "taskto.new") != "new" {
		t.Error("taskto.new was not left for the next update")
	}
}

func TestWindowsRepairLeavesAWorkingProgramAndItsNewFile(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "current")
	put(t, root, "taskto.exe.old", "old")
	put(t, root, "taskto.new", "new")
	if err := RepairWindows(root, "taskto.exe"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"taskto.exe": "current", "taskto.exe.old": "old", "taskto.new": "new"} {
		if got := read(t, root, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if err := RepairWindows(tempRoot(t), "taskto.exe"); err != nil {
		t.Errorf("repair with nothing there: %v", err)
	}
}

func TestWindowsFinishRemovesOldOnlyAfterTheNewProgramRan(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "new")
	put(t, root, "taskto.exe.old", "old")
	if err := FinishWindows(root, "taskto.exe"); err != nil {
		t.Fatal(err)
	}
	if _, err := root.Lstat("taskto.exe.old"); err == nil {
		t.Error(".old is still there")
	}
	if err := FinishWindows(root, "taskto.exe"); err != nil {
		t.Errorf("again: %v", err)
	}
}

func TestProgramFilesPerSystem(t *testing.T) {
	t.Parallel()
	windows := ProgramFiles(Target{"windows", "arm64"})
	if len(windows) != 2 || windows[0].Current != "taskto.exe" || windows[1].Current != "taskto-node.exe" {
		t.Errorf("windows = %+v", windows)
	}
	if got := ProgramFiles(Target{"darwin", "arm64"}); len(got) != 1 || got[0].Current != "taskto" {
		t.Errorf("darwin = %+v", got)
	}
	if !slices.Contains(Members(Target{"linux", "arm64"}), "taskto") {
		t.Error("linux has no taskto member")
	}
}

func sumOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func TestUnixSwapRefusesAFileThatIsNotTheCheckedOneAndChangesNothing(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto", "old")
	put(t, root, "taskto.new", "half written")
	wantCode(t, (Steps{Root: root}).SwapUnix("taskto", "taskto.new", sumOf("new")), CodeHashMismatch)
	if read(t, root, "taskto") != "old" {
		t.Errorf("taskto = %q", read(t, root, "taskto"))
	}
	if _, err := root.Lstat(PreviousName); err == nil {
		t.Error("a previous was made for a refused swap")
	}
}

func TestUnixSwapRefusesAFileReplacedBetweenTheCheckAndTheRename(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto", "old")
	put(t, root, "taskto.new", "new")
	hook := func(step string) error {
		if step == "replace" {
			if err := root.Remove("taskto.new"); err != nil {
				return err
			}
			return root.WriteFile("taskto.new", []byte("evil"), 0o700)
		}
		return nil
	}
	wantCode(t, (Steps{Root: root, Hook: hook}).SwapUnix("taskto", "taskto.new", sumOf("new")), CodeNotStaged)
	if read(t, root, "taskto") != "old" {
		t.Errorf("taskto = %q", read(t, root, "taskto"))
	}
}

func TestStagingNeverLeavesAPartialFileAtTheStagedName(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.new", "earlier")
	failing := io.MultiReader(strings.NewReader("part"), errReader{})
	if _, err := writeStaged(root, "taskto.new", failing); err == nil {
		t.Fatal("a failed copy succeeded")
	}
	if read(t, root, "taskto.new") != "earlier" {
		t.Errorf("the staged name holds %q", read(t, root, "taskto.new"))
	}
	entries, _ := os.ReadDir(root.Name())
	if len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("cut") }

func TestWindowsSwapRefusesAFileThatIsNotTheCheckedOneAndChangesNothing(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "old")
	put(t, root, "taskto.new", "tampered")
	wantCode(t, (Steps{Root: root}).SwapWindows("taskto.exe", "taskto.new", sumOf("new")), CodeHashMismatch)
	if read(t, root, "taskto.exe") != "old" || read(t, root, "taskto.new") != "tampered" {
		t.Errorf("a refused swap changed %q and %q", read(t, root, "taskto.exe"), read(t, root, "taskto.new"))
	}
	if _, err := root.Lstat("taskto.exe.old"); err == nil {
		t.Error("a refused swap left an .old")
	}
}

func TestWindowsSwapRollsBackAFileReplacedAfterItWasChecked(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "old")
	put(t, root, "taskto.new", "new")
	hook := func(step string) error {
		if step == "promote" {
			put(t, root, "taskto.new", "tampered")
		}
		return nil
	}
	wantCode(t, (Steps{Root: root, Hook: hook}).SwapWindows("taskto.exe", "taskto.new", sumOf("new")), CodeHashMismatch)
	if read(t, root, "taskto.exe") != "old" {
		t.Errorf("the program is %q after the rollback", read(t, root, "taskto.exe"))
	}
	if _, err := root.Lstat("taskto.exe.old"); err == nil {
		t.Error(".old was left after the rollback")
	}
}

func TestWindowsSwapOfTwoFilesChangesNeitherWhenTheSecondIsNotTheCheckedOne(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "old")
	put(t, root, "taskto-node.exe", "old keeper")
	put(t, root, "taskto.new", "new")
	put(t, root, "taskto-node.new", "tampered")
	err := (Steps{Root: root}).SwapWindowsAll([]WindowsPair{
		{Current: "taskto.exe", Staged: "taskto.new", Want: sumOf("new")},
		{Current: "taskto-node.exe", Staged: "taskto-node.new", Want: sumOf("new keeper")},
	})
	wantCode(t, err, CodeHashMismatch)
	if read(t, root, "taskto.exe") != "old" || read(t, root, "taskto-node.exe") != "old keeper" {
		t.Errorf("programs are %q and %q", read(t, root, "taskto.exe"), read(t, root, "taskto-node.exe"))
	}
}

func TestWindowsSwapOfTwoFilesRollsTheFirstBackWhenTheSecondFails(t *testing.T) {
	t.Parallel()
	root := tempRoot(t)
	put(t, root, "taskto.exe", "old")
	put(t, root, "taskto-node.exe", "old keeper")
	put(t, root, "taskto.new", "new")
	put(t, root, "taskto-node.new", "new keeper")
	if err := root.Mkdir("taskto-node.exe.old", 0o700); err != nil {
		t.Fatal(err)
	}
	put(t, root, "taskto-node.exe.old/keep", "x")
	err := (Steps{Root: root}).SwapWindowsAll([]WindowsPair{
		{Current: "taskto.exe", Staged: "taskto.new", Want: sumOf("new")},
		{Current: "taskto-node.exe", Staged: "taskto-node.new", Want: sumOf("new keeper")},
	})
	if err == nil {
		t.Fatal("a swap that could not finish reported success")
	}
	if read(t, root, "taskto.exe") != "old" || read(t, root, "taskto-node.exe") != "old keeper" {
		t.Errorf("programs are %q and %q", read(t, root, "taskto.exe"), read(t, root, "taskto-node.exe"))
	}
	if read(t, root, "taskto.new") != "new" {
		t.Errorf("the staged program is %q", read(t, root, "taskto.new"))
	}
}

func TestWindowsSwapOfTwoFilesInterruptedBetweenThemLeavesWorkingProgramsAfterRepair(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"retire-current", "promote"} {
		for _, pair := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s-%d", step, pair), func(t *testing.T) {
				t.Parallel()
				root := tempRoot(t)
				put(t, root, "taskto.exe", "old")
				put(t, root, "taskto-node.exe", "old keeper")
				put(t, root, "taskto.new", "new")
				put(t, root, "taskto-node.new", "new keeper")
				hits := 0
				hook := func(at string) error {
					if at == step {
						hits++
						if hits == pair {
							return errCut
						}
					}
					return nil
				}
				pairs := []WindowsPair{
					{Current: "taskto.exe", Staged: "taskto.new", Want: sumOf("new")},
					{Current: "taskto-node.exe", Staged: "taskto-node.new", Want: sumOf("new keeper")},
				}
				if err := (Steps{Root: root, Hook: hook}).SwapWindowsAll(pairs); !errors.Is(err, errCut) {
					t.Fatalf("err = %v", err)
				}
				for _, name := range []string{"taskto.exe", "taskto-node.exe"} {
					if err := RepairWindows(root, name); err != nil {
						t.Fatal(err)
					}
				}
				if got := read(t, root, "taskto.exe"); got != "old" && got != "new" {
					t.Fatalf("taskto.exe = %q", got)
				}
				if got := read(t, root, "taskto-node.exe"); got != "old keeper" && got != "new keeper" {
					t.Fatalf("taskto-node.exe = %q", got)
				}
				put(t, root, "taskto.new", "new")
				put(t, root, "taskto-node.new", "new keeper")
				if err := (Steps{Root: root}).SwapWindowsAll(pairs); err != nil {
					t.Fatalf("retry: %v", err)
				}
				if read(t, root, "taskto.exe") != "new" || read(t, root, "taskto-node.exe") != "new keeper" {
					t.Errorf("after the retry: %q, %q", read(t, root, "taskto.exe"), read(t, root, "taskto-node.exe"))
				}
			})
		}
	}
}
