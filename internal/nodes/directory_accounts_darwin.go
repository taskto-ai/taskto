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
)

var (
	errForeignAccount   = errors.New("an account or group with the gate's name exists that this install did not make, and it was left as it is")
	errNoFreeID         = errors.New("no id from 300 to 399 is free for the gate's account and group")
	errNotRoot          = errors.New("the accounts are changed by root only")
	errRecordIncomplete = errors.New("a directory record was not made as asked")
	errGateName         = errors.New("invalid gate account name")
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
	return len(i.InstallID) == 32 && isLowerHex(i.InstallID) && i.Account == account && validDirectoryName(i.Account) &&
		i.UID == i.GID && i.UID >= idRangeLow && i.UID <= idRangeHigh &&
		(i.Phase == phaseAccount || recorded) &&
		recorded == validGeneratedUID(i.UserGeneratedUID) && recorded == validGeneratedUID(i.GroupGeneratedUID)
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
		{"UniqueID", strconv.FormatUint(uint64(i.UID), 10)},
		{"PrimaryGroupID", strconv.FormatUint(uint64(i.GID), 10)},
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
		{"PrimaryGroupID", strconv.FormatUint(uint64(i.GID), 10)},
	}
}

func (d directoryAccounts) recordPath(name string) string { return filepath.Join(d.dir, name) }

func (d directoryAccounts) readRecord(path string, keys ...string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	for _, key := range keys {
		requested := dsclReadKey(key)
		out, err := d.run(".", "-read", path, requested)
		if err != nil {
			return nil, err
		}
		value, present, err := parseDsclValue(out, requested)
		if err != nil {
			return nil, err
		}
		if present {
			values[key] = value
		}
	}
	return values, nil
}

func (d directoryAccounts) recordExists(path string) (bool, error) {
	_, err := d.readRecord(path, "RecordName")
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

func (d directoryAccounts) takenIDs(recordType, attribute string) (map[uint32]bool, error) {
	out, err := d.run(".", "-list", recordType, attribute)
	if err != nil {
		return nil, err
	}
	taken := make(map[uint32]bool)
	for _, field := range strings.Fields(string(out)) {
		if id, e := strconv.ParseUint(field, 10, 32); e == nil {
			taken[uint32(id)] = true
		}
	}
	return taken, nil
}

func (d directoryAccounts) selectID() (uint32, error) {
	users, err := d.takenIDs("/Users", "UniqueID")
	if err != nil {
		return 0, err
	}
	groups, err := d.takenIDs("/Groups", "PrimaryGroupID")
	if err != nil {
		return 0, err
	}
	for id := uint32(idRangeHigh); id >= idRangeLow; id-- {
		if !users[id] && !groups[id] {
			return id, nil
		}
	}
	return 0, errNoFreeID
}

func (d directoryAccounts) ready() error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return errNotRoot
	}
	if !validDirectoryName(d.account) {
		return errGateName
	}
	return nil
}

