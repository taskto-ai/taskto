package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func privilegedAccounts(t *testing.T) (directoryAccounts, string) {
	t.Helper()
	if os.Getenv("TASKTO_MACOS_PRIVILEGED") != "1" {
		t.Skip("the privileged job sets TASKTO_MACOS_PRIVILEGED=1 and runs this as root")
	}
	if os.Getuid() != 0 || os.Geteuid() != 0 {
		t.Fatal("the privileged job must run this test as root")
	}
	person := os.Getenv("SUDO_USER")
	if person == "" {
		t.Fatal("the privileged job must run this test through sudo, so the person is SUDO_USER")
	}
	var random [4]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	name := "_taskto-ci-" + hex.EncodeToString(random[:])
	dir, err := os.MkdirTemp("/Library", "taskto-ci-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	removeCIRecords(t, "/Users/"+name, "/Groups/"+name)
	return directoryAccounts{run: runDscl, holding: runDsclHolding, dir: dir, account: name}, person
}

func removeCIRecords(t *testing.T, paths ...string) {
	t.Helper()
	t.Cleanup(func() {
		for _, path := range paths {
			if !strings.Contains(path, "/_taskto-ci-") {
				continue
			}
			found, err := readRaw(path)
			if err != nil {
				t.Errorf("cleanup: dscl -read %s: %v", path, err)
				continue
			}
			if !found {
				continue
			}
			if err = exec.Command(dsclProgram, ".", "-delete", path).Run(); err != nil {
				t.Errorf("cleanup: dscl -delete %s: %v", path, err)
			}
			if left, err := readRaw(path); err != nil || left {
				t.Errorf("cleanup: %s is still there or cannot be read: %v", path, err)
			}
		}
	})
}

func readRaw(path string) (bool, error) {
	err := exec.Command(dsclProgram, ".", "-read", path, "RecordName").Run()
	if isRecordNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func isRecordNotFound(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == dsclRecordNotFound
}

func rawDscl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(dsclProgram, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("dscl %v: %v: %s", args, err, out)
	}
	return string(out)
}

func rawRead(t *testing.T, path string, keys ...string) (string, bool) {
	t.Helper()
	out, err := exec.Command(dsclProgram, append([]string{".", "-read", path}, keys...)...).Output()
	if isRecordNotFound(err) {
		return "", false
	}
	if err != nil {
		t.Fatalf("dscl -read %s %v: %v", path, keys, err)
	}
	return string(out), true
}

func rawAttribute(t *testing.T, path, key string) string {
	t.Helper()
	out, found := rawRead(t, path, key)
	text := strings.TrimSpace(out)
	if !found || strings.HasPrefix(text, "No such key:") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(text, key+":"))
}

func rawExists(t *testing.T, path string) bool {
	t.Helper()
	_, found := rawRead(t, path, "RecordName")
	return found
}

func rawID(t *testing.T, flag, name string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/id", flag, name).Output()
	if err != nil {
		t.Fatalf("id %s %s: %v", flag, name, err)
	}
	return strings.TrimSpace(string(out))
}

func takenByDirectory(t *testing.T) map[int]bool {
	t.Helper()
	taken := map[int]bool{}
	for _, list := range [][]string{{"/Users", "UniqueID"}, {"/Groups", "PrimaryGroupID"}} {
		for _, field := range strings.Fields(rawDscl(t, ".", "-list", list[0], list[1])) {
			if id, err := strconv.Atoi(field); err == nil {
				taken[id] = true
			}
		}
	}
	return taken
}

func topFreeID(t *testing.T) int {
	t.Helper()
	taken := takenByDirectory(t)
	for id := idRangeHigh; id >= idRangeLow; id-- {
		if !taken[id] {
			return id
		}
	}
	t.Fatal("no free id")
	return 0
}

func readRecordFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPrivilegedTheGateAccountIsMadeAndRecordedOnceWhateverTheRepeats(t *testing.T) {
	d, person := privilegedAccounts(t)
	want := topFreeID(t)
	got, err := d.install(person)
	if err != nil {
		t.Fatal(err)
	}
	if int(got.GateUID) != want || got.GateGID != got.GateUID || got.Person.Login != person {
		t.Fatalf("installed %+v, top free id %d", got, want)
	}
	name := d.account
	for flag, value := range map[string]string{"-u": strconv.Itoa(want), "-g": strconv.Itoa(want)} {
		if id := rawID(t, flag, name); id != value {
			t.Errorf("id %s is %s", flag, id)
		}
	}
	groups := strings.Fields(rawID(t, "-Gn", name))
	sort.Strings(groups)
	nested := map[string]bool{"_lpoperator": true, "everyone": true, "localaccounts": true, name: true}
	for _, group := range groups {
		if !nested[group] && !strings.HasPrefix(group, "com.apple.sharepoint.group.") {
			t.Errorf("a group the account was not added to: %s in %v", group, groups)
		}
	}
	if !slices.Contains(groups, name) {
		t.Errorf("groups %v", groups)
	}
	user := "/Users/" + name
	for key, value := range map[string]string{"UserShell": "/usr/bin/false", "NFSHomeDirectory": "/var/empty", "dsAttrTypeNative:IsHidden": "1", "Password": "*"} {
		if v := rawAttribute(t, user, key); v != value {
			t.Errorf("%s is %q", key, v)
		}
	}
	intent, found, err := d.intent()
	if err != nil || !found || intent.Phase != phaseRecorded {
		t.Fatalf("intent %+v %v %v", intent, found, err)
	}
	if intent.UserGeneratedUID != rawAttribute(t, user, "GeneratedUID") || intent.GroupGeneratedUID != rawAttribute(t, "/Groups/"+name, "GeneratedUID") {
		t.Errorf("recorded %+v", intent)
	}
	if rawAttribute(t, user, "Comment") != intent.InstallID || rawAttribute(t, "/Groups/"+name, "Comment") != intent.InstallID {
		t.Errorf("comments are not the install id")
	}
	witnessPath := filepath.Join(d.dir, "accounts.json")
	witness, err := decodeAccountWitness(readRecordFile(t, witnessPath))
	if err != nil {
		t.Fatal(err)
	}
	personPath := "/Users/" + person
	if witness.NodeGeneratedUID != rawAttribute(t, personPath, "GeneratedUID") || witness.GateGeneratedUID != intent.UserGeneratedUID ||
		witness.NodeLogin != person || strconv.Itoa(int(witness.NodeUID)) != rawID(t, "-u", person) || witness.NodeHome != rawAttribute(t, personPath, "NFSHomeDirectory") {
		t.Errorf("witness %+v", witness)
	}
	intentBytes, witnessBytes := readRecordFile(t, filepath.Join(d.dir, installRecordName)), readRecordFile(t, witnessPath)
	again, err := d.install(person)
	if err != nil || again != got {
		t.Fatalf("repeat %+v %v", again, err)
	}
	if string(readRecordFile(t, filepath.Join(d.dir, installRecordName))) != string(intentBytes) || string(readRecordFile(t, witnessPath)) != string(witnessBytes) {
		t.Error("a repeat changed a record")
	}
}

func TestPrivilegedAForeignAccountOrGroupOfTheNameIsRefusedAndKept(t *testing.T) {
	for _, kind := range []string{"/Users", "/Groups"} {
		t.Run(kind, func(t *testing.T) {
			d, person := privilegedAccounts(t)
			path := kind + "/" + d.account
			rawDscl(t, ".", "-create", path, "Comment", "someone else")
			if _, err := d.install(person); !errors.Is(err, errForeignAccount) {
				t.Fatalf("install: %v", err)
			}
			if err := d.uninstall(); !errors.Is(err, errForeignAccount) {
				t.Fatalf("uninstall: %v", err)
			}
			if rawAttribute(t, path, "Comment") == "" || !rawExists(t, path) {
				t.Error("the foreign record was changed")
			}
			other := "/Groups/" + d.account
			if kind == "/Groups" {
				other = "/Users/" + d.account
			}
			if rawExists(t, other) {
				t.Error("the other record was made beside a foreign one")
			}
			if _, found, err := d.intent(); found || err != nil {
				t.Errorf("an install record was written: %v %v", found, err)
			}
		})
	}
}

