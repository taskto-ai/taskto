package nodes

import (
	"errors"
	"fmt"
	"testing"
)

var recordKinds = []string{"/Groups/", "/Users/"}

func createStateOf(i installIntent, kind string) string {
	if kind == "/Groups/" {
		return i.GroupState
	}
	return i.UserState
}

func createGUIDOf(i installIntent, kind string) string {
	if kind == "/Groups/" {
		return i.GroupGeneratedUID
	}
	return i.UserGeneratedUID
}

func createRefOf(i *installIntent, kind string) recordRef {
	if kind == "/Groups/" {
		return i.group()
	}
	return i.user()
}

func overwriteOurCreate(f *fakeDirectory, store *memRecordStore, path string, failSave, failRead bool) {
	f.beforeWrite = func(args []string) error {
		if args[2] != path || args[3] != attrGeneratedUID {
			return nil
		}
		if _, exists := f.records[path]; !exists {
			f.add(path, map[string]string{"GroupMembership": "alice"})
		}
		if failSave {
			target := store.replaces + 1
			store.failReplace = func(n int) bool { return n == target }
		}
		if failRead {
			f.failRead = func(p string) error {
				if p == path {
					return errors.New("directory services is not answering")
				}
				return nil
			}
		}
		return nil
	}
}

func TestARecordWhoseGeneratedUIDOurCreateOverwroteIsNeverClaimedByARetryOrAnUninstall(t *testing.T) {
	for _, kind := range recordKinds {
		for name, c := range map[string]struct{ failSave, failRead bool }{
			"the whole-record read failed": {failRead: true},
			"saving foreign failed":        {failSave: true},
		} {
			for _, uninstallFirst := range []bool{false, true} {
				label := fmt.Sprintf("%s %s uninstall first %v", name, kind, uninstallFirst)
				d, f, store := fakeAccounts(t)
				path := kind + d.account
				overwriteOurCreate(f, store, path, c.failSave, c.failRead)
				if _, err := d.makeGateAccount(); err == nil {
					t.Fatalf("%s: the install did not stop", label)
				}
				f.beforeWrite, f.failRead, store.failReplace = nil, nil, nil
				saved, _, err := d.intent()
				if err != nil || createStateOf(saved, kind) != createIssued {
					t.Fatalf("%s: the state is %q: %v", label, createStateOf(saved, kind), err)
				}
				made := len(f.writes)
				retries := []func() error{
					func() error { _, e := d.makeGateAccount(); return e },
					d.uninstall,
				}
				if uninstallFirst {
					retries[0], retries[1] = retries[1], retries[0]
				}
				for _, retry := range retries {
					if err = retry(); !errors.Is(err, errForeignAccount) {
						t.Errorf("%s: %v", label, err)
					}
				}
				if len(f.writes) != made {
					t.Errorf("%s: a retry wrote %v", label, f.writes[made:])
				}
				held := f.records[path]
				if held["GroupMembership"] != "alice" || held["GeneratedUID"] != createGUIDOf(saved, kind) {
					t.Errorf("%s: the record was changed: %v", label, held)
				}
				if after, _, _ := d.intent(); createStateOf(after, kind) != createForeign {
					t.Errorf("%s: the state is %q", label, createStateOf(after, kind))
				}
			}
		}
	}
}

func unsettledBare(t *testing.T, kind string) (directoryAccounts, *fakeDirectory, installIntent) {
	t.Helper()
	d, f, _ := fakeAccounts(t)
	i, err := d.startIntent()
	if err != nil {
		t.Fatal(err)
	}
	if kind == "/Users/" {
		createOwned(t, d, &i, i.group())
	}
	markCreating(t, d, &i, kind == "/Groups/", kind == "/Users/")
	f.add(kind+d.account, map[string]string{"GeneratedUID": createGUIDOf(i, kind)})
	return d, f, i
}

