package nodes

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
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
	afterBare   func(args []string) error
	failRead    func(path string) error
	reads       int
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
		if f.failRead != nil {
			if err := f.failRead(args[2]); err != nil {
				return nil, err
			}
		}
		record, ok := f.records[args[2]]
		if !ok {
			return nil, errRecordNotFound
		}
		if !plist {
			return nil, errors.New("unexpected read")
		}
		f.reads++
		keys := args[3:]
		var entries []plistEntry
		if len(keys) == 0 {
			names := make([]string, 0, len(record))
			for name := range record {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				key := dsclPlistKey(dsclReadKey(name))
				if name == "record_daemon_version" || name == "accountPolicyData" {
					key = dsclNativePrefix + name
				}
				entries = append(entries, plistEntry{key, strings.Split(record[name], multiValueSeparator)})
			}
			kind := "dsRecTypeStandard:Groups"
			if strings.HasPrefix(args[2], "/Users/") {
				kind = "dsRecTypeStandard:Users"
			}
			entries = append(entries, plistEntry{dsclStandardPrefix + "RecordType", []string{kind}}, plistEntry{dsclStandardPrefix + "AppleMetaNodeLocation", []string{"/Local/Default"}})
		}
		for _, key := range keys {
			name := strings.TrimPrefix(key, dsclNativePrefix)
			if value, present := record[name]; present {
				entries = append(entries, plistEntry{dsclPlistKey(key), strings.Split(value, multiValueSeparator)})
			}
		}
		out := plistRecord(entries)
		if f.afterRead != nil {
			f.afterRead(args[2], strings.Join(keys, ","))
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
			if f.afterBare != nil {
				if err := f.afterBare(args); err != nil {
					return nil, err
				}
			}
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

type plistEntry struct {
	key    string
	values []string
}

func plistRecord(entries []plistEntry) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n")
	if len(entries) == 0 {
		b.WriteString("<dict/>\n")
	} else {
		b.WriteString("<dict>\n")
		for _, entry := range entries {
			b.WriteString("\t<key>" + entry.key + "</key>\n\t<array>\n")
			for _, value := range entry.values {
				var escaped strings.Builder
				_ = xml.EscapeText(&escaped, []byte(value))
				b.WriteString("\t\t<string>" + escaped.String() + "</string>\n")
			}
			b.WriteString("\t</array>\n")
		}
		b.WriteString("</dict>\n")
	}
	b.WriteString("</plist>\n")
	return []byte(b.String())
}