func TestPrivilegedAnInstallStoppedBetweenTheTwoCreatesGoesOn(t *testing.T) {
	d, person := privilegedAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	createOwned(t, d, &i, i.group())
	if rawExists(t, "/Users/"+d.account) {
		t.Fatal("the user exists before its create")
	}
	got, err := d.install(person)
	if err != nil || got.GateUID != i.UID {
		t.Fatalf("%+v %v", got, err)
	}
	if rawID(t, "-u", d.account) != strconv.Itoa(int(i.UID)) {
		t.Error("the user does not have the recorded id")
	}
}
func TestPrivilegedAGroupStoppedBeforeItsIDGoesOn(t *testing.T) {
	d, person := privilegedAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	if err = d.setAttr(i.groupPath(), dsAttr{attrGeneratedUID, i.GroupGeneratedUID}); err != nil {
		t.Fatal(err)
	}
	if err = d.setAttr(i.groupPath(), dsAttr{"Comment", i.InstallID}); err != nil {
		t.Fatal(err)
	}
	i.GroupState = createCreated
	if err = d.saveIntent(i); err != nil {
		t.Fatal(err)
	}
	if _, err = d.install(person); err != nil {
		t.Fatal(err)
	}
	if rawID(t, "-g", d.account) != strconv.Itoa(int(i.GID)) {
		t.Error("the group does not have the recorded id")
	}
	if rawAttribute(t, i.groupPath(), "GeneratedUID") != i.GroupGeneratedUID {
		t.Error("the group does not have the saved GeneratedUID")
	}
}
func TestPrivilegedARecordLeftBareByABareCreateIsAdoptedByInstall(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, person := privilegedAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		if kind == "/Users/" {
			createOwned(t, d, &i, i.group())
		}
		markCreating(t, d, &i, kind == "/Groups/", kind == "/Users/")
		rawDscl(t, ".", "-create", kind+d.account)
		bare := rawAttribute(t, kind+d.account, "GeneratedUID")
		if !validGeneratedUID(bare) || bare == i.GroupGeneratedUID || bare == i.UserGeneratedUID {
			t.Fatalf("%s: the bare record has %q", kind, bare)
		}
		if _, err = d.install(person); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		recorded, _, err := d.intent()
		if err != nil || recorded.Phase != phaseRecorded {
			t.Fatalf("%s: %+v %v", kind, recorded, err)
		}
		want := recorded.GroupGeneratedUID
		if kind == "/Users/" {
			want = recorded.UserGeneratedUID
		}
		if want != bare || rawAttribute(t, kind+d.account, "GeneratedUID") != bare {
			t.Errorf("%s: the bare record was not the one adopted", kind)
		}
		if err = d.uninstall(); err != nil {
			t.Fatal(err)
		}
		if rawExists(t, "/Users/"+d.account) || rawExists(t, "/Groups/"+d.account) {
			t.Errorf("%s: an account is left after the uninstall", kind)
		}
	}
}
func TestPrivilegedABareRecordIsNotAdoptedBeforeItsCreateWasIssued(t *testing.T) {
	d, person := privilegedAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	rawDscl(t, ".", "-create", i.groupPath())
	bare := rawAttribute(t, i.groupPath(), "GeneratedUID")
	if _, err = d.install(person); !errors.Is(err, errForeignAccount) {
		t.Fatalf("install: %v", err)
	}
	if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("uninstall: %v", err)
	}
	if rawAttribute(t, i.groupPath(), "GeneratedUID") != bare || rawExists(t, i.userPath()) {
		t.Error("the foreign record was changed or a record was made beside it")
	}
	if saved, found, e := d.intent(); e != nil || !found || saved != i {
		t.Errorf("the intent changed: %+v %v %v", saved, found, e)
	}
}
func TestPrivilegedARecordLeftBareByABareCreateIsRemovedByUninstall(t *testing.T) {
	d, _ := privilegedAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	createOwned(t, d, &i, i.group())
	markCreating(t, d, &i, false, true)
	rawDscl(t, ".", "-create", i.userPath())
	for range 2 {
		if err = d.uninstall(); err != nil {
			t.Fatal(err)
		}
	}
	if rawExists(t, "/Users/"+d.account) || rawExists(t, "/Groups/"+d.account) {
		t.Error("an account is left")
	}
	if _, found, e := d.intent(); found || e != nil {
		t.Errorf("the install record is left: %v %v", found, e)
	}
}
func TestPrivilegedARecordWithoutTheMarkerIsNeverAdoptedOrRemoved(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, person := privilegedAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		path := kind + d.account
		rawDscl(t, ".", "-create", path, "GroupMembership", "root")
		before := rawAttribute(t, path, "GeneratedUID")
		if _, err = d.install(person); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s install: %v", kind, err)
		}
		if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s uninstall: %v", kind, err)
		}
		if rawAttribute(t, path, "GeneratedUID") != before || rawAttribute(t, path, "Comment") != "" || rawAttribute(t, path, "PrimaryGroupID") != "" {
			t.Errorf("%s: the foreign record was changed", kind)
		}
		if saved, found, e := d.intent(); e != nil || !found || saved != i {
			t.Errorf("%s: the intent changed: %+v %v %v", kind, saved, found, e)
		}
	}
}

