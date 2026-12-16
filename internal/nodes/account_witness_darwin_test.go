package nodes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTheWitnessOfAHomeHoldsItsInodeBirthTimeAndFilesystem(t *testing.T) {
	dir := t.TempDir()
	fd := openTestDirectory(t, dir)
	w, err := captureAccountWitnessFD("person", fd)
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err = unix.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	if w.HomeIno != st.Ino || w.BirthSec != st.Btim.Sec || int64(w.BirthNsec) != st.Btim.Nsec || w.HomeSubvolume == 0 || w.NodeLogin != "person" {
		t.Fatalf("witness %+v stat %+v", w, st)
	}
	again, err := captureAccountWitnessFD("person", fd)
	if err != nil || again != w {
		t.Fatalf("again %+v %v", again, err)
	}
}

func TestTheWitnessOfAReplacedHomeDiffers(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	first, err := captureAccountWitnessFD("person", openTestDirectory(t, home))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	second, err := captureAccountWitnessFD("person", openTestDirectory(t, home))
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatalf("a replaced home has the same witness: %+v", first)
	}
}

func TestTheWitnessOfADifferentLoginDiffers(t *testing.T) {
	fd := openTestDirectory(t, t.TempDir())
	a, errA := captureAccountWitnessFD("one", fd)
	b, errB := captureAccountWitnessFD("two", fd)
	if errA != nil || errB != nil || a == b {
		t.Fatalf("%+v %v %+v %v", a, errA, b, errB)
	}
}

func TestOnlyANodeLoginThatIsNotTheGateAccountIsAWitnessName(t *testing.T) {
	for login, want := range map[string]bool{
		"person":       true,
		"first.last":   true,
		"a-b_c":        true,
		"_taskto-node": false,
		"":             false,
		"12345":        false,
		"a b":          false,
		"a/b":          false,
		"a\nb":         false,
	} {
		if got := validWitnessLogin(login); got != want {
			t.Errorf("%q: %v", login, got)
		}
	}
}

func TestTheWitnessIsRefusedForAnInvalidLogin(t *testing.T) {
	fd := openTestDirectory(t, t.TempDir())
	if w, err := captureAccountWitnessFD("a/b", fd); err == nil {
		t.Fatalf("witness %+v", w)
	}
}

func TestAWitnessRoundTripsAndOnlyItsOwnBytesAreAccepted(t *testing.T) {
	fd := openTestDirectory(t, t.TempDir())
	w, err := captureAccountWitnessFD("person", fd)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeAccountWitness(data)
	if err != nil || got != w {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = decodeAccountWitness(append([]byte(" "), data...)); err == nil {
		t.Fatal("a non-canonical form was accepted")
	}
}
