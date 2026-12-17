package nodes

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const multiValueSeparator = "\x1e"

type fakeDirectory struct {
	records     map[string]map[string]string
	writes      [][]string
	serial      int
	beforeWrite func(args []string) error
	afterWrite  func(args []string)
	afterRead   func(path, key string)
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{records: map[string]map[string]string{}}
}

func (f *fakeDirectory) add(path string, attrs map[string]string) {
	f.serial++
	record := map[string]string{"GeneratedUID": fmt.Sprintf("00000000-0000-0000-0000-%012d", f.serial), "RecordName": path[strings.LastIndex(path, "/")+1:]}
	for k, v := range attrs {
		record[k] = v
	}
	f.records[path] = record
}

func (f *fakeDirectory) wrote(kind, path, key string) int {
	count := 0
	for _, w := range f.writes {
		if w[1] == kind && w[2] == path && (key == "" || (len(w) > 3 && w[3] == key)) {
			count++
		}
	}
	return count
}

func (f *fakeDirectory) run(args ...string) ([]byte, error) {
	plist := len(args) > 0 && args[0] == "-plist"
	if plist {
		args = args[1:]
	}
	if len(args) < 3 || args[0] != "." {
		return nil, errors.New("unexpected command")
	}
	switch args[1] {
	case "-read":
		record, ok := f.records[args[2]]
		if !ok {
			return nil, errRecordNotFound
		}
		if !plist || len(args) != 4 {
			return nil, errors.New("unexpected read")
		}
		name := strings.TrimPrefix(args[3], dsclNativePrefix)
		var values []string
		if value, present := record[name]; present {
			values = strings.Split(value, multiValueSeparator)
		}
		out := plistDocument(dsclPlistKey(args[3]), values...)
		if f.afterRead != nil {
			f.afterRead(args[2], name)
		}
		return out, nil
	case "-create":
		if len(args) != 5 {
			return nil, errors.New("unexpected create")
		}
		if f.beforeWrite != nil {
			if err := f.beforeWrite(args); err != nil {
				return nil, err
			}
		}
		f.writes = append(f.writes, args)
		if _, ok := f.records[args[2]]; !ok {
			f.add(args[2], nil)
		}
		f.records[args[2]][args[3]] = args[4]
		if f.afterWrite != nil {
			f.afterWrite(args)
		}
		return nil, nil
	case "-delete":
		if f.beforeWrite != nil {
			if err := f.beforeWrite(args); err != nil {
				return nil, err
			}
		}
		f.writes = append(f.writes, args)
		if _, ok := f.records[args[2]]; !ok {
			return nil, errRecordNotFound
		}
		delete(f.records, args[2])
		if f.afterWrite != nil {
			f.afterWrite(args)
		}
		return nil, nil
	case "-list":
		var out strings.Builder
		paths := make([]string, 0, len(f.records))
		for path := range f.records {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			if rest, ok := strings.CutPrefix(path, args[2]+"/"); ok {
				if value, has := f.records[path][args[3]]; has {
					fmt.Fprintf(&out, "%-30s %s\n", rest, value)
				} else {
					out.WriteString(rest + "\n")
				}
			}
		}
		return []byte(out.String()), nil
	}
	return nil, errors.New("unexpected command")
}

func plistDocument(key string, values ...string) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n")
	if len(values) == 0 {
		b.WriteString("<dict/>\n")
	} else {
		b.WriteString("<dict>\n\t<key>" + key + "</key>\n\t<array>\n")
		for _, value := range values {
			var escaped strings.Builder
			_ = xml.EscapeText(&escaped, []byte(value))
			b.WriteString("\t\t<string>" + escaped.String() + "</string>\n")
		}
		b.WriteString("\t</array>\n</dict>\n")
	}
	b.WriteString("</plist>\n")
	return []byte(b.String())
}

type memRecordStore struct {
	files       map[string][]byte
	lockDir     int
	owner       uint32
	replaces    int
	failReplace func(n int) bool
}

func newMemRecordStore(t *testing.T) *memRecordStore {
	t.Helper()
	fd, err := unix.Open(t.TempDir(), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	return &memRecordStore{files: map[string][]byte{}, lockDir: fd, owner: st.Uid}
}

func (s *memRecordStore) read(name string, _ int) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, fmt.Errorf("open: %w", unix.ENOENT)
	}
	return data, nil
}

