package nodes

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	attrGeneratedUID = "GeneratedUID"
	attrRecordName   = "RecordName"
	attrRecordType   = "RecordType"
	attrMetaNode     = "AppleMetaNodeLocation"
	nativeDaemonKey  = dsclNativePrefix + "record_daemon_version"
	daemonVersionMax = 12
	metaNodeLocal    = "/Local/Default"
	recordTypeUsers  = "dsRecTypeStandard:Users"
	recordTypeGroups = "dsRecTypeStandard:Groups"
)

var bareCreateKeys = []string{
	dsclStandardPrefix + attrRecordName,
	dsclStandardPrefix + attrGeneratedUID,
	dsclStandardPrefix + attrRecordType,
	dsclStandardPrefix + attrMetaNode,
	nativeDaemonKey,
	dsclAccountPolicyKey,
}

var bareAccountPolicy = regexp.MustCompile(`^<\?xml version="1\.0" encoding="UTF-8"\?>\n` +
	`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1\.0//EN" "http://www\.apple\.com/DTDs/PropertyList-1\.0\.dtd">\n` +
	`<plist version="1\.0">\n<dict>\n\t<key>creationTime</key>\n\t<real>[0-9]{1,12}(\.[0-9]{1,12})?</real>\n</dict>\n</plist>\n$`)

type recordRef struct {
	path  string
	attrs []dsAttr
	uuid  *string
	state *string
}

func (i *installIntent) group() recordRef {
	return recordRef{path: i.groupPath(), attrs: i.groupAttrs(), uuid: &i.GroupGeneratedUID, state: &i.GroupState}
}

func (i *installIntent) user() recordRef {
	return recordRef{path: i.userPath(), attrs: i.userAttrs(), uuid: &i.UserGeneratedUID, state: &i.UserState}
}

func (r recordRef) recordType() string {
	if strings.HasPrefix(r.path, "/Users/") {
		return recordTypeUsers
	}
	return recordTypeGroups
}

type claimState int

const (
	stateAbsent claimState = iota
	stateOurs
	stateOrphan
)

type bareStatus int

const (
	bareAbsent bareStatus = iota
	bareNot
	bareYes
)

type claimed struct {
	state claimState
	uuid  string
	have  map[string]string
}

func newGeneratedUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := strings.ToUpper(hex.EncodeToString(b[:]))
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

func (d directoryAccounts) holdingLock(lock *stateLock) directoryAccounts {
	if d.holding != nil {
		d.run = d.holding(lock.file)
	}
	return d
}

func (d directoryAccounts) identity(r recordRef) (map[string]string, bool, error) {
	have, err := d.readRecord(r.path, append([]string{attrGeneratedUID}, attrKeys(r.attrs)...)...)
	if errors.Is(err, errRecordNotFound) {
		return nil, false, nil
	}
	return have, err == nil, err
}

func (d directoryAccounts) bareRecord(r recordRef) (string, bareStatus, error) {
	out, err := d.run("-plist", ".", "-read", r.path)
	if errors.Is(err, errRecordNotFound) {
		return "", bareAbsent, nil
	}
	if err != nil {
		return "", bareNot, err
	}
	record, err := parseDsclRecord(out, nil)
	if err != nil {
		return "", bareNot, err
	}
	for key := range record {
		if !slices.Contains(bareCreateKeys, key) {
			return "", bareNot, nil
		}
	}
	single := func(key string) (string, bool) {
		values := record[dsclStandardPrefix+key]
		if len(values) != 1 {
			return "", false
		}
		return values[0], true
	}
	name, named := single(attrRecordName)
	guid, hasGUID := single(attrGeneratedUID)
	if !named || name != filepath.Base(r.path) || !hasGUID || !validGeneratedUID(guid) {
		return "", bareNot, nil
	}
	if kind, ok := single(attrRecordType); len(record[dsclStandardPrefix+attrRecordType]) > 0 && (!ok || kind != r.recordType()) {
		return "", bareNot, nil
	}
	if node, ok := single(attrMetaNode); len(record[dsclStandardPrefix+attrMetaNode]) > 0 && (!ok || node != metaNodeLocal) {
		return "", bareNot, nil
	}
	if versions := record[nativeDaemonKey]; len(versions) > 0 && (len(versions) != 1 || !digitsOnly(versions[0])) {
		return "", bareNot, nil
	}
	if policy := record[dsclAccountPolicyKey]; len(policy) > 0 && (r.recordType() != recordTypeUsers || len(policy) != 1 || !bareAccountPolicy.MatchString(policy[0])) {
		return "", bareNot, nil
	}
	return guid, bareYes, nil
}