func TestPrivilegedAnInstallAndAnUninstallRefuseWhileTheStateLockIsHeld(t *testing.T) {
	d, person := privilegedAccounts(t)
	if err := prepareInstallerMetadataDirectoriesAt(d.dir); err != nil {
		t.Fatal(err)
	}
	lock, err := lockStateDirectory(d.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.install(person); !errors.Is(err, errInstallBusy) {
		t.Fatalf("install: %v", err)
	}
	if err = d.uninstall(); !errors.Is(err, errInstallBusy) {
		t.Fatalf("uninstall: %v", err)
	}
	if rawExists(t, "/Users/"+d.account) || rawExists(t, "/Groups/"+d.account) {
		t.Error("an account was made while the lock was held")
	}
	lock.release()
	if _, err = d.install(person); err != nil {
		t.Fatalf("after the release: %v", err)
	}
}

func TestPrivilegedASameNamedAccountOfOtherCommentOrIDsIsRefusedAndKept(t *testing.T) {
	for name, attrs := range map[string][][2]string{
		"another comment": {{"Comment", "someone else"}},
		"another id":      {{"Comment", ""}, {"UniqueID", "398"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, person := privilegedAccounts(t)
			i, err := d.startIntent()
			if err != nil {
				t.Fatal(err)
			}
			user := "/Users/" + d.account
			for _, attr := range attrs {
				if attr[1] == "" {
					attr[1] = i.InstallID
				}
				rawDscl(t, ".", "-create", user, attr[0], attr[1])
			}
			before := rawAttribute(t, user, "GeneratedUID")
			if _, err = d.install(person); !errors.Is(err, errForeignAccount) {
				t.Fatalf("install: %v", err)
			}
			if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
				t.Fatalf("uninstall: %v", err)
			}
			if rawAttribute(t, user, "GeneratedUID") != before {
				t.Error("the account was replaced")
			}
			if rawExists(t, "/Groups/"+d.account) {
				t.Error("a group was made beside a foreign account")
			}
		})
	}
}

func TestPrivilegedARemovalRefusesAnAccountWhoseGeneratedUIDDiffers(t *testing.T) {
	d, person := privilegedAccounts(t)
	if _, err := d.install(person); err != nil {
		t.Fatal(err)
	}
	i, _, err := d.intent()
	if err != nil {
		t.Fatal(err)
	}
	user := "/Users/" + d.account
	rawDscl(t, ".", "-delete", user)
	createAttrs(t, d, i.userPath(), i.userAttrs())
	replacement := rawAttribute(t, user, "GeneratedUID")
	if replacement == i.UserGeneratedUID {
		t.Fatal("the replacement has the same GeneratedUID")
	}
	if err = d.uninstall(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("uninstall: %v", err)
	}
	if rawAttribute(t, user, "GeneratedUID") != replacement || !rawExists(t, "/Groups/"+d.account) {
		t.Error("the replacement or the group was removed")
	}
	if _, found, e := d.intent(); !found || e != nil {
		t.Errorf("the install record was removed: %v %v", found, e)
	}
}

func TestPrivilegedTheIDIsTakenFromTheTopOfTheRangeBelowWhatIsInUse(t *testing.T) {
	d, person := privilegedAccounts(t)
	top := topFreeID(t)
	blocker := "/Users/" + d.account + "-block"
	removeCIRecords(t, blocker)
	rawDscl(t, ".", "-create", blocker, "UniqueID", strconv.Itoa(top))
	want := topFreeID(t)
	if want >= top {
		t.Fatalf("the blocker did not take %d", top)
	}
	got, err := d.install(person)
	if err != nil || int(got.GateUID) != want || got.GateUID < idRangeLow || got.GateUID > idRangeHigh {
		t.Fatalf("%+v %v, want %d", got, err, want)
	}
	if err = d.uninstall(); err != nil {
		t.Fatal(err)
	}
	if rawAttribute(t, blocker, "UniqueID") != strconv.Itoa(top) {
		t.Error("the other account was touched")
	}
}

func TestPrivilegedUninstallRemovesWhatWasMadeAndCanBeRunTwice(t *testing.T) {
	d, person := privilegedAccounts(t)
	if _, err := d.install(person); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := d.uninstall(); err != nil {
			t.Fatal(err)
		}
	}
	if rawExists(t, "/Users/"+d.account) || rawExists(t, "/Groups/"+d.account) {
		t.Error("an account is left")
	}
	for _, name := range []string{installRecordName, "accounts.json"} {
		if _, err := os.Stat(filepath.Join(d.dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left: %v", name, err)
		}
	}
	if _, err := d.install(person); err != nil {
		t.Fatalf("install after uninstall: %v", err)
	}
}

func TestPrivilegedThePersonIsLookedUpInTheRealDirectory(t *testing.T) {
	d, person := privilegedAccounts(t)
	got, err := d.lookupPerson(person)
	if err != nil {
		t.Fatal(err)
	}
	if strconv.Itoa(int(got.UID)) != rawID(t, "-u", person) || strconv.Itoa(int(got.GID)) != rawID(t, "-g", person) || got.Home != rawAttribute(t, "/Users/"+person, "NFSHomeDirectory") {
		t.Errorf("%+v", got)
	}
	if _, err = d.lookupPerson("_taskto-ci-nobody-here"); !errors.Is(err, errRecordNotFound) {
		t.Errorf("a missing person: %v", err)
	}
}