func (s *memRecordStore) create(name string, data []byte) error {
	if existing, ok := s.files[name]; ok && string(existing) != string(data) {
		return errors.New("an install record already exists")
	}
	s.files[name] = data
	return nil
}

func (s *memRecordStore) replace(name string, data []byte) error {
	s.replaces++
	if s.failReplace != nil && s.failReplace(s.replaces) {
		return errors.New("stopped before the record was replaced")
	}
	s.files[name] = data
	return nil
}

func (s *memRecordStore) remove(name string) error {
	delete(s.files, name)
	return nil
}

func (s *memRecordStore) lock() (func(), error) {
	return lockStateFileIn(s.lockDir, s.owner)
}

func fakeAccounts(t *testing.T) (directoryAccounts, *fakeDirectory, *memRecordStore) {
	t.Helper()
	f := newFakeDirectory()
	store := newMemRecordStore(t)
	return directoryAccounts{run: f.run, dir: "/unused", account: "_taskto-ci-unit", store: store, isRoot: func() bool { return true }}, f, store
}

func unitIntent(id uint32) installIntent {
	return installIntent{InstallID: strings.Repeat("ab", 16), Account: "_taskto-ci-unit", UID: id, GID: id, Phase: phaseAccount}
}

func seedIntent(t *testing.T, d directoryAccounts, i installIntent) {
	t.Helper()
	if err := d.records().create(installRecordName, mustJSON(t, i)); err != nil {
		t.Fatal(err)
	}
}

func createAttrs(t *testing.T, d directoryAccounts, path string, attrs []dsAttr) {
	t.Helper()
	for _, attr := range attrs {
		if err := d.setAttr(path, attr); err != nil {
			t.Fatal(err)
		}
	}
}

func installFully(t *testing.T) (directoryAccounts, *fakeDirectory, *memRecordStore, installIntent) {
	t.Helper()
	d, f, store := fakeAccounts(t)
	i, err := d.makeGateAccount()
	if err != nil {
		t.Fatal(err)
	}
	return d, f, store, i
}

func TestTheIDIsTheLastFreeNumberOfBothTheUsersAndTheGroups(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	for id := 300; id <= 308; id++ {
		f.add(fmt.Sprintf("/Users/_apple%d", id), map[string]string{"UniqueID": fmt.Sprint(id)})
	}
	f.add("/Users/nobody", map[string]string{"UniqueID": "-2"})
	f.add("/Users/no id", nil)
	for id := 395; id <= 399; id++ {
		f.add(fmt.Sprintf("/Groups/com.apple.access_%d", id), map[string]string{"PrimaryGroupID": fmt.Sprint(id)})
	}
	f.add("/Users/extra", map[string]string{"UniqueID": "394"})
	got, err := d.selectID()
	if err != nil || got != 393 {
		t.Fatalf("id %d %v", got, err)
	}
	f.add("/Groups/g393", map[string]string{"PrimaryGroupID": "393"})
	if got, err = d.selectID(); err != nil || got != 392 {
		t.Fatalf("id %d %v", got, err)
	}
}

func TestNoIDIsChosenWhenTheWholeRangeIsTaken(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	for id := idRangeLow; id <= idRangeHigh; id++ {
		kind := "/Users"
		attr := "UniqueID"
		if id%2 == 0 {
			kind, attr = "/Groups", "PrimaryGroupID"
		}
		f.add(fmt.Sprintf("%s/n%d", kind, id), map[string]string{attr: fmt.Sprint(id)})
	}
	if id, err := d.selectID(); !errors.Is(err, errNoFreeID) {
		t.Fatalf("id %d %v", id, err)
	}
}

