package nodes

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
)

type fakeDirectory struct {
	records map[string]map[string]string
	writes  [][]string
	serial  int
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

func (f *fakeDirectory) run(args ...string) ([]byte, error) {
	if len(args) < 3 || args[0] != "." {
		return nil, errors.New("unexpected command")
	}
	switch args[1] {
	case "-read":
		record, ok := f.records[args[2]]
		if !ok {
			return nil, errRecordNotFound
		}
		if len(args) != 4 {
			return nil, errors.New("unexpected read")
		}
		value, present := record[strings.TrimPrefix(args[3], dsclNativePrefix)]
		switch {
		case !present:
			return nil, nil
		case strings.Contains(value, " "):
			return []byte(args[3] + ":\n " + value + "\n"), nil
		}
		return []byte(args[3] + ": " + value + "\n"), nil
	case "-create":
		if len(args) != 5 {
			return nil, errors.New("unexpected create")
		}
		f.writes = append(f.writes, args)
		if _, ok := f.records[args[2]]; !ok {
			f.add(args[2], nil)
		}
		f.records[args[2]][args[3]] = args[4]
		return nil, nil
	case "-delete":
		f.writes = append(f.writes, args)
		if _, ok := f.records[args[2]]; !ok {
			return nil, errRecordNotFound
		}
		delete(f.records, args[2])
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

func fakeAccounts() (directoryAccounts, *fakeDirectory) {
	f := newFakeDirectory()
	return directoryAccounts{run: f.run, dir: "/unused", account: "_taskto-ci-unit"}, f
}

func unitIntent(id uint32) installIntent {
	return installIntent{InstallID: strings.Repeat("ab", 16), Account: "_taskto-ci-unit", UID: id, GID: id, Phase: phaseAccount}
}

func TestTheIDIsTheLastFreeNumberOfBothTheUsersAndTheGroups(t *testing.T) {
	d, f := fakeAccounts()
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
	d, f := fakeAccounts()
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
	d, f := fakeAccounts()
	i := unitIntent(350)
	if err := d.ensureGroup(i); err != nil {
		t.Fatal(err)
	}
	if err := d.ensureUser(i); err != nil {
		t.Fatal(err)
	}
	user := f.records["/Users/_taskto-ci-unit"]
	for k, v := range map[string]string{"Comment": i.InstallID, "UniqueID": "350", "PrimaryGroupID": "350", "UserShell": "/usr/bin/false", "NFSHomeDirectory": "/var/empty", "RealName": "taskto node", "IsHidden": "1", "Password": "*"} {
		if user[k] != v {
			t.Errorf("%s: %q", k, user[k])
		}
	}
	if group := f.records["/Groups/_taskto-ci-unit"]; group["PrimaryGroupID"] != "350" || group["Comment"] != i.InstallID {
		t.Errorf("group %v", group)
	}
	if first := f.writes[0]; first[2] != "/Groups/_taskto-ci-unit" || first[3] != "Comment" {
		t.Errorf("the first write is %v", first)
	}
	made := len(f.writes)
	if err := d.ensureGroup(i); err != nil {
		t.Fatal(err)
	}
	if err := d.ensureUser(i); err != nil || len(f.writes) != made {
		t.Fatalf("a repeat wrote %d more: %v", len(f.writes)-made, err)
	}
}

func TestARecordStoppedPartwayIsCompletedAndNothingElseIsChanged(t *testing.T) {
	d, f := fakeAccounts()
	i := unitIntent(350)
	f.add("/Users/_taskto-ci-unit", map[string]string{"Comment": i.InstallID, "UniqueID": "350"})
	if err := d.ensureUser(i); err != nil {
		t.Fatal(err)
	}
	if got := f.records["/Users/_taskto-ci-unit"]["Password"]; got != "*" {
		t.Fatalf("password %q", got)
	}
	f2 := newFakeDirectory()
	f2.add("/Groups/_taskto-ci-unit", nil)
	d2 := directoryAccounts{run: f2.run, account: "_taskto-ci-unit"}
	if err := d2.ensureGroup(i); err != nil || f2.records["/Groups/_taskto-ci-unit"]["PrimaryGroupID"] != "350" {
		t.Fatalf("an empty group record: %v", err)
	}
}

func TestAnAccountOfTheNameThatIsNotThisInstallsIsRefusedAndKept(t *testing.T) {
	i := unitIntent(350)
	for name, attrs := range map[string]map[string]string{
		"another comment":                 {"Comment": "other", "UniqueID": "350"},
		"no comment and another id":       {"UniqueID": "101"},
		"no comment and the same id":      {"UniqueID": "350"},
		"the comment and another id":      {"Comment": i.InstallID, "UniqueID": "351"},
		"the comment and another group":   {"Comment": i.InstallID, "UniqueID": "350", "PrimaryGroupID": "20"},
		"the comment and a login shell":   {"Comment": i.InstallID, "UserShell": "/bin/zsh"},
		"the comment and a visible entry": {"Comment": i.InstallID, "IsHidden": "0"},
	} {
		d, f := fakeAccounts()
		f.add("/Users/_taskto-ci-unit", attrs)
		before := fmt.Sprint(f.records["/Users/_taskto-ci-unit"])
		if err := d.ensureUser(i); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := d.removable(i.userPath(), i.userAttrs(), ""); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s: removal %v", name, err)
		}
		if len(f.writes) != 0 || fmt.Sprint(f.records["/Users/_taskto-ci-unit"]) != before {
			t.Errorf("%s: changed %v", name, f.writes)
		}
	}
	d, f := fakeAccounts()
	f.add("/Groups/_taskto-ci-unit", map[string]string{"PrimaryGroupID": "350"})
	if err := d.ensureGroup(i); !errors.Is(err, errForeignAccount) || len(f.writes) != 0 {
		t.Fatalf("a group with the id and no comment: %v", err)
	}
}

func TestARemovalRefusesAnAccountWhoseGeneratedUIDDiffers(t *testing.T) {
	d, f := fakeAccounts()
	i := unitIntent(350)
	if err := d.ensureUser(i); err != nil {
		t.Fatal(err)
	}
	made, err := d.generatedUID(i.userPath())
	if err != nil {
		t.Fatal(err)
	}
	if here, err := d.removable(i.userPath(), i.userAttrs(), made); err != nil || !here {
		t.Fatalf("its own: %v %v", here, err)
	}
	if here, err := d.removable(i.userPath(), i.userAttrs(), ""); err != nil || !here {
		t.Fatalf("adopted: %v %v", here, err)
	}
	other := "00000000-0000-0000-0000-999999999999"
	if here, err := d.removable(i.userPath(), i.userAttrs(), other); !errors.Is(err, errAccountReplaced) || here {
		t.Fatalf("replaced: %v %v", here, err)
	}
	if _, ok := f.records[i.userPath()]; !ok || len(f.writes) != len(i.userAttrs()) {
		t.Fatal("the account was touched")
	}
	if here, err := d.removable("/Users/_taskto-ci-gone", i.userAttrs(), made); err != nil || here {
		t.Fatalf("absent: %v %v", here, err)
	}
	if err = d.remove(i.userPath()); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.records[i.userPath()]; ok {
		t.Fatal("still there")
	}
	if err = d.remove(i.userPath()); err != nil {
		t.Fatalf("a repeat: %v", err)
	}
}

func TestThePersonIsLookedUpAndHostileRecordsAreRefused(t *testing.T) {
	d, f := fakeAccounts()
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
	if !good.valid("_taskto-ci-unit") || !recorded.valid("_taskto-ci-unit") {
		t.Fatal("a good record was refused")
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
		"the account phase with uids": mutate(func(i *installIntent) { i.UserGeneratedUID, i.GroupGeneratedUID = uuid, uuid }),
		"recorded without uids":       mutate(func(i *installIntent) { i.Phase = phaseRecorded }),
		"recorded with one uid":       mutate(func(i *installIntent) { i.Phase, i.UserGeneratedUID = phaseRecorded, uuid }),
	} {
		if i.valid("_taskto-ci-unit") {
			t.Errorf("%s accepted", name)
		}
	}
}