func digitsOnly(s string) bool {
	if s == "" || len(s) > daemonVersionMax {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (d directoryAccounts) claim(i installIntent, r recordRef, orphanOK bool) (claimed, error) {
	have, present, err := d.identity(r)
	if err != nil || !present {
		return claimed{}, err
	}
	guid := have[attrGeneratedUID]
	if !validGeneratedUID(guid) {
		return claimed{}, errDsclOutput
	}
	switch *r.state {
	case createForeign:
		return claimed{}, errForeignAccount
	case createCreated:
		if guid == *r.uuid {
			for _, attr := range r.attrs {
				if value, ok := have[attr.key]; ok && value != attr.value {
					return claimed{}, errForeignAccount
				}
			}
			return claimed{state: stateOurs, uuid: guid, have: have}, nil
		}
	case createIssued:
		if guid != *r.uuid && orphanOK && i.Phase != phaseRecorded {
			orphan, status, err := d.bareRecord(r)
			if err != nil {
				return claimed{}, err
			}
			if status == bareYes {
				return claimed{state: stateOrphan, uuid: orphan, have: map[string]string{}}, nil
			}
		}
	}
	if i.Phase == phaseRecorded {
		return claimed{}, errAccountReplaced
	}
	return claimed{}, errForeignAccount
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

func (d directoryAccounts) writeOwned(r recordRef, attr dsAttr) error {
	if err := d.requireUID(r.path, *r.uuid); err != nil {
		return err
	}
	if err := d.setAttr(r.path, attr); err != nil {
		return err
	}
	return d.requireUID(r.path, *r.uuid)
}

func (d directoryAccounts) verifyRecord(i installIntent, r recordRef) error {
	c, err := d.claim(i, r, false)
	if err != nil {
		return err
	}
	if c.state == stateAbsent {
		return errAccountReplaced
	}
	if len(c.have) != len(r.attrs)+1 {
		return errRecordIncomplete
	}
	return nil
}

func (d directoryAccounts) markForeign(i *installIntent, r recordRef) error {
	*r.state = createForeign
	if err := d.saveIntent(*i); err != nil {
		return err
	}
	return errNameClash
}

func (d directoryAccounts) settle(i *installIntent, r recordRef) error {
	if *r.state != createIssued {
		return nil
	}
	guid, status, err := d.bareRecord(r)
	if err != nil {
		return err
	}
	switch {
	case status == bareAbsent:
		fresh, err := newGeneratedUID()
		if err != nil {
			return err
		}
		*r.uuid = fresh
		return d.saveIntent(*i)
	case status == bareNot:
		*r.state = createForeign
		if err = d.saveIntent(*i); err != nil {
			return err
		}
		return errForeignAccount
	case guid != *r.uuid:
		return nil
	}
	*r.state = createCreated
	return d.saveIntent(*i)
}

func (d directoryAccounts) createRecord(i *installIntent, r recordRef) (claimed, error) {
	if i.Phase == phaseRecorded {
		return claimed{}, errAccountReplaced
	}
	if err := d.requireIDFree(*i); err != nil {
		return claimed{}, err
	}
	*r.state = createIssued
	if err := d.saveIntent(*i); err != nil {
		return claimed{}, err
	}
	if _, err := d.run(".", "-create", r.path, attrGeneratedUID, *r.uuid); err != nil {
		return claimed{}, err
	}
	guid, status, err := d.bareRecord(r)
	if err != nil {
		return claimed{}, err
	}
	if status == bareAbsent {
		return claimed{}, errAccountReplaced
	}
	if status != bareYes || guid != *r.uuid {
		return claimed{}, d.markForeign(i, r)
	}
	*r.state = createCreated
	if err = d.saveIntent(*i); err != nil {
		return claimed{}, err
	}
	return claimed{state: stateOurs, uuid: guid, have: map[string]string{attrGeneratedUID: guid}}, nil
}

func (d directoryAccounts) ensureRecord(i *installIntent, r recordRef, orphanOK bool) error {
	c, err := d.claim(*i, r, orphanOK)
	if err != nil {
		return err
	}
	switch c.state {
	case stateAbsent:
		if c, err = d.createRecord(i, r); err != nil {
			return err
		}
	case stateOrphan:
		*r.uuid, *r.state = c.uuid, createCreated
		if err = d.saveIntent(*i); err != nil {
			return err
		}
	}
	for _, attr := range r.attrs {
		if _, ok := c.have[attr.key]; ok {
			continue
		}
		if attr.key == attrUniqueID || attr.key == attrPrimaryGroupID {
			if err = d.requireIDFree(*i); err != nil {
				return err
			}
		}
		if err = d.writeOwned(r, attr); err != nil {
			return err
		}
	}
	return d.verifyRecord(*i, r)
}

func (d directoryAccounts) repickTakenID(i installIntent) (installIntent, error) {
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
	if i.UserGeneratedUID, err = newGeneratedUID(); err != nil {
		return installIntent{}, err
	}
	if i.GroupGeneratedUID, err = newGeneratedUID(); err != nil {
		return installIntent{}, err
	}
	data, err := json.Marshal(i)
	if err != nil {
		return installIntent{}, err
	}
	return i, d.records().create(installRecordName, data)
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
	if i.GroupState == createForeign || i.UserState == createForeign {
		return installIntent{}, errForeignKept
	}
	if err = d.settle(&i, i.group()); err != nil {
		return installIntent{}, err
	}
	if err = d.settle(&i, i.user()); err != nil {
		return installIntent{}, err
	}
	groupFirst, err := d.claim(i, i.group(), true)
	if err != nil {
		return installIntent{}, err
	}
	userFirst, err := d.claim(i, i.user(), groupFirst.state == stateOurs)
	if err != nil {
		return installIntent{}, err
	}
	if i.Phase == phaseRecorded && (groupFirst.state == stateAbsent || userFirst.state == stateAbsent) {
		return installIntent{}, errAccountReplaced
	}
	if groupFirst.state == stateAbsent && userFirst.state == stateAbsent {
		if i, err = d.repickTakenID(i); err != nil {
			return installIntent{}, err
		}
	}
	if err = d.ensureRecord(&i, i.group(), true); err != nil {
		return installIntent{}, err
	}
	if err = d.ensureRecord(&i, i.user(), groupFirst.state == stateOurs); err != nil {
		return installIntent{}, err
	}
	return d.finish(i)
}

func (d directoryAccounts) finish(i installIntent) (installIntent, error) {
	if err := d.verifyRecord(i, i.group()); err != nil {
		return i, err
	}
	if err := d.verifyRecord(i, i.user()); err != nil {
		return i, err
	}
	if err := d.requireIDFree(i); err != nil {
		return i, err
	}
	if i.Phase == phaseRecorded {
		return i, nil
	}
	i.Phase = phaseRecorded
	return i, d.saveIntent(i)
}

func (d directoryAccounts) install(login string) (installedAccounts, error) {
	if err := d.ready(); err != nil {
		return installedAccounts{}, err
	}
	lock, err := d.records().lock()
	if err != nil {
		return installedAccounts{}, err
	}
	defer lock.release()
	d = d.holdingLock(lock)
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

func (d directoryAccounts) removeOwned(i installIntent, r recordRef) error {
	c, err := d.claim(i, r, false)
	if err != nil || c.state == stateAbsent {
		return err
	}
	return d.remove(r.path)
}

func (d directoryAccounts) uninstall() error {
	if err := d.ready(); err != nil {
		return err
	}
	lock, err := d.records().lock()
	if err != nil {
		return err
	}
	defer lock.release()
	d = d.holdingLock(lock)
	i, found, err := d.intent()
	if err != nil {
		return err
	}
	if !found {
		return d.refuseUnrecordedNames()
	}
	if i, err = d.releaseForeign(i); err != nil {
		return err
	}
	if err = d.settle(&i, i.group()); err != nil {
		return err
	}
	if err = d.settle(&i, i.user()); err != nil {
		return err
	}
	group, err := d.claim(i, i.group(), true)
	if err != nil {
		return err
	}
	user, err := d.claim(i, i.user(), group.state == stateOurs)
	if err != nil {
		return err
	}
	if group.state == stateOrphan || user.state == stateOrphan {
		if group.state == stateOrphan {
			i.GroupGeneratedUID, i.GroupState = group.uuid, createCreated
		}
		if user.state == stateOrphan {
			i.UserGeneratedUID, i.UserState = user.uuid, createCreated
		}
		if err = d.saveIntent(i); err != nil {
			return err
		}
	}
	if d.beforeRemoval != nil {
		if err = d.beforeRemoval(i.UID); err != nil {
			return err
		}
	}
	if err = d.removeOwned(i, i.user()); err != nil {
		return err
	}
	if err = d.removeOwned(i, i.group()); err != nil {
		return err
	}
	if err = d.records().remove(filepath.Base(accountWitnessPath)); err != nil {
		return err
	}
	return d.records().remove(installRecordName)
}

func (d directoryAccounts) releaseForeign(i installIntent) (installIntent, error) {
	released := false
	for _, r := range []recordRef{i.group(), i.user()} {
		if *r.state != createForeign {
			continue
		}
		exists, err := d.recordExists(r.path)
		if err != nil {
			return i, err
		}
		if exists {
			return i, errForeignAccount
		}
	}
	for _, r := range []recordRef{i.group(), i.user()} {
		if *r.state != createForeign {
			continue
		}
		fresh, err := newGeneratedUID()
		if err != nil {
			return i, err
		}
		*r.uuid, *r.state = fresh, ""
		released = true
	}
	if !released {
		return i, nil
	}
	return i, d.saveIntent(i)
}

func (d directoryAccounts) refuseUnrecordedNames() error {
	for _, name := range []string{"/Users/" + d.account, "/Groups/" + d.account} {
		exists, err := d.recordExists(name)
		if err != nil {
			return err
		}
		if exists {
			return errForeignAccount
		}
	}
	return nil
}