func TestTheRoleAccountAndItsGroupAreMadeWithTheRecordedAttributes(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.makeGateAccount()
	if err != nil {
		t.Fatal(err)
	}
	if i.UID != idRangeHigh || i.GID != idRangeHigh || i.Phase != phaseRecorded {
		t.Fatalf("intent %+v", i)
	}
	user := f.records["/Users/_taskto-ci-unit"]
	for k, v := range map[string]string{"Comment": i.InstallID, "UniqueID": "399", "PrimaryGroupID": "399", "UserShell": "/usr/bin/false", "NFSHomeDirectory": "/var/empty", "RealName": "taskto node", "IsHidden": "1", "Password": "*"} {
		if user[k] != v {
			t.Errorf("%s: %q", k, user[k])
		}
	}
	if group := f.records["/Groups/_taskto-ci-unit"]; group["PrimaryGroupID"] != "399" || group["Comment"] != i.InstallID {
		t.Errorf("group %v", group)
	}
	if first := f.writes[0]; first[2] != "/Groups/_taskto-ci-unit" || first[3] != "Comment" {
		t.Errorf("the first write is %v", first)
	}
	if i.UserGeneratedUID != user["GeneratedUID"] || i.GroupGeneratedUID != f.records["/Groups/_taskto-ci-unit"]["GeneratedUID"] {
		t.Errorf("recorded %+v", i)
	}
	stored, found, err := d.intent()
	if err != nil || !found || stored != i {
		t.Fatalf("stored %+v %v %v", stored, found, err)
	}
	made := len(f.writes)
	again, err := d.makeGateAccount()
	if err != nil || again != i || len(f.writes) != made {
		t.Fatalf("a repeat wrote %d more: %+v %v", len(f.writes)-made, again, err)
	}
}

func TestTheGeneratedUIDOfARecordIsSavedBeforeAnyWriteAfterItsMarker(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	f.beforeWrite = func(args []string) error {
		if args[3] == "Comment" {
			return nil
		}
		saved, found, err := d.intent()
		if err != nil || !found {
			t.Errorf("intent %v %v", found, err)
			return nil
		}
		want := saved.GroupGeneratedUID
		if strings.HasPrefix(args[2], "/Users/") {
			want = saved.UserGeneratedUID
		}
		if want == "" || want != f.records[args[2]]["GeneratedUID"] {
			t.Errorf("%s of %s is written with %q saved", args[3], args[2], want)
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
}

func TestAnInstallStoppedBeforeAnyWriteOrBeforeAnySavedRecordIsFinishedByTheNext(t *testing.T) {
	total := func() int {
		d, f, _ := fakeAccounts(t)
		if _, err := d.makeGateAccount(); err != nil {
			t.Fatal(err)
		}
		return len(f.writes)
	}()
	for stop := 1; stop <= total+3; stop++ {
		d, f, store := fakeAccounts(t)
		replaceStop := stop - total
		if replaceStop > 0 {
			store.failReplace = func(n int) bool { return n == replaceStop }
		} else {
			writes := 0
			f.beforeWrite = func([]string) error {
				writes++
				if writes == stop {
					return errors.New("stopped")
				}
				return nil
			}
		}
		if _, err := d.makeGateAccount(); err == nil {
			t.Fatalf("stop %d: no failure", stop)
		}
		store.failReplace, f.beforeWrite = nil, nil
		i, err := d.makeGateAccount()
		if err != nil || i.Phase != phaseRecorded {
			t.Fatalf("stop %d: %+v %v", stop, i, err)
		}
		if i.UserGeneratedUID != f.records[i.userPath()]["GeneratedUID"] || i.GroupGeneratedUID != f.records[i.groupPath()]["GeneratedUID"] {
			t.Errorf("stop %d: recorded %+v", stop, i)
		}
		if f.wrote("-create", i.userPath(), "Comment") != 1 || f.wrote("-create", i.groupPath(), "Comment") != 1 {
			t.Errorf("stop %d: a record was made twice", stop)
		}
	}
}

func TestARecordWithoutTheMarkerIsNeverAdoptedOrRemovedWhateverElseItHolds(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, f, _ := fakeAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		f.add(kind+d.account, map[string]string{"GroupMembership": "alice"})
		foreign := fmt.Sprint(f.records[kind+d.account])
		if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s install: %v", kind, err)
		}
		if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s uninstall: %v", kind, err)
		}
		if len(f.writes) != 0 || fmt.Sprint(f.records[kind+d.account]) != foreign {
			t.Errorf("%s: changed %v", kind, f.writes)
		}
		if saved, found, e := d.intent(); e != nil || !found || saved != i {
			t.Errorf("%s: the intent changed: %+v", kind, saved)
		}
	}
}