func plistDocument(key string, values ...string) []byte {
	if len(values) == 0 {
		return plistRecord(nil)
	}
	return plistRecord([]plistEntry{{key, values}})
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

func (s *memRecordStore) lock() (*stateLock, error) {
	return lockStateFileIn(s.lockDir, s.owner)
}

func fakeAccounts(t *testing.T) (directoryAccounts, *fakeDirectory, *memRecordStore) {
	t.Helper()
	f := newFakeDirectory()
	store := newMemRecordStore(t)
	return directoryAccounts{run: f.run, dir: "/unused", account: "_taskto-ci-unit", store: store, isRoot: func() bool { return true }}, f, store
}

const (
	unitUserUID  = "AAAAAAAA-0000-4000-8000-000000000001"
	unitGroupUID = "AAAAAAAA-0000-4000-8000-000000000002"
	otherUID     = "00000000-0000-0000-0000-999999999999"
)

func unitIntent(id uint32) installIntent {
	return installIntent{InstallID: strings.Repeat("ab", 16), Account: "_taskto-ci-unit", UID: id, GID: id, Phase: phaseAccount, UserGeneratedUID: unitUserUID, GroupGeneratedUID: unitGroupUID}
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

func createOwned(t *testing.T, d directoryAccounts, i *installIntent, r recordRef) {
	t.Helper()
	if err := d.setAttr(r.path, dsAttr{attrGeneratedUID, *r.uuid}); err != nil {
		t.Fatal(err)
	}
	createAttrs(t, d, r.path, r.attrs)
	*r.state = createCreated
	if err := d.saveIntent(*i); err != nil {
		t.Fatal(err)
	}
}

func markCreating(t *testing.T, d directoryAccounts, i *installIntent, group, user bool) {
	t.Helper()
	if group {
		i.GroupState = createIssued
	}
	if user {
		i.UserState = createIssued
	}
	if err := d.saveIntent(*i); err != nil {
		t.Fatal(err)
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
	if first := f.writes[0]; first[2] != "/Groups/_taskto-ci-unit" || first[3] != attrGeneratedUID || first[4] != i.GroupGeneratedUID {
		t.Errorf("the first write is %v", first)
	}
	if second := f.writes[1]; second[2] != "/Groups/_taskto-ci-unit" || second[3] != "Comment" {
		t.Errorf("the second write is %v", second)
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

func TestTheGeneratedUIDsAreSavedInTheIntentBeforeAnyDirectoryWrite(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	writes := 0
	f.beforeWrite = func(args []string) error {
		writes++
		saved, found, err := d.intent()
		if err != nil || !found {
			t.Errorf("write %d: intent %v %v", writes, found, err)
			return nil
		}
		want := saved.GroupGeneratedUID
		if strings.HasPrefix(args[2], "/Users/") {
			want = saved.UserGeneratedUID
		}
		if !validGeneratedUID(want) {
			t.Errorf("write %d: %q is saved", writes, want)
		}
		if _, exists := f.records[args[2]]; exists && f.records[args[2]]["GeneratedUID"] != want {
			t.Errorf("%s of %s is written to a record that is not the saved one", args[3], args[2])
		}
		if args[3] == attrGeneratedUID && args[4] != want {
			t.Errorf("%s is made with %q and %q is saved", args[2], args[4], want)
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
	if writes == 0 {
		t.Fatal("nothing was written")
	}
}

func TestEachRecordIsMadeWithItsSavedGeneratedUIDAsItsFirstWrite(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.makeGateAccount()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, uuid string }{{i.groupPath(), i.GroupGeneratedUID}, {i.userPath(), i.UserGeneratedUID}} {
		var first []string
		for _, w := range f.writes {
			if w[2] == c.path {
				first = w
				break
			}
		}
		if first == nil || first[3] != attrGeneratedUID || first[4] != c.uuid || f.records[c.path]["GeneratedUID"] != c.uuid {
			t.Errorf("%s: first write %v", c.path, first)
		}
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
	for stop := 1; stop <= total+1; stop++ {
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

func stopAfterBareCreate(f *fakeDirectory, path string) {
	f.afterBare = func(args []string) error {
		if args[2] == path {
			return errors.New("stopped after the record was made and before its first attribute")
		}
		return nil
	}
}

func TestARecordLeftBareByAnInterruptedCreateIsAdoptedByTheNextInstall(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, f, _ := fakeAccounts(t)
		stopAfterBareCreate(f, kind+d.account)
		if _, err := d.makeGateAccount(); err == nil {
			t.Fatalf("%s: no stop", kind)
		}
		f.afterBare = nil
		bare := f.records[kind+d.account]["GeneratedUID"]
		before, _, _ := d.intent()
		if bare == "" || bare == before.GroupGeneratedUID || bare == before.UserGeneratedUID {
			t.Fatalf("%s: the bare record %q", kind, bare)
		}
		got, err := d.makeGateAccount()
		if err != nil || got.Phase != phaseRecorded {
			t.Fatalf("%s: %+v %v", kind, got, err)
		}
		adopted := got.GroupGeneratedUID
		if kind == "/Users/" {
			adopted = got.UserGeneratedUID
		}
		if adopted != bare || f.records[kind+d.account]["GeneratedUID"] != bare {
			t.Errorf("%s: adopted %q, the record has %q, was %q", kind, adopted, f.records[kind+d.account]["GeneratedUID"], bare)
		}
		if f.wrote("-create", kind+d.account, attrGeneratedUID) != 1 {
			t.Errorf("%s: the record was made twice", kind)
		}
		if saved, _, _ := d.intent(); saved != got {
			t.Errorf("%s: the intent %+v", kind, saved)
		}
	}
}

const realAccountPolicy = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n<plist version=\"1.0\">\n<dict>\n\t<key>creationTime</key>\n\t<real>1797479879.1445951</real>\n</dict>\n</plist>\n"

func TestABareUserWithTheAccountPolicyOfARealCreateIsAdoptedAndOtherPoliciesAreNot(t *testing.T) {
	for name, c := range map[string]struct {
		policy string
		kind   string
		want   bool
	}{
		"the real form":             {realAccountPolicy, "/Users/", true},
		"a policy on a group":       {realAccountPolicy, "/Groups/", false},
		"another key":               {strings.Replace(realAccountPolicy, "creationTime", "passwordLastSetTime", 1), "/Users/", false},
		"a second key":              {strings.Replace(realAccountPolicy, "</dict>", "\t<key>failedLoginCount</key>\n\t<integer>0</integer>\n</dict>", 1), "/Users/", false},
		"a time that is no number":  {strings.Replace(realAccountPolicy, "1797479879.1445951", "1e9", 1), "/Users/", false},
		"text after the document":   {realAccountPolicy + "x", "/Users/", false},
		"a different document type": {strings.Replace(realAccountPolicy, "PropertyList-1.0.dtd", "evil.dtd", 1), "/Users/", false},
	} {
		d, f, _ := fakeAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		if c.kind == "/Users/" {
			createOwned(t, d, &i, i.group())
		}
		markCreating(t, d, &i, c.kind == "/Groups/", c.kind == "/Users/")
		f.add(kind(c.kind, d), map[string]string{"record_daemon_version": "9054000", "accountPolicyData": c.policy})
		_, err = d.makeGateAccount()
		if c.want && err != nil || !c.want && !errors.Is(err, errForeignAccount) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func kind(prefix string, d directoryAccounts) string { return prefix + d.account }

func TestARecordWithTheDaemonVersionOfARealBareCreateIsAdopted(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	markCreating(t, d, &i, true, false)
	f.add(i.groupPath(), map[string]string{"record_daemon_version": "9054000"})
	got, err := d.makeGateAccount()
	if err != nil || got.GroupGeneratedUID != f.records[i.groupPath()]["GeneratedUID"] {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestTheAdoptedUUIDOfABareRecordIsSavedBeforeAnyWriteToIt(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	stopAfterBareCreate(f, "/Groups/"+d.account)
	if _, err := d.makeGateAccount(); err == nil {
		t.Fatal("no stop")
	}
	f.afterBare = nil
	bare := f.records["/Groups/"+d.account]["GeneratedUID"]
	f.beforeWrite = func(args []string) error {
		if saved, _, _ := d.intent(); saved.GroupGeneratedUID != bare || saved.GroupState != createCreated {
			t.Errorf("%s is written with %q and %q saved", args[3], saved.GroupGeneratedUID, saved.GroupState)
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
}

func TestARecordLeftBareByAnInterruptedCreateIsRemovedByUninstall(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, f, _ := fakeAccounts(t)
		stopAfterBareCreate(f, kind+d.account)
		if _, err := d.makeGateAccount(); err == nil {
			t.Fatalf("%s: no stop", kind)
		}
		f.afterBare = nil
		for range 2 {
			if err := d.uninstall(); err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
		}
		if len(f.records) != 0 {
			t.Errorf("%s: records left: %v", kind, f.records)
		}
		if _, found, e := d.intent(); found || e != nil {
			t.Errorf("%s: the intent is left: %v %v", kind, found, e)
		}
	}
}

func TestARecordHoldingAnythingBeyondABareCreateIsNeverAdopted(t *testing.T) {
	bare := func(kind string) map[string]string { return nil }
	for name, c := range map[string]struct {
		extra map[string]string
		alias string
	}{
		"a group membership":                 {extra: map[string]string{"GroupMembership": "alice"}},
		"a comment":                          {extra: map[string]string{"Comment": "x"}},
		"an id":                              {extra: map[string]string{"PrimaryGroupID": "350"}},
		"a second name":                      {extra: map[string]string{"RecordName": "_taskto-ci-unit" + multiValueSeparator + "other"}},
		"another name":                       {extra: map[string]string{"RecordName": "_taskto-ci-other"}},
		"a native attribute":                 {extra: map[string]string{"IsHidden": "1"}},
		"a daemon version that is no number": {extra: map[string]string{"record_daemon_version": "9054000x"}},
		"two daemon versions":                {extra: map[string]string{"record_daemon_version": "1" + multiValueSeparator + "2"}},
	} {
		for _, kind := range []string{"/Groups/", "/Users/"} {
			d, f, _ := fakeAccounts(t)
			i, err := d.startIntent()
			if err != nil {
				t.Fatal(err)
			}
			markCreating(t, d, &i, kind == "/Groups/", kind == "/Users/")
			f.add(kind+d.account, bare(kind))
			for k, v := range c.extra {
				f.records[kind+d.account][k] = v
			}
			before := fmt.Sprint(f.records[kind+d.account])
			if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
				t.Errorf("%s %s: install %v", name, kind, err)
			}
			if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
				t.Errorf("%s %s: uninstall %v", name, kind, err)
			}
			if len(f.writes) != 0 || fmt.Sprint(f.records[kind+d.account]) != before {
				t.Errorf("%s %s: changed %v", name, kind, f.writes)
			}
			want := i
			if kind == "/Groups/" {
				want.GroupState = createForeign
			} else {
				want.UserState = createForeign
			}
			if saved, _, _ := d.intent(); saved != want {
				t.Errorf("%s %s: the intent is %+v", name, kind, saved)
			}
		}
	}
}

func TestABareUserIsNotAdoptedWhileTheGroupIsNotOurs(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	markCreating(t, d, &i, false, true)
	f.add(i.userPath(), nil)
	if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("install: %v", err)
	}
	if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("uninstall: %v", err)
	}
	if len(f.writes) != 0 || f.records[i.groupPath()] != nil {
		t.Errorf("changed: %v %v", f.writes, f.records)
	}
}

func TestARecordWithOurMarkerAndAnotherGeneratedUIDIsNeitherAdoptedNorRemoved(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, f, _ := fakeAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		if kind == "/Users/" {
			createAttrs(t, d, i.groupPath(), append([]dsAttr{{attrGeneratedUID, i.GroupGeneratedUID}}, i.groupAttrs()...))
		}
		f.add(kind+d.account, map[string]string{"Comment": i.InstallID})
		made := len(f.writes)
		if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s install: %v", kind, err)
		}
		if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s uninstall: %v", kind, err)
		}
		if len(f.writes) != made || f.records[kind+d.account]["GeneratedUID"] == "" {
			t.Errorf("%s: changed %v", kind, f.writes[made:])
		}
		if saved, _, _ := d.intent(); saved != i {
			t.Errorf("%s: the intent changed: %+v", kind, saved)
		}
	}
}

func TestTheIdentityOfARecordIsReadInOneCall(t *testing.T) {
	d, f, _, i := installFully(t)
	before := f.reads
	have, present, err := d.identity(i.user())
	if err != nil || !present || have[attrGeneratedUID] != i.UserGeneratedUID || len(have) != len(i.userAttrs())+1 {
		t.Fatalf("%v %v %v", have, present, err)
	}
	if f.reads-before != 1 {
		t.Errorf("the identity took %d reads", f.reads-before)
	}
}

func TestARecordStoppedPartwayIsCompletedAndNothingElseIsChanged(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i := unitIntent(350)
	i.UserState, i.GroupState = createCreated, createCreated
	seedIntent(t, d, i)
	f.add("/Users/_taskto-ci-unit", map[string]string{"GeneratedUID": i.UserGeneratedUID, "Comment": i.InstallID, "UniqueID": "350"})
	f.add("/Groups/_taskto-ci-unit", map[string]string{"GeneratedUID": i.GroupGeneratedUID, "Comment": i.InstallID, "PrimaryGroupID": "350"})
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
	if got := f.records["/Users/_taskto-ci-unit"]["Password"]; got != "*" {
		t.Fatalf("password %q", got)
	}
	if f.wrote("-create", "/Users/_taskto-ci-unit", attrGeneratedUID) != 0 || f.wrote("-create", "/Users/_taskto-ci-unit", "Comment") != 0 {
		t.Error("an attribute that was there was written again")
	}
}
func TestAnAccountOfTheNameThatIsNotThisInstallsIsRefusedAndKept(t *testing.T) {
	i := unitIntent(350)
	i.UserState, i.GroupState = createCreated, createCreated
	for name, attrs := range map[string]map[string]string{
		"another comment":                      {"Comment": "other", "UniqueID": "350"},
		"no comment and another id":            {"UniqueID": "101"},
		"no comment and the same id":           {"UniqueID": "350"},
		"no comment and no id":                 {"GroupMembership": "alice"},
		"the comment and another id":           {"Comment": i.InstallID, "UniqueID": "351"},
		"the comment and another group":        {"Comment": i.InstallID, "UniqueID": "350", "PrimaryGroupID": "20"},
		"the comment and a login shell":        {"Comment": i.InstallID, "UserShell": "/bin/zsh"},
		"the comment and a visible entry":      {"Comment": i.InstallID, "IsHidden": "0"},
		"our uid and another comment":          {"GeneratedUID": i.UserGeneratedUID, "Comment": "other"},
		"our uid and another id":               {"GeneratedUID": i.UserGeneratedUID, "UniqueID": "351"},
		"our uid and a login shell":            {"GeneratedUID": i.UserGeneratedUID, "UserShell": "/bin/zsh"},
		"another uid and the comment alone":    {"GeneratedUID": otherUID, "Comment": i.InstallID},
		"the group's uid on the user's record": {"GeneratedUID": i.GroupGeneratedUID, "Comment": i.InstallID},
	} {
		d, f, _ := fakeAccounts(t)
		seedIntent(t, d, i)
		f.add("/Groups/_taskto-ci-unit", map[string]string{"GeneratedUID": i.GroupGeneratedUID, "Comment": i.InstallID, "PrimaryGroupID": "350"})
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
	if err := d.removeOwned(i, recordRef{path: "/Users/_taskto-ci-gone", attrs: i.userAttrs(), uuid: &i.UserGeneratedUID, state: &i.UserState}); err != nil {
		t.Fatalf("absent: %v", err)
	}
	other := otherUID
	replaced := recordRef{path: i.userPath(), attrs: i.userAttrs(), uuid: &other, state: &i.UserState}
	if err := d.removeOwned(i, replaced); !errors.Is(err, errAccountReplaced) {
		t.Fatalf("replaced: %v", err)
	}
	unrecorded := i
	unrecorded.Phase = phaseAccount
	if err := d.removeOwned(unrecorded, replaced); !errors.Is(err, errForeignAccount) {
		t.Fatalf("not ours: %v", err)
	}
	if _, ok := f.records[i.userPath()]; !ok || len(f.writes) != made {
		t.Fatal("the account was touched")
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
		if path == i.userPath() && strings.HasPrefix(key, attrGeneratedUID) {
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
	lock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.lock(); !errors.Is(err, errInstallBusy) {
		t.Fatalf("a second lock: %v", err)
	}
	lock.release()
	again, err := store.lock()
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	again.release()
}
func TestAnInstallAndAnUninstallRefuseWhileAnotherHoldsTheStateLockAndChangeNothing(t *testing.T) {
	d, f, store := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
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
		if writes == 3 {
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

func TestAnIDTakenAfterTheLastRecordWasVerifiedIsFoundBeforeSuccess(t *testing.T) {
	install := func(d directoryAccounts, f *fakeDirectory, onRead func(n int)) (int, error) {
		count := 0
		f.afterRead = func(path, key string) {
			if path == "/Users/"+d.account && onRead != nil {
				count++
				onRead(count)
			}
		}
		_, err := d.makeGateAccount()
		return count, err
	}
	total := 0
	pd, pf, _ := fakeAccounts(t)
	pf.afterRead = nil
	reads := 0
	pf.afterRead = func(path, key string) {
		if path == "/Users/"+pd.account {
			reads++
		}
	}
	if _, err := pd.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
	total = reads
	d, f, _ := fakeAccounts(t)
	_, err := install(d, f, func(n int) {
		if n == total {
			f.add("/Groups/another", map[string]string{"PrimaryGroupID": f.records["/Users/"+d.account]["UniqueID"]})
		}
	})
	if !errors.Is(err, errIDTaken) {
		t.Fatalf("install: %v", err)
	}
	if saved, _, _ := d.intent(); saved.Phase != phaseAccount {
		t.Errorf("recorded as done: %+v", saved)
	}
}

func TestAnIDTakenAfterTheGroupWasMadeIsRefusedBeforeTheUserIsCreated(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	writes := 0
	f.beforeWrite = func([]string) error {
		writes++
		if writes == 4 {
			return errors.New("stopped")
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err == nil {
		t.Fatal("no stop")
	}
	f.beforeWrite = nil
	saved, _, _ := d.intent()
	if f.records[saved.groupPath()]["PrimaryGroupID"] != fmt.Sprint(saved.GID) || f.records[saved.userPath()] != nil {
		t.Fatalf("the stop is not between the two records: %v", f.records)
	}
	f.add("/Groups/another", map[string]string{"PrimaryGroupID": fmt.Sprint(saved.GID)})
	made := len(f.writes)
	if _, err := d.makeGateAccount(); !errors.Is(err, errIDTaken) {
		t.Fatalf("install: %v", err)
	}
	if len(f.writes) != made || f.records[saved.userPath()] != nil {
		t.Errorf("wrote %v", f.writes[made:])
	}
}

func TestAnIDTakenWhileTheFirstRecordWasBeingMadeIsRefusedBeforeTheSecond(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	f.afterWrite = func(args []string) {
		if args[3] == "Comment" && args[2] == "/Groups/"+d.account {
			f.add("/Users/another", map[string]string{"UniqueID": f.records[args[2]]["PrimaryGroupID"]})
			f.records["/Users/another"]["UniqueID"] = "399"
		}
	}
	if _, err := d.makeGateAccount(); !errors.Is(err, errIDTaken) {
		t.Fatalf("install: %v", err)
	}
	if f.records["/Users/"+d.account] != nil {
		t.Error("the user was made with a taken id")
	}
}

func TestAnInstallPassesItsLockToEveryDirectoryCommandAndUninstallToo(t *testing.T) {
	for _, op := range []string{"install", "uninstall"} {
		d, f, store := fakeAccounts(t)
		var held []*os.File
		calls := 0
		d.holding = func(lock *os.File) dsclFunc {
			held = append(held, lock)
			return func(args ...string) ([]byte, error) {
				calls++
				if lock == nil {
					t.Errorf("%s: a command without the lock", op)
				}
				return f.run(args...)
			}
		}
		_ = store
		if op == "install" {
			_, _ = d.install("nobody-here")
		} else {
			if err := d.uninstall(); err != nil {
				t.Fatal(err)
			}
		}
		if len(held) != 1 || held[0] == nil {
			t.Errorf("%s: the lock was given %d times", op, len(held))
		}
		if op == "install" && calls == 0 {
			t.Errorf("%s: no command ran through the lock", op)
		}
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
	good := unitIntent(350)
	recorded := good
	recorded.Phase = phaseRecorded
	recorded.UserState, recorded.GroupState = createCreated, createCreated
	if !good.valid("_taskto-ci-unit") || !recorded.valid("_taskto-ci-unit") {
		t.Fatal("a good record was refused")
	}
	for _, state := range []string{"", createIssued, createForeign} {
		unfinished := recorded
		unfinished.UserState = state
		if unfinished.valid("_taskto-ci-unit") {
			t.Errorf("a recorded install with the user %q accepted", state)
		}
		unfinished = recorded
		unfinished.GroupState = state
		if unfinished.valid("_taskto-ci-unit") {
			t.Errorf("a recorded install with the group %q accepted", state)
		}
	}
	mutate := func(f func(*installIntent)) installIntent {
		i := good
		f(&i)
		return i
	}
	for name, i := range map[string]installIntent{
		"another account":             mutate(func(i *installIntent) { i.Account = "_taskto-ci-other" }),
		"an id below the range":       mutate(func(i *installIntent) { i.UID, i.GID = 299, 299 }),
		"an id above the range":       mutate(func(i *installIntent) { i.UID, i.GID = 400, 400 }),
		"different user and group id": mutate(func(i *installIntent) { i.GID = 351 }),
		"a short install id":          mutate(func(i *installIntent) { i.InstallID = "ab" }),
		"an uppercase install id":     mutate(func(i *installIntent) { i.InstallID = strings.Repeat("AB", 16) }),
		"an unknown phase":            mutate(func(i *installIntent) { i.Phase = "done" }),
		"no user uid":                 mutate(func(i *installIntent) { i.UserGeneratedUID = "" }),
		"no group uid":                mutate(func(i *installIntent) { i.GroupGeneratedUID = "" }),
		"a bad group uid":             mutate(func(i *installIntent) { i.GroupGeneratedUID = "not-a-uid" }),
		"a lowercase user uid":        mutate(func(i *installIntent) { i.UserGeneratedUID = strings.ToLower(unitUserUID) }),
		"the same uid twice":          mutate(func(i *installIntent) { i.GroupGeneratedUID = i.UserGeneratedUID }),
	} {
		if i.valid("_taskto-ci-unit") {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestABareRecordIsNotAdoptedBeforeItsCreateWasIssued(t *testing.T) {
	for _, kind := range []string{"/Groups/", "/Users/"} {
		d, f, _ := fakeAccounts(t)
		i, err := d.startIntent()
		if err != nil {
			t.Fatal(err)
		}
		if kind == "/Users/" {
			createOwned(t, d, &i, i.group())
		}
		made := len(f.writes)
		f.add(kind+d.account, nil)
		foreign := fmt.Sprint(f.records[kind+d.account])
		if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s install: %v", kind, err)
		}
		if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
			t.Fatalf("%s uninstall: %v", kind, err)
		}
		if len(f.writes) != made || fmt.Sprint(f.records[kind+d.account]) != foreign {
			t.Errorf("%s: changed %v", kind, f.writes[made:])
		}
		if saved, _, _ := d.intent(); saved != i {
			t.Errorf("%s: the intent changed: %+v", kind, saved)
		}
	}
}

func TestEachCreateIsSavedAsIssuedBeforeItIsMadeAndNotBefore(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	if i.GroupState != "" || i.UserState != "" {
		t.Fatalf("a create is marked before it was issued: %+v", i)
	}
	f.beforeWrite = func(args []string) error {
		if args[3] != attrGeneratedUID {
			return nil
		}
		saved, _, e := d.intent()
		if e != nil {
			t.Fatal(e)
		}
		state := saved.GroupState
		if args[2] == saved.userPath() {
			state = saved.UserState
		}
		if state != createIssued {
			t.Errorf("%s is created with the state %q saved", args[2], state)
		}
		return nil
	}
	if _, err = d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
}

func makeRecordBeforeOurCreate(f *fakeDirectory, path string, attrs map[string]string) {
	f.beforeWrite = func(args []string) error {
		if args[2] == path && args[3] == attrGeneratedUID {
			if _, exists := f.records[path]; !exists {
				f.add(path, attrs)
			}
		}
		return nil
	}
}

func TestARecordAnotherToolMadeAfterTheAbsenceCheckIsNeverClaimedOrRemoved(t *testing.T) {
	for name, attrs := range map[string]map[string]string{
		"a group membership": {"GroupMembership": "alice"},
		"another comment":    {"Comment": "someone else"},
		"ids":                {"PrimaryGroupID": "350", "UniqueID": "350"},
	} {
		for _, kind := range []string{"/Groups/", "/Users/"} {
			d, f, _ := fakeAccounts(t)
			path := kind + d.account
			makeRecordBeforeOurCreate(f, path, attrs)
			if _, err := d.makeGateAccount(); !errors.Is(err, errForeignAccount) || !errors.Is(err, errNameClash) {
				t.Fatalf("%s %s: install %v", name, kind, err)
			}
			f.beforeWrite = nil
			made := len(f.writes)
			saved, found, err := d.intent()
			if err != nil || !found {
				t.Fatalf("%s %s: intent %v %v", name, kind, found, err)
			}
			state := saved.GroupState
			if kind == "/Users/" {
				state = saved.UserState
			}
			if state != createForeign {
				t.Errorf("%s %s: the record is not marked foreign: %q", name, kind, state)
			}
			if _, err = d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
				t.Errorf("%s %s: retry %v", name, kind, err)
			}
			if err = d.uninstall(); !errors.Is(err, errForeignAccount) {
				t.Errorf("%s %s: uninstall %v", name, kind, err)
			}
			if len(f.writes) != made {
				t.Errorf("%s %s: a retry or an uninstall wrote %v", name, kind, f.writes[made:])
			}
			held := f.records[path]
			for k, v := range attrs {
				if held[k] != v {
					t.Errorf("%s %s: %s is %q", name, kind, k, held[k])
				}
			}
			if f.wrote("-delete", path, "") != 0 {
				t.Errorf("%s %s: the foreign record was deleted", name, kind)
			}
		}
	}
}

func TestAnUninstallAfterTheClashIsResolvedRemovesWhatIsOurs(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	user := "/Users/" + d.account
	makeRecordBeforeOurCreate(f, user, map[string]string{"GroupMembership": "alice"})
	if _, err := d.makeGateAccount(); !errors.Is(err, errNameClash) {
		t.Fatalf("install: %v", err)
	}
	f.beforeWrite = nil
	if err := d.uninstall(); !errors.Is(err, errForeignAccount) || f.records["/Groups/"+d.account] == nil {
		t.Fatalf("uninstall with the clash: %v", err)
	}
	delete(f.records, user)
	if err := d.uninstall(); err != nil {
		t.Fatalf("uninstall after the clash was resolved: %v", err)
	}
	if len(f.records) != 0 {
		t.Errorf("left: %v", f.records)
	}
	if _, found, e := d.intent(); found || e != nil {
		t.Errorf("the intent is left: %v %v", found, e)
	}
}

func TestAReinstallRefusesAMissingRecordedAccountBeforeAnyWrite(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, f *fakeDirectory, i installIntent){
		"a missing user and a group without its comment": func(t *testing.T, f *fakeDirectory, i installIntent) {
			delete(f.records, i.userPath())
			delete(f.records[i.groupPath()], "Comment")
		},
		"both missing and the id taken": func(t *testing.T, f *fakeDirectory, i installIntent) {
			delete(f.records, i.userPath())
			delete(f.records, i.groupPath())
			f.add("/Users/other", map[string]string{"UniqueID": fmt.Sprint(i.UID)})
		},
		"a missing group and a user without its shell": func(t *testing.T, f *fakeDirectory, i installIntent) {
			delete(f.records, i.groupPath())
			delete(f.records[i.userPath()], "UserShell")
		},
	} {
		d, f, store, i := installFully(t)
		damage(t, f, i)
		made, replaced := len(f.writes), store.replaces
		before := fmt.Sprint(f.records)
		if _, err := d.makeGateAccount(); !errors.Is(err, errAccountReplaced) {
			t.Errorf("%s: %v", name, err)
		}
		if len(f.writes) != made || store.replaces != replaced || fmt.Sprint(f.records) != before {
			t.Errorf("%s: wrote %v and replaced the intent %d times", name, f.writes[made:], store.replaces-replaced)
		}
		if saved, _, _ := d.intent(); saved != i {
			t.Errorf("%s: the intent changed: %+v", name, saved)
		}
	}
}

func TestAnIntentRecordHoldsOnlyKnownCreateStates(t *testing.T) {
	good := unitIntent(350)
	for _, state := range []string{"", createIssued, createCreated, createForeign} {
		i := good
		i.UserState, i.GroupState = state, state
		if !i.valid("_taskto-ci-unit") {
			t.Errorf("%q refused", state)
		}
	}
	for _, state := range []string{"done", "Creating", " "} {
		for _, set := range []func(*installIntent){func(i *installIntent) { i.UserState = state }, func(i *installIntent) { i.GroupState = state }} {
			i := good
			set(&i)
			if i.valid("_taskto-ci-unit") {
				t.Errorf("%q accepted", state)
			}
		}
	}
}
