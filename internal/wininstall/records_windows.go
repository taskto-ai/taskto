package wininstall

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

type Intent struct {
	ID      string
	Name    string
	Phase   string
	GateSID string
}

type Accounts struct {
	Person  Person
	GateSID string
}

type Records struct {
	parent string
	dir    string
	policy winsec.Private
}

func Machine() (Records, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return Records{}, ErrState
	}
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return Records{}, ErrState
	}
	return machineAt(root, admins)
}

func machineAt(root string, admins *windows.SID) (Records, error) {
	parent := filepath.Join(root, "taskto")
	if err := winsec.CheckOwnedDir(parent, admins); err != nil && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return Records{}, ErrState
	}
	return Records{parent: parent, dir: filepath.Join(parent, "node"), policy: winsec.Private{Owner: admins}}, nil
}

func validSID(s string) bool {
	sid, err := windows.StringToSid(s)
	return err == nil && strings.HasPrefix(s, "S-1-5-21-") && sid.String() == s && sid.SubAuthorityCount() == 5
}

func (i Intent) valid() bool {
	if i.Name != GateName || len(i.ID) != 26 || strings.Trim(i.ID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return false
	}
	switch i.Phase {
	case "account":
		return i.GateSID == ""
	case "removing":
		return i.GateSID == "" || validSID(i.GateSID)
	case "recorded", "prepared", "done":
		return validSID(i.GateSID)
	}
	return false
}

func (a Accounts) valid() bool {
	w := a.Person.Profile
	_, err := hex.DecodeString(w.File)
	return validSID(a.Person.SID) && validSID(a.GateSID) && a.Person.SID != a.GateSID && err == nil && len(w.File) == 48 &&
		w.Creation != (windows.Filetime{}) && len(w.Path) > 3 && w.Path[1:3] == `:\` && filepath.Clean(w.Path) == w.Path
}

func (i Intent) Owns(a Account) bool {
	if !i.valid() || !validSID(a.SID) {
		return false
	}
	if i.Phase == "account" {
		return a.Comment == i.ID
	}
	return a.SID == i.GateSID
}

const (
	intentFile   = "install.json"
	accountsFile = "accounts.json"
	recordLimit  = 16 << 10
)

func (r Records) read(name string, value any) (bool, error) {
	f, err := r.policy.Open(r.dir, name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, ErrState
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, recordLimit+1))
	if err != nil || len(data) > recordLimit || json.Unmarshal(data, value) != nil {
		return false, ErrState
	}
	canonical, err := json.Marshal(value)
	if err != nil || !bytes.Equal(canonical, data) {
		return false, ErrState
	}
	return true, nil
}

func (r Records) Read() (Intent, Accounts, error) {
	var i Intent
	var a Accounts
	if r.parent != "" {
		err := winsec.CheckOwnedDir(r.parent, r.policy.Owner)
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return i, a, nil
		}
		if err != nil {
			return i, a, ErrState
		}
	}
	if err := r.policy.CheckDir(r.dir); err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return i, a, nil
		}
		return i, a, ErrState
	}
	present, err := r.read(intentFile, &i)
	if err != nil || (present && !i.valid()) {
		return Intent{}, Accounts{}, ErrState
	}
	exists, err := r.read(accountsFile, &a)
	if err != nil || (exists && (!a.valid() || a.GateSID != i.GateSID)) || (!exists && (i.Phase == "done" || i.Phase == "prepared")) {
		return Intent{}, Accounts{}, ErrState
	}
	return i, a, nil
}

func (r Records) save(name string, record any, replace bool) error {
	data, err := json.Marshal(record)
	if err != nil || len(data) > recordLimit {
		return ErrState
	}
	write := r.policy.WriteNew
	if replace {
		write = r.policy.Replace
	}
	if write(r.dir, name, data) != nil {
		return ErrState
	}
	return nil
}

func (r Records) Begin() (Intent, error) {
	if r.parent != "" {
		if err := winsec.EnsureInstallRoot(r.parent, r.policy.Owner); err != nil {
			return Intent{}, ErrState
		}
	}
	if err := r.policy.EnsureDir(r.dir); err != nil {
		return Intent{}, ErrState
	}
	i, _, err := r.Read()
	if err != nil {
		return Intent{}, err
	}
	if i.ID != "" {
		return Intent{}, ErrConflict
	}
	i = Intent{ID: rand.Text(), Name: GateName, Phase: "account"}
	if !i.valid() {
		return Intent{}, ErrState
	}
	return i, r.save(intentFile, i, false)
}

func (r Records) Record(account Account, person Person) error {
	i, existing, err := r.Read()
	if err != nil {
		return err
	}
	if i.Phase == "removing" || !i.Owns(account) {
		return ErrConflict
	}
	a := Accounts{person, account.SID}
	if !a.valid() || (existing.GateSID != "" && existing != a) {
		return ErrIdentity
	}
	if i.Phase == "account" {
		i.Phase, i.GateSID = "recorded", account.SID
		if err := r.save(intentFile, i, true); err != nil {
			return err
		}
	}
	if existing.GateSID == "" {
		return r.save(accountsFile, a, false)
	}
	return nil
}

func (r Records) Complete(account Account, person Person) error {
	i, a, err := r.Read()
	if err != nil {
		return err
	}
	if i.Phase != "prepared" || !i.Owns(account) || !a.valid() || a.Person != person {
		return ErrConflict
	}
	i.Phase = "done"
	return r.save(intentFile, i, true)
}