func TestAReadErrorWhileACreateIsUnsettledRefusesAndChangesNothing(t *testing.T) {
	for _, kind := range recordKinds {
		d, f, i := unsettledBare(t, kind)
		path := kind + d.account
		f.failRead = func(p string) error {
			if p == path {
				return errors.New("directory services is not answering")
			}
			return nil
		}
		made := len(f.writes)
		if _, err := d.makeGateAccount(); err == nil || errors.Is(err, errForeignAccount) {
			t.Errorf("%s install: %v", kind, err)
		}
		if err := d.uninstall(); err == nil || errors.Is(err, errForeignAccount) {
			t.Errorf("%s uninstall: %v", kind, err)
		}
		if len(f.writes) != made {
			t.Errorf("%s: wrote %v", kind, f.writes[made:])
		}
		if saved, _, _ := d.intent(); saved != i {
			t.Errorf("%s: the intent changed: %+v", kind, saved)
		}
	}
}

func TestACreateIsSavedAsCreatedBeforeAnyFurtherWriteToItAndBeforeItsDeletion(t *testing.T) {
	for _, kind := range recordKinds {
		d, f, _ := unsettledBare(t, kind)
		path := kind + d.account
		checked := 0
		f.beforeWrite = func(args []string) error {
			if args[2] == path {
				checked++
				if saved, _, _ := d.intent(); createStateOf(saved, kind) != createCreated {
					t.Errorf("%s: %s is written with the state %q saved", kind, args[1], createStateOf(saved, kind))
				}
			}
			return nil
		}
		if _, err := d.makeGateAccount(); err != nil || checked == 0 {
			t.Fatalf("%s install: %v after %d writes", kind, err, checked)
		}
		if err := d.uninstall(); err != nil || len(f.records) != 0 {
			t.Fatalf("%s uninstall: %v, left %v", kind, err, f.records)
		}
	}
	for _, kind := range recordKinds {
		d, f, _ := unsettledBare(t, kind)
		path := kind + d.account
		deleted := 0
		f.beforeWrite = func(args []string) error {
			if args[1] == "-delete" && args[2] == path {
				deleted++
				if saved, _, _ := d.intent(); createStateOf(saved, kind) != createCreated {
					t.Errorf("%s: deleted with the state %q saved", kind, createStateOf(saved, kind))
				}
			}
			return nil
		}
		if err := d.uninstall(); err != nil || deleted != 1 || len(f.records) != 0 {
			t.Fatalf("%s uninstall: %v, %d deletes, left %v", kind, err, deleted, f.records)
		}
	}
}

func TestEveryOtherWriteToANewRecordFollowsTheSavedCreatedState(t *testing.T) {
	d, f, _ := fakeAccounts(t)
	f.beforeWrite = func(args []string) error {
		if args[3] == attrGeneratedUID {
			return nil
		}
		saved, _, _ := d.intent()
		if args[2] == saved.userPath() && saved.UserState != createCreated {
			t.Errorf("%s is written with the user %q saved", args[3], saved.UserState)
		}
		if args[2] == saved.groupPath() && saved.GroupState != createCreated {
			t.Errorf("%s is written with the group %q saved", args[3], saved.GroupState)
		}
		return nil
	}
	if _, err := d.makeGateAccount(); err != nil {
		t.Fatal(err)
	}
}

func TestARecordWithOurGeneratedUIDIsNotOursWhileItsCreateIsUnsettled(t *testing.T) {
	for _, kind := range recordKinds {
		d, f, _, i := installFully(t)
		i.Phase = phaseAccount
		*createRefOf(&i, kind).state = createIssued
		made := len(f.writes)
		if _, err := d.claim(i, createRefOf(&i, kind), false); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s claim: %v", kind, err)
		}
		if err := d.removeOwned(i, createRefOf(&i, kind)); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s remove: %v", kind, err)
		}
		if err := d.verifyRecord(i, createRefOf(&i, kind)); !errors.Is(err, errForeignAccount) {
			t.Errorf("%s verify: %v", kind, err)
		}
		if len(f.writes) != made || f.records[kind+d.account] == nil {
			t.Errorf("%s: changed %v", kind, f.writes[made:])
		}
	}
}