func TestAUserMadeBySomeoneElseAfterOurGroupWasRecordedIsNotAdopted(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	writes := 0
	f.beforeWrite = func([]string) error {
		writes++
		if writes == 3 {
			return errors.New("stopped")
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err == nil {
		t.Fatal("no stop")
	}
	f.beforeWrite = nil
	f.add("/Users/"+d.account, map[string]string{"GroupMembership": "alice"})
	made := len(f.writes)
	if _, err := d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("install: %v", err)
	}
	if err := d.uninstall(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("uninstall: %v", err)
	}
	if len(f.writes) != made || f.records["/Groups/"+d.account] == nil {
		t.Errorf("something was changed: %v", f.writes[made:])
	}
}

func TestAnAccountMadeBeforeItsGeneratedUIDWasRecordedIsAdoptedByItsMarkerOnly(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	createAttrs(t, d, i.groupPath(), i.groupAttrs())
	createAttrs(t, d, i.userPath(), i.userAttrs())
	groupUID, userUID := f.records[i.groupPath()]["GeneratedUID"], f.records[i.userPath()]["GeneratedUID"]
	made := len(f.writes)
	got, err := d.makeGateAccount()
	if err != nil || got.Phase != phaseRecorded || got.GroupGeneratedUID != groupUID || got.UserGeneratedUID != userUID || len(f.writes) != made {
		t.Fatalf("%+v %v, %d writes", got, err, len(f.writes)-made)
	}
	d2, f2, _ := fakeAccounts(t)
	i2, err := d2.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	createAttrs(t, d2, i2.groupPath(), i2.groupAttrs())
	createAttrs(t, d2, i2.userPath(), i2.userAttrs())
	for range 2 {
		if err = d2.uninstall(); err != nil {
			t.Fatal(err)
		}
	}
	if len(f2.records) != 0 {
		t.Errorf("records left: %v", f2.records)
	}
	if _, found, e := d2.intent(); found || e != nil {
		t.Errorf("the intent is left: %v %v", found, e)
	}
}

func TestARecordStoppedPartwayIsCompletedAndNothingElseIsChanged(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i := unitIntent(350)
	seedIntent(t, d, i)
	f.add("/Users/_taskto-ci-unit", map[string]string{"Comment": i.InstallID, "UniqueID": "350"})
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
	if got := f.records["/Users/_taskto-ci-unit"]["Password"]; got != "*" {
		t.Fatalf("password %q", got)
	}
	d2, f2, _ := fakeAccounts(t)
	seedIntent(t, d2, i)
	f2.add("/Groups/_taskto-ci-unit", nil)
	if _, err := d2.makeGateAccount(); !errors.Is(err, errForeignAccount) || len(f2.writes) != 0 {
		t.Fatalf("an empty group record: %v", err)
	}
}

func TestAnAccountOfTheNameThatIsNotThisInstallsIsRefusedAndKept(t *testing.T) {
	i := unitIntent(350)
	for name, attrs := range map[string]map[string]string{
		"another comment":                 {"Comment": "other", "UniqueID": "350"},
		"no comment and another id":       {"UniqueID": "101"},
		"no comment and the same id":      {"UniqueID": "350"},
		"no comment and no id":            {"GroupMembership": "alice"},
		"the comment and another id":      {"Comment": i.InstallID, "UniqueID": "351"},
		"the comment and another group":   {"Comment": i.InstallID, "UniqueID": "350", "PrimaryGroupID": "20"},
		"the comment and a login shell":   {"Comment": i.InstallID, "UserShell": "/bin/zsh"},
		"the comment and a visible entry": {"Comment": i.InstallID, "IsHidden": "0"},
	} {
		d, f, _ := fakeAccounts(t)
		seedIntent(t, d, i)
		f.add("/Users/_taskto-ci-unit", attrs)
		before := fmt.Sprint(f.records["/Users/_taskto-ci-unit"])
		if _, err := d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s: %v", name, err)
		}
		if err := d.uninstall(); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s: uninstall %v", name, err)
		}
		if len(f.writes) != 0 || fmt.Sprint(f.records["/Users/_taskto-ci-unit"]) != before {
			t.Errorf("%s: changed %v", name, f.writes)
		}
	}
	d, f, _ := fakeAccounts(t)
	seedIntent(t, d, i)
	f.add("/Groups/_taskto-ci-unit", map[string]string{"PrimaryGroupID": "350"})
	if _, err := d.makeGateAccount(); !errors.Is(err, errForeignAccount) || len(f.writes) != 0 {
		t.Fatalf("a group with the id and no comment: %v", err)
	}
}

