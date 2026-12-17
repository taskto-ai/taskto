package nodes

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	idRangeLow         = 300
	idRangeHigh        = 399
	installRecordName  = "install.json"
	installRecordLimit = 2048
	phaseAccount       = "account"
	phaseRecorded      = "recorded"
	gateAccountPrefix  = "_taskto-"
	gateShell          = "/usr/bin/false"
	gateHome           = "/var/empty"
	gateRealName       = "taskto node"
	personHomeLimit    = 512
	stateLockName      = ".lock"
	attrUniqueID       = "UniqueID"
	attrPrimaryGroupID = "PrimaryGroupID"
	createIssued       = "creating"
	createCreated      = "created"
	createForeign      = "foreign"
)

var (
	errForeignAccount   = errors.New("an account or group with the gate's name exists that this install did not make, and it was left as it is")
	errNoFreeID         = errors.New("no id from 300 to 399 is free for the gate's account and group")
	errNotRoot          = errors.New("the accounts are changed by root only")
	errRecordIncomplete = errors.New("a directory record was not made as asked")
	errGateName         = errors.New("invalid gate account name")
	errIDTaken          = errors.New("an id chosen for the gate's account or group is held by another account or group: run taskto node uninstall, then install again")
	errInstallBusy      = errors.New("another install or uninstall of the gate account is running")
	errForeignKept      = fmt.Errorf("%w: the install record marks a record of this name as another tool's: run taskto node uninstall once that record is removed or renamed, then install again", errForeignAccount)
	errNameClash        = fmt.Errorf("%w: another tool made a record of this name while the install was making its own; resolve the name clash by removing or renaming that record, then run taskto node uninstall and install again", errForeignAccount)
)

type installIntent struct {
	InstallID         string `json:"install_id"`
	Account           string `json:"account"`
	UID               uint32 `json:"uid"`
	GID               uint32 `json:"gid"`
	Phase             string `json:"phase"`
	UserGeneratedUID  string `json:"user_generated_uid"`
	GroupGeneratedUID string `json:"group_generated_uid"`
	UserState         string `json:"user_state"`
	GroupState        string `json:"group_state"`
}

type dsAttr struct{ key, value string }

type directoryPerson struct {
	Login, Home, GeneratedUID string
	UID, GID                  uint32
}

type installedAccounts struct {
	GateUID, GateGID uint32
	Person           directoryPerson
}

type directoryAccounts struct {
	run     dsclFunc
	holding func(lock *os.File) dsclFunc
	dir     string
	account string
	store   recordStore
	isRoot  func() bool

	beforeRemoval func(uid uint32) error
}

type recordStore interface {
	read(name string, limit int) ([]byte, error)
	create(name string, data []byte) error
	replace(name string, data []byte) error
	remove(name string) error
	lock() (*stateLock, error)
}

type rootRecordStore struct{ dir string }

func (s rootRecordStore) path(name string) string { return filepath.Join(s.dir, name) }

func (s rootRecordStore) read(name string, limit int) ([]byte, error) {
	return readRootFileAt(s.path(name), limit)
}

func (s rootRecordStore) create(name string, data []byte) error {
	if err := prepareInstallerMetadataDirectoriesAt(s.dir); err != nil {
		return err
	}
	return provisionRootFileAt(s.path(name), data, func(existing []byte) error {
		if !bytes.Equal(existing, data) {
			return errors.New("an install record already exists")
		}
		return nil
	})
}

func (s rootRecordStore) replace(name string, data []byte) error {
	return replaceRecordFileAt(s.path(name), data)
}

func (s rootRecordStore) remove(name string) error { return removeRecordFileAt(s.path(name)) }

func (s rootRecordStore) lock() (*stateLock, error) {
	if err := prepareInstallerMetadataDirectoriesAt(s.dir); err != nil {
		return nil, err
	}
	return lockStateDirectory(s.dir)
}