func clashOnUser(t *testing.T) (directoryAccounts, *fakeDirectory, *memRecordStore, installIntent) {
	t.Helper()
	d, f, store := fakeAccounts(t)
	user := "/Users/" + d.account
	makeRecordBeforeOurCreate(f, user, map[string]string{"GroupMembership": "alice"})
	if _, err := d.makeGateAccount(); !errors.Is(err, errNameClash) {
		t.Fatalf("install: %v", err)
	}
	f.beforeWrite = nil
	saved, _, err := d.intent()
	if err != nil || saved.UserState != createForeign {
		t.Fatalf("intent %+v %v", saved, err)
	}
	return d, f, store, saved
}

func renameForeignUser(f *fakeDirectory, d directoryAccounts) (string, map[string]string) {
	user := "/Users/" + d.account
	moved := "/Users/somebody-else"
	f.records[moved] = f.records[user]
	delete(f.records, user)
	return moved, f.records[moved]
}

func TestAReinstallNeverReusesTheGeneratedUIDOfARenamedForeignRecord(t *testing.T) {
	d, f, _, saved := clashOnUser(t)
	moved, held := renameForeignUser(f, d)
	before := fmt.Sprint(held)
	made := len(f.writes)
	if _, err := d.makeGateAccount(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("install: %v", err)
	}
	if len(f.writes) != made || fmt.Sprint(f.records[moved]) != before || f.records["/Users/"+d.account] != nil {
		t.Errorf("an install wrote %v", f.writes[made:])
	}
	if after, _, _ := d.intent(); after != saved {
		t.Errorf("the intent changed: %+v", after)
	}
}

func TestAnUninstallAfterTheClashWasRenamedKeepsTheRecordAndAFreshInstallPicksANewGeneratedUID(t *testing.T) {
	d, f, _, saved := clashOnUser(t)
	moved, held := renameForeignUser(f, d)
	before := fmt.Sprint(held)
	made := len(f.writes)
	if err := d.uninstall(); err != nil {
		t.Fatal(err)
	}
	for _, w := range f.writes[made:] {
		if w[2] == moved {
			t.Errorf("the renamed record was written: %v", w)
		}
	}
	if fmt.Sprint(f.records[moved]) != before || len(f.records) != 1 {
		t.Errorf("records %v", f.records)
	}
	if _, found, err := d.intent(); found || err != nil {
		t.Fatalf("the intent is left: %v %v", found, err)
	}
	got, err := d.makeGateAccount()
	if err != nil {
		t.Fatal(err)
	}
	if got.UserGeneratedUID == saved.UserGeneratedUID || f.records["/Users/"+d.account]["GeneratedUID"] == saved.UserGeneratedUID {
		t.Error("the fresh install reused the foreign record's GeneratedUID")
	}
}

func TestAnUninstallThatStopsAfterTheClashWentClearsTheForeignRecordFromTheIntent(t *testing.T) {
	d, f, _, saved := clashOnUser(t)
	renameForeignUser(f, d)
	f.beforeWrite = func(args []string) error {
		if args[1] == "-delete" {
			return errors.New("stopped")
		}
		return nil
	}
	if err := d.uninstall(); err == nil {
		t.Fatal("the uninstall did not stop")
	}
	f.beforeWrite = nil
	cleared, found, err := d.intent()
	if err != nil || !found {
		t.Fatalf("intent %v %v", found, err)
	}
	if cleared.UserState != "" || cleared.UserGeneratedUID == saved.UserGeneratedUID || !validGeneratedUID(cleared.UserGeneratedUID) {
		t.Errorf("the foreign record is still in the intent: %+v", cleared)
	}
	if cleared.GroupGeneratedUID != saved.GroupGeneratedUID || cleared.GroupState != createCreated {
		t.Errorf("our own group changed: %+v", cleared)
	}
	got, err := d.makeGateAccount()
	if err != nil || got.UserGeneratedUID == saved.UserGeneratedUID {
		t.Fatalf("install: %+v %v", got, err)
	}
}