func TestARemovalRefusesAnAccountWhoseGeneratedUIDDiffers(t *testing.T) {
	d, f, _, i := installFully(t)
	made := len(f.writes)
	if here, err := d.removable(i.userPath(), i.userAttrs(), i.UserGeneratedUID); err != nil || !here {
		t.Fatalf("its own: %v %v", here, err)
	}
	if here, err := d.removable(i.userPath(), i.userAttrs(), ""); err != nil || !here {
		t.Fatalf("adopted: %v %v", here, err)
	}
	other := "00000000-0000-0000-0000-999999999999"
	if here, err := d.removable(i.userPath(), i.userAttrs(), other); !errors.Is(err, errAccountReplaced) || here {
		t.Fatalf("replaced: %v %v", here, err)
	}
	if _, ok := f.records[i.userPath()]; !ok || len(f.writes) != made {
		t.Fatal("the account was touched")
	}
	if here, err := d.removable("/Users/_taskto-ci-gone", i.userAttrs(), i.UserGeneratedUID); err != nil || here {
		t.Fatalf("absent: %v %v", here, err)
	}
	if err := d.remove(i.userPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.records[i.userPath()]; ok {
		t.Fatal("still there")
	}
	if err := d.remove(i.userPath()); err != nil {
		t.Fatalf("a repeat: %v", err)
	}
}

func TestAReinstallComparesBothGeneratedUIDsBeforeItWritesAnything(t *testing.T) {
	for name, replace := range map[string]struct{ replaced, damaged string }{
		"the user replaced and its shell missing":  {"/Users/", "/Users/"},
		"the group replaced and the user's shell":  {"/Groups/", "/Users/"},
		"the user replaced and the group's marker": {"/Users/", "/Groups/"},
	} {
		d, f, _, i := installFully(t)
		damaged := replace.damaged + d.account
		if replace.damaged == "/Users/" {
			delete(f.records[damaged], "UserShell")
		} else {
			delete(f.records[damaged], "Comment")
		}
		f.records[replace.replaced+d.account]["GeneratedUID"] = "00000000-0000-0000-0000-999999999999"
		made := len(f.writes)
		if _, err := d.makeGateAccount(); !errors.Is(err, errAccountReplaced) {
			t.Errorf("%s: %v", name, err)
		}
		if len(f.writes) != made {
			t.Errorf("%s: wrote %v", name, f.writes[made:])
		}
		if saved, _, _ := d.intent(); saved != i {
			t.Errorf("%s: the intent changed", name)
		}
	}
}

func TestARecordReplacedWhileItIsBeingWrittenIsReportedAndNotRecordedAsOurs(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	f.afterWrite = func(args []string) {
		if args[3] == "UserShell" {
			f.records[args[2]]["GeneratedUID"] = "00000000-0000-0000-0000-999999999999"
		}
	}
	if _, err := d.makeGateAccount(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("install: %v", err)
	}
	if f.wrote("-create", "/Users/"+d.account, "NFSHomeDirectory") != 0 {
		t.Error("a write followed the replacement")
	}
	saved, found, err := d.intent()
	if err != nil || !found || saved.Phase != phaseAccount || saved.UserGeneratedUID == "00000000-0000-0000-0000-999999999999" {
		t.Fatalf("the intent: %+v %v %v", saved, found, err)
	}
}

func TestARecordReplacedBetweenTheCheckAndTheDeleteIsNotDeleted(t *testing.T) {
	d, f, _, i := installFully(t)
	reads := 0
	f.afterRead = func(path, key string) {
		if path == i.userPath() && key == "GeneratedUID" {
			reads++
			if reads == 1 {
				f.records[path]["GeneratedUID"] = "00000000-0000-0000-0000-999999999999"
			}
		}
	}
	made := len(f.writes)
	if err := d.uninstall(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("uninstall: %v", err)
	}
	if len(f.writes) != made || f.records[i.userPath()] == nil || f.records[i.groupPath()] == nil {
		t.Errorf("something was deleted: %v", f.writes[made:])
	}
	if _, found, e := d.intent(); !found || e != nil {
		t.Errorf("the intent is gone: %v %v", found, e)
	}
}

func TestAGroupReplacedWhileTheUserIsDeletedIsNotDeleted(t *testing.T) {
	d, f, _, i := installFully(t)
	f.afterWrite = func(args []string) {
		if args[1] == "-delete" && args[2] == i.userPath() {
			f.records[i.groupPath()]["GeneratedUID"] = "00000000-0000-0000-0000-999999999999"
		}
	}
	if err := d.uninstall(); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("uninstall: %v", err)
	}
	if f.records[i.groupPath()] == nil || f.records[i.userPath()] != nil {
		t.Errorf("records: %v", f.records)
	}
	if f.wrote("-delete", i.groupPath(), "") != 0 {
		t.Error("the replacement group was deleted")
	}
	if _, found, e := d.intent(); !found || e != nil {
		t.Errorf("the intent is gone: %v %v", found, e)
	}
}

