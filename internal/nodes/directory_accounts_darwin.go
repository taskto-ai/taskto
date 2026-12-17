package nodes

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
)

var (
	errForeignAccount   = errors.New("an account or group with the gate's name exists that this install did not make, and it was left as it is")
	errNoFreeID         = errors.New("no id from 300 to 399 is free for the gate's account and group")
	errNotRoot          = errors.New("the accounts are changed by root only")
	errRecordIncomplete = errors.New("a directory record was not made as asked")
	errGateName         = errors.New("invalid gate account name")
	errIDTaken          = errors.New("an id chosen for the gate's account or group is held by another account or group: run taskto node uninstall, then install again")
	errInstallBusy      = errors.New("another install or uninstall of the gate account is running")
)

type installIntent struct {
	InstallID         string `json:"install_id"`
	Account           string `json:"account"`
	UID               uint32 `json:"uid"`
	GID               uint32 `json:"gid"`
	Phase             string `json:"phase"`
	UserGeneratedUID  string `json:"user_generated_uid,omitempty"`
	GroupGeneratedUID string `json:"group_generated_uid,omitempty"`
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
	dir     string
	account string
	store   recordStore
	isRoot  func() bool
}

type recordStore interface {
	read(name string, limit int) ([]byte, error)
	create(name string, data []byte) error
	replace(name string, data []byte) error
	remove(name string) error
	lock() (func(), error)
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

func (s rootRecordStore) lock() (func(), error) {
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
	recorded := i.Phase == phaseRecorded
	user, group := i.UserGeneratedUID != "", i.GroupGeneratedUID != ""
	uids := (!user || validGeneratedUID(i.UserGeneratedUID)) && (!group || validGeneratedUID(i.GroupGeneratedUID)) &&
		(!user || group) && (!recorded || user)
	return len(i.InstallID) == 32 && isLowerHex(i.InstallID) && i.Account == account && validDirectoryName(i.Account) &&
		i.UID == i.GID && i.UID >= idRangeLow && i.UID <= idRangeHigh &&
		(i.Phase == phaseAccount || recorded) && uids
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
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		found, err := d.readValues(path, key)
		if err != nil {
			return nil, err
		}
		switch len(found) {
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

func (d directoryAccounts) requireUID(path, recorded string) error {
	current, err := d.generatedUID(path)
	if errors.Is(err, errRecordNotFound) {
		return errAccountReplaced
	}
	if err != nil {
		return err
	}
	if current != recorded {
		return errAccountReplaced
	}
	return nil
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

func checkOwned(attrs []dsAttr, have map[string]string, uidRecorded bool) error {
	if comment, ok := have[attrs[0].key]; ok {
		if comment != attrs[0].value {
			return errForeignAccount
		}
	} else if !uidRecorded {
		return errForeignAccount
	}
	for _, attr := range attrs {
		if value, ok := have[attr.key]; ok && value != attr.value {
			return errForeignAccount
		}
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

func (d directoryAccounts) inspect(path string, attrs []dsAttr, uidRecorded bool) (map[string]string, bool, error) {
	have, err := d.readRecord(path, attrKeys(attrs)...)
	if errors.Is(err, errRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return have, true, checkOwned(attrs, have, uidRecorded)
}

func (d directoryAccounts) setAttr(path string, attr dsAttr) error {
	_, err := d.run(".", "-create", path, attr.key, attr.value)
	return err
}

func (d directoryAccounts) writeOwned(path string, attr dsAttr, recorded string) error {
	if err := d.requireUID(path, recorded); err != nil {
		return err
	}
	if err := d.setAttr(path, attr); err != nil {
		return err
	}
	return d.requireUID(path, recorded)
}

func (d directoryAccounts) verifyRecord(path string, attrs []dsAttr, recorded string) error {
	have, present, err := d.inspect(path, attrs, true)
	if err != nil {
		return err
	}
	if !present {
		return errAccountReplaced
	}
	if len(have) != len(attrs) {
		return errRecordIncomplete
	}
	return d.requireUID(path, recorded)
}

func (d directoryAccounts) ensureRecord(i *installIntent, path string, attrs []dsAttr, recorded *string) error {
	have, present, err := d.inspect(path, attrs, *recorded != "")
	if err != nil {
		return err
	}
	if !present {
		if *recorded != "" {
			return errAccountReplaced
		}
		if err = d.setAttr(path, attrs[0]); err != nil {
			return err
		}
		if have, _, err = d.inspect(path, attrs, false); err != nil {
			return err
		}
	}
	current, err := d.generatedUID(path)
	if err != nil {
		return err
	}
	switch {
	case *recorded == "":
		*recorded = current
		if err = d.saveIntent(*i); err != nil {
			return err
		}
	case current != *recorded:
		return errAccountReplaced
	}
	for _, attr := range attrs {
		if _, ok := have[attr.key]; ok {
			continue
		}
		if attr.key == attrUniqueID || attr.key == attrPrimaryGroupID {
			if err = d.requireIDFree(*i); err != nil {
				return err
			}
		}
		if err = d.writeOwned(path, attr, *recorded); err != nil {
			return err
		}
	}
	return d.verifyRecord(path, attrs, *recorded)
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

func (d directoryAccounts) startIntent() (installIntent, error) {
	for _, path := range []string{"/Users/" + d.account, "/Groups/" + d.account} {
		exists, err := d.recordExists(path)
		if err != nil {
			return installIntent{}, err
		}
		if exists {
			return installIntent{}, errForeignAccount
		}
	}
	id, err := d.selectID()
	if err != nil {
		return installIntent{}, err
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return installIntent{}, err
	}
	i := installIntent{InstallID: hex.EncodeToString(random[:]), Account: d.account, UID: id, GID: id, Phase: phaseAccount}
	data, err := json.Marshal(i)
	if err != nil {
		return installIntent{}, err
	}
	return i, d.records().create(installRecordName, data)
}

func (d directoryAccounts) checkRecorded(i installIntent) error {
	if i.GroupGeneratedUID != "" {
		if err := d.requireUID(i.groupPath(), i.GroupGeneratedUID); err != nil {
			return err
		}
	}
	if i.UserGeneratedUID != "" {
		return d.requireUID(i.userPath(), i.UserGeneratedUID)
	}
	return nil
}

func (d directoryAccounts) repickUnusedID(i installIntent) (installIntent, error) {
	if i.GroupGeneratedUID != "" || i.UserGeneratedUID != "" {
		return i, nil
	}
	for _, path := range []string{i.groupPath(), i.userPath()} {
		exists, err := d.recordExists(path)
		if err != nil || exists {
			return i, err
		}
	}
	if err := d.requireIDFree(i); !errors.Is(err, errIDTaken) {
		return i, err
	}
	id, err := d.selectID()
	if err != nil {
		return i, err
	}
	i.UID, i.GID = id, id
	return i, d.saveIntent(i)
}

func (d directoryAccounts) makeGateAccount() (installIntent, error) {
	if err := d.ready(); err != nil {
		return installIntent{}, err
	}
	i, found, err := d.intent()
	switch {
	case err != nil:
		return installIntent{}, err
	case !found:
		i, err = d.startIntent()
	default:
		if err = d.checkRecorded(i); err == nil {
			i, err = d.repickUnusedID(i)
		}
	}
	if err != nil {
		return installIntent{}, err
	}
	if _, _, err = d.inspect(i.groupPath(), i.groupAttrs(), i.GroupGeneratedUID != ""); err != nil {
		return installIntent{}, err
	}
	if _, _, err = d.inspect(i.userPath(), i.userAttrs(), i.UserGeneratedUID != ""); err != nil {
		return installIntent{}, err
	}
	if err = d.ensureRecord(&i, i.groupPath(), i.groupAttrs(), &i.GroupGeneratedUID); err != nil {
		return installIntent{}, err
	}
	if err = d.ensureRecord(&i, i.userPath(), i.userAttrs(), &i.UserGeneratedUID); err != nil {
		return installIntent{}, err
	}
	return d.finish(i)
}

func (d directoryAccounts) finish(i installIntent) (installIntent, error) {
	if err := d.requireIDFree(i); err != nil {
		return i, err
	}
	if err := d.verifyRecord(i.groupPath(), i.groupAttrs(), i.GroupGeneratedUID); err != nil {
		return i, err
	}
	if err := d.verifyRecord(i.userPath(), i.userAttrs(), i.UserGeneratedUID); err != nil {
		return i, err
	}
	if i.Phase == phaseRecorded {
		return i, nil
	}
	i.Phase = phaseRecorded
	return i, d.saveIntent(i)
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

func openPersonHome(home string, owner uint32) (int, error) {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	parts := strings.Split(strings.TrimPrefix(home, "/"), "/")
	for i, part := range parts {
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil || st.Uid != 0 || st.Mode&0022 != 0 {
			_ = unix.Close(fd)
			return -1, errors.New("untrusted ancestor of the person's home")
		}
		next, openErr := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if openErr != nil {
			return -1, fmt.Errorf("open the person's home: %w", openErr)
		}
		fd = next
		if i == len(parts)-1 {
			if err = unix.Fstat(fd, &st); err != nil || st.Uid != owner {
				_ = unix.Close(fd)
				return -1, errors.New("the person's home is not theirs")
			}
		}
	}
	return fd, nil
}

func (d directoryAccounts) recordAccounts(login string, i installIntent) (directoryPerson, error) {
	person, err := d.lookupPerson(login)
	if err != nil {
		return directoryPerson{}, err
	}
	if person.UID == i.UID || person.GID == i.GID {
		return directoryPerson{}, errors.New("the person's account has the gate's id")
	}
	fd, err := openPersonHome(person.Home, person.UID)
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

func (d directoryAccounts) install(login string) (installedAccounts, error) {
	if err := d.ready(); err != nil {
		return installedAccounts{}, err
	}
	unlock, err := d.records().lock()
	if err != nil {
		return installedAccounts{}, err
	}
	defer unlock()
	i, err := d.makeGateAccount()
	if err != nil {
		return installedAccounts{}, err
	}
	person, err := d.recordAccounts(login, i)
	if err != nil {
		return installedAccounts{}, err
	}
	return installedAccounts{GateUID: i.UID, GateGID: i.GID, Person: person}, nil
}

func (d directoryAccounts) removable(path string, attrs []dsAttr, recorded string) (bool, error) {
	_, present, err := d.inspect(path, attrs, recorded != "")
	if err != nil || !present {
		return false, err
	}
	current, err := d.generatedUID(path)
	if err != nil {
		return false, err
	}
	if recorded != "" && current != recorded {
		return false, errAccountReplaced
	}
	return true, nil
}

func (d directoryAccounts) remove(path string) error {
	if _, err := d.run(".", "-delete", path); err != nil && !errors.Is(err, errRecordNotFound) {
		return err
	}
	exists, err := d.recordExists(path)
	if err != nil {
		return err
	}
	if exists {
		return errors.New("the directory record is still there after its removal")
	}
	return nil
}

func (d directoryAccounts) removeOwned(path string, attrs []dsAttr, recorded string) error {
	here, err := d.removable(path, attrs, recorded)
	if err != nil || !here {
		return err
	}
	return d.remove(path)
}

func (d directoryAccounts) uninstall() error {
	if err := d.ready(); err != nil {
		return err
	}
	unlock, err := d.records().lock()
	if err != nil {
		return err
	}
	defer unlock()
	i, found, err := d.intent()
	if err != nil {
		return err
	}
	if !found {
		for _, path := range []string{"/Users/" + d.account, "/Groups/" + d.account} {
			exists, e := d.recordExists(path)
			if e != nil {
				return e
			}
			if exists {
				return errForeignAccount
			}
		}
		return nil
	}
	if _, err = d.removable(i.userPath(), i.userAttrs(), i.UserGeneratedUID); err != nil {
		return err
	}
	if _, err = d.removable(i.groupPath(), i.groupAttrs(), i.GroupGeneratedUID); err != nil {
		return err
	}
	if err = d.removeOwned(i.userPath(), i.userAttrs(), i.UserGeneratedUID); err != nil {
		return err
	}
	if err = d.removeOwned(i.groupPath(), i.groupAttrs(), i.GroupGeneratedUID); err != nil {
		return err
	}
	if err = d.records().remove(filepath.Base(accountWitnessPath)); err != nil {
		return err
	}
	return d.records().remove(installRecordName)
}