func validDirectoryName(name string) bool {
	rest, ok := strings.CutPrefix(name, gateAccountPrefix)
	if !ok || rest == "" || len(name) > 64 {
		return false
	}
	for _, c := range rest {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func (i installIntent) valid(account string) bool {
	return len(i.InstallID) == 32 && isLowerHex(i.InstallID) && i.Account == account && validDirectoryName(i.Account) &&
		i.UID == i.GID && i.UID >= idRangeLow && i.UID <= idRangeHigh &&
		(i.Phase == phaseAccount || i.Phase == phaseRecorded) &&
		validGeneratedUID(i.UserGeneratedUID) && validGeneratedUID(i.GroupGeneratedUID) && i.UserGeneratedUID != i.GroupGeneratedUID &&
		validCreateState(i.UserState) && validCreateState(i.GroupState) &&
		(i.Phase != phaseRecorded || (i.UserState == createCreated && i.GroupState == createCreated))
}

func validCreateState(state string) bool {
	return state == "" || state == createIssued || state == createCreated || state == createForeign
}

func isLowerHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func (i installIntent) userPath() string  { return "/Users/" + i.Account }
func (i installIntent) groupPath() string { return "/Groups/" + i.Account }

func (i installIntent) userAttrs() []dsAttr {
	return []dsAttr{
		{"Comment", i.InstallID},
		{attrUniqueID, strconv.FormatUint(uint64(i.UID), 10)},
		{attrPrimaryGroupID, strconv.FormatUint(uint64(i.GID), 10)},
		{"UserShell", gateShell},
		{"NFSHomeDirectory", gateHome},
		{"RealName", gateRealName},
		{"IsHidden", "1"},
		{"Password", "*"},
	}
}

func (i installIntent) groupAttrs() []dsAttr {
	return []dsAttr{
		{"Comment", i.InstallID},
		{attrPrimaryGroupID, strconv.FormatUint(uint64(i.GID), 10)},
	}
}

func (d directoryAccounts) records() recordStore {
	if d.store != nil {
		return d.store
	}
	return rootRecordStore{dir: d.dir}
}

func (d directoryAccounts) recordPath(name string) string { return filepath.Join(d.dir, name) }

func (d directoryAccounts) readValues(path, key string) ([]string, error) {
	requested := dsclReadKey(key)
	out, err := d.run("-plist", ".", "-read", path, requested)
	if err != nil {
		return nil, err
	}
	return parseDsclValues(out, requested)
}

func (d directoryAccounts) readRecord(path string, keys ...string) (map[string]string, error) {
	args := []string{"-plist", ".", "-read", path}
	requested := make([]string, len(keys))
	for n, key := range keys {
		read := dsclReadKey(key)
		args = append(args, read)
		requested[n] = dsclPlistKey(read)
	}
	out, err := d.run(args...)
	if err != nil {
		return nil, err
	}
	record, err := parseDsclRecord(out, requested)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(keys))
	for n, key := range keys {
		switch found := record[requested[n]]; len(found) {
		case 0:
		case 1:
			values[key] = found[0]
		default:
			return nil, errDsclOutput
		}
	}
	return values, nil
}

func (d directoryAccounts) recordExists(path string) (bool, error) {
	_, err := d.readValues(path, "RecordName")
	if errors.Is(err, errRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (d directoryAccounts) generatedUID(path string) (string, error) {
	values, err := d.readRecord(path, "GeneratedUID")
	if err != nil {
		return "", err
	}
	if !validGeneratedUID(values["GeneratedUID"]) {
		return "", errDsclOutput
	}
	return values["GeneratedUID"], nil
}

func (d directoryAccounts) takenIDs(recordType, attribute, ours string) (map[uint32]bool, error) {
	out, err := d.run(".", "-list", recordType, attribute)
	if err != nil {
		return nil, err
	}
	taken := make(map[uint32]bool)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ids := make([]uint32, 0, len(fields)-1)
		for _, field := range fields[1:] {
			if id, e := strconv.ParseUint(field, 10, 32); e == nil {
				ids = append(ids, uint32(id))
			}
		}
		if ours != "" && fields[0] == ours && len(ids) == len(fields)-1 {
			continue
		}
		for _, id := range ids {
			taken[id] = true
		}
	}
	return taken, nil
}

func (d directoryAccounts) idsHeldByOthers(ours string) (map[uint32]bool, error) {
	users, err := d.takenIDs("/Users", attrUniqueID, ours)
	if err != nil {
		return nil, err
	}
	groups, err := d.takenIDs("/Groups", attrPrimaryGroupID, ours)
	if err != nil {
		return nil, err
	}
	for id := range groups {
		users[id] = true
	}
	return users, nil
}

func (d directoryAccounts) requireIDFree(i installIntent) error {
	held, err := d.idsHeldByOthers(i.Account)
	if err != nil {
		return err
	}
	if held[i.UID] {
		return errIDTaken
	}
	return nil
}

func (d directoryAccounts) selectID() (uint32, error) {
	held, err := d.idsHeldByOthers("")
	if err != nil {
		return 0, err
	}
	for id := uint32(idRangeHigh); id >= idRangeLow; id-- {
		if !held[id] {
			return id, nil
		}
	}
	return 0, errNoFreeID
}

func (d directoryAccounts) ready() error {
	root := d.isRoot
	if root == nil {
		root = func() bool { return unix.Getuid() == 0 && unix.Geteuid() == 0 }
	}
	if !root() {
		return errNotRoot
	}
	if !validDirectoryName(d.account) {
		return errGateName
	}
	return nil
}

func attrKeys(attrs []dsAttr) []string {
	keys := make([]string, len(attrs))
	for i, attr := range attrs {
		keys[i] = attr.key
	}
	return keys
}

func (d directoryAccounts) setAttr(path string, attr dsAttr) error {
	_, err := d.run(".", "-create", path, attr.key, attr.value)
	return err
}

func (d directoryAccounts) intent() (installIntent, bool, error) {
	data, err := d.records().read(installRecordName, installRecordLimit)
	if errors.Is(err, unix.ENOENT) {
		return installIntent{}, false, nil
	}
	if err != nil {
		return installIntent{}, false, err
	}
	var i installIntent
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&i) != nil || !i.valid(d.account) {
		return installIntent{}, false, errors.New("invalid install record")
	}
	if canonical, err := json.Marshal(i); err != nil || !bytes.Equal(canonical, data) {
		return installIntent{}, false, errors.New("invalid install record form")
	}
	return i, true, nil
}

func (d directoryAccounts) saveIntent(i installIntent) error {
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	return d.records().replace(installRecordName, data)
}

func parseDirectoryID(s string) (uint32, bool) {
	id, err := strconv.ParseUint(s, 10, 32)
	return uint32(id), err == nil && strconv.FormatUint(id, 10) == s
}

func (d directoryAccounts) lookupPerson(login string) (directoryPerson, error) {
	if !validWitnessLogin(login) {
		return directoryPerson{}, errors.New("invalid person's account name")
	}
	values, err := d.readRecord("/Users/"+login, attrUniqueID, attrPrimaryGroupID, "NFSHomeDirectory", "GeneratedUID")
	if err != nil {
		return directoryPerson{}, fmt.Errorf("look up the person's account: %w", err)
	}
	uid, uidOK := parseDirectoryID(values[attrUniqueID])
	gid, gidOK := parseDirectoryID(values[attrPrimaryGroupID])
	home := values["NFSHomeDirectory"]
	if !uidOK || !gidOK || uid == 0 || !validGeneratedUID(values["GeneratedUID"]) ||
		!filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" || len(home) > personHomeLimit {
		return directoryPerson{}, errDsclOutput
	}
	return directoryPerson{Login: login, Home: home, GeneratedUID: values["GeneratedUID"], UID: uid, GID: gid}, nil
}

func (d directoryAccounts) recordAccounts(login string, i installIntent) (directoryPerson, error) {
	person, err := d.lookupPerson(login)
	if err != nil {
		return directoryPerson{}, err
	}
	if person.UID == i.UID || person.GID == i.GID {
		return directoryPerson{}, errors.New("the person's account has the gate's id")
	}
	fd, err := openGateHome(person.Home, person.UID)
	if err != nil {
		return directoryPerson{}, err
	}
	defer func() { _ = unix.Close(fd) }()
	witness, err := captureAccountWitnessFD(login, fd)
	if err != nil {
		return directoryPerson{}, err
	}
	witness.NodeGeneratedUID, witness.GateGeneratedUID = person.GeneratedUID, i.UserGeneratedUID
	witness.NodeUID, witness.NodeHome = person.UID, person.Home
	return person, provisionAccountWitnessAt(d.recordPath(filepath.Base(accountWitnessPath)), witness)
}

func (d directoryAccounts) remove(path string) error {
	_, deleteErr := d.run(".", "-delete", path)
	exists, err := d.recordExists(path)
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if deleteErr != nil {
		return deleteErr
	}
	return errors.New("the directory record is still there after its removal")
}