func checkOwned(attrs []dsAttr, have map[string]string) error {
	if comment, ok := have[attrs[0].key]; ok {
		if comment != attrs[0].value {
			return errForeignAccount
		}
	} else if len(have) > 0 {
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

func (d directoryAccounts) inspect(path string, attrs []dsAttr) (map[string]string, bool, error) {
	have, err := d.readRecord(path, attrKeys(attrs)...)
	if errors.Is(err, errRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return have, true, checkOwned(attrs, have)
}

func (d directoryAccounts) ensure(path string, attrs []dsAttr) error {
	have, _, err := d.inspect(path, attrs)
	if err != nil {
		return err
	}
	changed := false
	for _, attr := range attrs {
		if _, ok := have[attr.key]; !ok {
			if err = d.setAttr(path, attr); err != nil {
				return err
			}
			changed = true
		}
	}
	if !changed {
		return nil
	}
	have, _, err = d.inspect(path, attrs)
	if err != nil {
		return err
	}
	if len(have) != len(attrs) {
		return errRecordIncomplete
	}
	return nil
}

func (d directoryAccounts) setAttr(path string, attr dsAttr) error {
	_, err := d.run(".", "-create", path, attr.key, attr.value)
	return err
}

func (d directoryAccounts) ensureGroup(i installIntent) error {
	return d.ensure(i.groupPath(), i.groupAttrs())
}

func (d directoryAccounts) ensureUser(i installIntent) error {
	return d.ensure(i.userPath(), i.userAttrs())
}

func (d directoryAccounts) intent() (installIntent, bool, error) {
	data, err := readRootFileAt(d.recordPath(installRecordName), installRecordLimit)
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
	if err = prepareInstallerMetadataDirectoriesAt(d.dir); err != nil {
		return installIntent{}, err
	}
	err = provisionRootFileAt(d.recordPath(installRecordName), data, func(existing []byte) error {
		if !bytes.Equal(existing, data) {
			return errors.New("an install record already exists")
		}
		return nil
	})
	return i, err
}

func (d directoryAccounts) record(i installIntent) (installIntent, error) {
	user, err := d.generatedUID(i.userPath())
	if err != nil {
		return i, err
	}
	group, err := d.generatedUID(i.groupPath())
	if err != nil {
		return i, err
	}
	if i.Phase == phaseRecorded {
		if user != i.UserGeneratedUID || group != i.GroupGeneratedUID {
			return i, errAccountReplaced
		}
		return i, nil
	}
	i.Phase, i.UserGeneratedUID, i.GroupGeneratedUID = phaseRecorded, user, group
	data, err := json.Marshal(i)
	if err != nil {
		return i, err
	}
	return i, replaceRecordFileAt(d.recordPath(installRecordName), data)
}

func (d directoryAccounts) makeGateAccount() (installIntent, error) {
	if err := d.ready(); err != nil {
		return installIntent{}, err
	}
	i, found, err := d.intent()
	if err == nil && !found {
		i, err = d.startIntent()
	}
	if err != nil {
		return installIntent{}, err
	}
	if _, _, err = d.inspect(i.groupPath(), i.groupAttrs()); err != nil {
		return installIntent{}, err
	}
	if _, _, err = d.inspect(i.userPath(), i.userAttrs()); err != nil {
		return installIntent{}, err
	}
	if err = d.ensureGroup(i); err != nil {
		return installIntent{}, err
	}
	if err = d.ensureUser(i); err != nil {
		return installIntent{}, err
	}
	return d.record(i)
}

func parseDirectoryID(s string) (uint32, bool) {
	id, err := strconv.ParseUint(s, 10, 32)
	return uint32(id), err == nil && strconv.FormatUint(id, 10) == s
}

func (d directoryAccounts) lookupPerson(login string) (directoryPerson, error) {
	if !validWitnessLogin(login) {
		return directoryPerson{}, errors.New("invalid person's account name")
	}
	values, err := d.readRecord("/Users/"+login, "UniqueID", "PrimaryGroupID", "NFSHomeDirectory", "GeneratedUID")
	if err != nil {
		return directoryPerson{}, fmt.Errorf("look up the person's account: %w", err)
	}
	uid, uidOK := parseDirectoryID(values["UniqueID"])
	gid, gidOK := parseDirectoryID(values["PrimaryGroupID"])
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
	_, present, err := d.inspect(path, attrs)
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

func (d directoryAccounts) uninstall() error {
	if err := d.ready(); err != nil {
		return err
	}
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
	userHere, err := d.removable(i.userPath(), i.userAttrs(), i.UserGeneratedUID)
	if err != nil {
		return err
	}
	groupHere, err := d.removable(i.groupPath(), i.groupAttrs(), i.GroupGeneratedUID)
	if err != nil {
		return err
	}
	if userHere {
		if err = d.remove(i.userPath()); err != nil {
			return err
		}
	}
	if groupHere {
		if err = d.remove(i.groupPath()); err != nil {
			return err
		}
	}
	if err = removeRecordFileAt(d.recordPath(filepath.Base(accountWitnessPath))); err != nil {
		return err
	}
	return removeRecordFileAt(d.recordPath(installRecordName))
}