func TestTheStateLockIsExclusiveAndReleased(t *testing.T) {
	store := newMemRecordStore(t)
	unlock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.lock(); !errors.Is(err, errInstallBusy) {
		t.Fatalf("a second lock: %v", err)
	}
	unlock()
	again, err := store.lock()
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	again()
}

func TestAnInstallAndAnUninstallRefuseWhileAnotherHoldsTheStateLockAndChangeNothing(t *testing.T) {
	d, f, store := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err = d.install("person"); !errors.Is(err, errInstallBusy) {
		t.Fatalf("install: %v", err)
	}
	if err = d.uninstall(); !errors.Is(err, errInstallBusy) {
		t.Fatalf("uninstall: %v", err)
	}
	if saved, found, e := d.intent(); e != nil || !found || saved != i || len(f.writes) != 0 {
		t.Fatalf("changed: %+v %v %v %v", saved, found, e, f.writes)
	}
}

func TestAnIDTakenBeforeAnythingWasMadeIsChosenAgain(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	f.add("/Users/another", map[string]string{"UniqueID": fmt.Sprint(i.UID)})
	got, err := d.makeGateAccount()
	if err != nil || got.UID != i.UID-1 || got.GID != got.UID {
		t.Fatalf("%+v %v", got, err)
	}
	if f.records[got.userPath()]["UniqueID"] != fmt.Sprint(got.UID) || f.records[got.groupPath()]["PrimaryGroupID"] != fmt.Sprint(got.UID) {
		t.Errorf("the records do not have the new id: %v %v", f.records[got.userPath()], f.records[got.groupPath()])
	}
	if saved, _, _ := d.intent(); saved != got {
		t.Errorf("the intent: %+v", saved)
	}
}