func TestAnUninstallRefusesWhileTheForeignRecordIsStillThereAndChangesNothing(t *testing.T) {
	d, f, _, saved := clashOnUser(t)
	made := len(f.writes)
	if err := d.uninstall(); !errors.Is(err, errForeignAccount) {
		t.Fatalf("uninstall: %v", err)
	}
	if len(f.writes) != made || f.records["/Groups/"+d.account] == nil {
		t.Errorf("wrote %v", f.writes[made:])
	}
	if after, _, _ := d.intent(); after != saved {
		t.Errorf("the intent changed: %+v", after)
	}
}

func TestARecordGoneBeforeItsDeleteLandedIsNoErrorOfTheRemoval(t *testing.T) {
	d, f, _, i := installFully(t)
	f.beforeWrite = func(args []string) error {
		if args[1] == "-delete" && args[2] == i.userPath() {
			delete(f.records, args[2])
			return errors.New("directory services command failed with status 185")
		}
		return nil
	}
	if err := d.uninstall(); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if len(f.records) != 0 {
		t.Errorf("left: %v", f.records)
	}
	if _, found, e := d.intent(); found || e != nil {
		t.Errorf("the intent is left: %v %v", found, e)
	}
}

func TestADeleteThatFailsAndLeavesTheRecordIsAnError(t *testing.T) {
	d, f, _, i := installFully(t)
	failure := errors.New("directory services command failed with status 1")
	f.beforeWrite = func(args []string) error {
		if args[1] == "-delete" && args[2] == i.userPath() {
			return failure
		}
		return nil
	}
	if err := d.remove(i.userPath()); !errors.Is(err, failure) {
		t.Fatalf("remove: %v", err)
	}
	f.beforeWrite = nil
	f.failRead = func(string) error { return errors.New("directory services is not answering") }
	if err := d.remove(i.groupPath()); err == nil {
		t.Fatal("a removal that cannot be checked reported success")
	}
}

func TestAnUnreadableAnswerAfterOurCreateKeepsTheRecordOursToSettle(t *testing.T) {
	for _, kind := range recordKinds {
		d, f, _ := fakeAccounts(t)
		path := kind + d.account
		f.beforeWrite = func(args []string) error {
			if args[2] == path && args[3] == attrGeneratedUID {
				f.failRead = func(p string) error {
					if p == path {
						return fmt.Errorf("%w: the answer was cut off", errDsclOutput)
					}
					return nil
				}
			}
			return nil
		}
		if _, err := d.makeGateAccount(); err == nil || errors.Is(err, errForeignAccount) {
			t.Fatalf("%s: the install ended with %v", kind, err)
		}
		f.beforeWrite, f.failRead = nil, nil
		if saved, _, _ := d.intent(); createStateOf(saved, kind) != createIssued {
			t.Fatalf("%s: an unreadable answer left the state %q", kind, createStateOf(saved, kind))
		}
		if _, err := d.makeGateAccount(); err != nil {
			t.Fatalf("%s: the retry after a readable answer: %v", kind, err)
		}
		if saved, _, _ := d.intent(); createStateOf(saved, kind) != createCreated {
			t.Errorf("%s: the state after the retry is %q", kind, createStateOf(saved, kind))
		}
	}
}

func TestARetryAfterTheClashWasRenamedNeverReusesItsGeneratedUID(t *testing.T) {
	for _, kind := range recordKinds {
		d, f, store := fakeAccounts(t)
		path := kind + d.account
		overwriteOurCreate(f, store, path, true, false)
		if _, err := d.makeGateAccount(); err == nil {
			t.Fatalf("%s: the install did not stop", kind)
		}
		f.beforeWrite, store.failReplace = nil, nil
		saved, _, err := d.intent()
		if err != nil || createStateOf(saved, kind) != createIssued {
			t.Fatalf("%s: the state is %q: %v", kind, createStateOf(saved, kind), err)
		}
		clash := f.records[path]
		delete(f.records, path)
		f.add(kind+"renamed-clash", clash)
		if _, err := d.makeGateAccount(); err != nil {
			t.Fatalf("%s: the retry: %v", kind, err)
		}
		ours := f.records[path]["GeneratedUID"]
		if ours == "" || ours == clash["GeneratedUID"] {
			t.Errorf("%s: our record has GeneratedUID %q, the renamed clash holds %q", kind, ours, clash["GeneratedUID"])
		}
	}
}