func TestARecordedIDTakenAfterTheGroupWasMadeIsRefusedWithoutWritingTheID(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	writes := 0
	f.beforeWrite = func([]string) error {
		writes++
		if writes == 2 {
			return errors.New("stopped")
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err == nil {
		t.Fatal("no stop")
	}
	f.beforeWrite = nil
	saved, _, _ := d.intent()
	f.add("/Groups/another", map[string]string{"PrimaryGroupID": fmt.Sprint(saved.GID)})
	made := len(f.writes)
	if _, err := d.makeGateAccount(); !errors.Is(err, errIDTaken) {
		t.Fatalf("install: %v", err)
	}
	if len(f.writes) != made {
		t.Errorf("wrote %v", f.writes[made:])
	}
}

func TestAnIDTakenWhileTheAccountWasBeingMadeIsReportedBeforeSuccess(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	f.afterWrite = func(args []string) {
		if args[3] == "Password" {
			f.add("/Groups/another", map[string]string{"PrimaryGroupID": f.records["/Users/"+d.account]["UniqueID"]})
		}
	}
	if _, err := d.makeGateAccount(); !errors.Is(err, errIDTaken) {
		t.Fatalf("install: %v", err)
	}
	if saved, _, _ := d.intent(); saved.Phase != phaseAccount {
		t.Errorf("recorded as done: %+v", saved)
	}
}

func mustJSON(t *testing.T, i installIntent) []byte {
	t.Helper()
	data, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestThePersonIsLookedUpAndHostileRecordsAreRefused(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	good := map[string]string{"UniqueID": "501", "PrimaryGroupID": "20", "NFSHomeDirectory": "/Users/person"}
	f.add("/Users/person", good)
	got, err := d.lookupPerson("person")
	if err != nil || got.UID != 501 || got.GID != 20 || got.Home != "/Users/person" || !validGeneratedUID(got.GeneratedUID) {
		t.Fatalf("%+v %v", got, err)
	}
	for name, change := range map[string]map[string]string{
		"root":                    {"UniqueID": "0"},
		"a padded id":             {"UniqueID": "0501"},
		"a signed id":             {"UniqueID": "+501"},
		"a negative id":           {"UniqueID": "-2"},
		"a relative home":         {"NFSHomeDirectory": "Users/person"},
		"an unclean home":         {"NFSHomeDirectory": "/Users/../Users/person"},
		"the root as a home":      {"NFSHomeDirectory": "/"},
		"a bad generated uid":     {"GeneratedUID": "not-a-uid"},
		"a lowercase uid":         {"GeneratedUID": "b27234fc-fde5-4df2-aab7-3c93189eee86"},
		"a home that is too long": {"NFSHomeDirectory": "/" + strings.Repeat("a", personHomeLimit)},
	} {
		record := map[string]string{}
		for k, v := range good {
			record[k] = v
		}
		for k, v := range change {
			record[k] = v
		}
		f2 := newFakeDirectory()
		f2.add("/Users/person", record)
		if got, err = (directoryAccounts{run: f2.run}).lookupPerson("person"); err == nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for _, login := range []string{"_taskto-node", "12345", "a/b", "", "a b"} {
		if _, err = d.lookupPerson(login); err == nil {
			t.Errorf("login %q", login)
		}
	}
	if _, err = d.lookupPerson("nobody-here"); !errors.Is(err, errRecordNotFound) {
		t.Errorf("a missing person: %v", err)
	}
}

func TestOnlyANameOfTheRoleAccountsPrefixIsEverChanged(t *testing.T) {
	for name, want := range map[string]bool{
		"_taskto-node":                       true,
		"_taskto-ci-ab12":                    true,
		"_taskto-":                           false,
		"taskto-node":                        false,
		"_taskto-Node":                       false,
		"_taskto-a b":                        false,
		"_taskto-a/b":                        false,
		"root":                               false,
		"_taskto-" + strings.Repeat("a", 60): false,
	} {
		if got := validDirectoryName(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
	d := directoryAccounts{run: newFakeDirectory().run, dir: "/", account: "root"}
	if err := d.ready(); err == nil {
		t.Fatal("a name outside the prefix is ready")
	}
}

func TestAnInstallRecordIsValidOnlyInOneOfItsTwoPhases(t *testing.T) {
	uuid := "00000000-0000-0000-0000-000000000001"
	good := unitIntent(350)
	recorded := good
	recorded.Phase, recorded.UserGeneratedUID, recorded.GroupGeneratedUID = phaseRecorded, uuid, uuid
	groupOnly, both := good, good
	groupOnly.GroupGeneratedUID = uuid
	both.UserGeneratedUID, both.GroupGeneratedUID = uuid, uuid
	if !good.valid("_taskto-ci-unit") || !recorded.valid("_taskto-ci-unit") || !groupOnly.valid("_taskto-ci-unit") || !both.valid("_taskto-ci-unit") {
		t.Fatal("a good record was refused")
	}
	mutate := func(f func(*installIntent)) installIntent {
		i := good
		f(&i)
		return i
	}
	for name, i := range map[string]installIntent{
		"another account":              mutate(func(i *installIntent) { i.Account = "_taskto-ci-other" }),
		"an id below the range":        mutate(func(i *installIntent) { i.UID, i.GID = 299, 299 }),
		"an id above the range":        mutate(func(i *installIntent) { i.UID, i.GID = 400, 400 }),
		"different user and group id":  mutate(func(i *installIntent) { i.GID = 351 }),
		"a short install id":           mutate(func(i *installIntent) { i.InstallID = "ab" }),
		"an uppercase install id":      mutate(func(i *installIntent) { i.InstallID = strings.Repeat("AB", 16) }),
		"an unknown phase":             mutate(func(i *installIntent) { i.Phase = "done" }),
		"a user uid with no group uid": mutate(func(i *installIntent) { i.UserGeneratedUID = uuid }),
		"a bad group uid":              mutate(func(i *installIntent) { i.GroupGeneratedUID = "not-a-uid" }),
		"recorded without uids":        mutate(func(i *installIntent) { i.Phase = phaseRecorded }),
		"recorded with one uid":        mutate(func(i *installIntent) { i.Phase, i.UserGeneratedUID = phaseRecorded, uuid }),
	} {
		if i.valid("_taskto-ci-unit") {
			t.Errorf("%s accepted", name)
		}
	}
}
