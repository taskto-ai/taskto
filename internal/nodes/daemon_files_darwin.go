package nodes

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	daemonLabel        = "ai.taskto.node"
	sessionLabelSuffix = ".session"
	daemonRecordName   = "daemon.json"
	daemonRecordLimit  = 4096
	daemonLockName     = ".daemon.lock"
	phaseFiles         = "files"
	phaseLoaded        = "loaded"
	logFileMode        = 0600
	programMode        = 0755
	plistMode          = 0644
	newsyslogFlags     = "CJN"
	newsyslogCount     = 5
	newsyslogKiB       = 1000
	stageNamePrefix    = ".stage-"
	madeCreating       = "creating"
	madeExpected       = "expected"
	madeMade           = "made"
	digestLimit        = 1 << 30
)

var ensureInstallDirectory = ensureRootDirectory

var (
	errAlreadyInstalled = errors.New("the protected node is already installed: run taskto node update to change its program, or taskto node uninstall first")
	errUnrecorded       = errors.New("a file, a state directory or a loaded job of the node exists that no install record describes, and it was left as it is: run taskto node uninstall, or remove it by hand when nothing else uses it")
	errNotInstalled     = errors.New("the protected node is not installed")
	errServiceChanged   = errors.New("an installed file differs from what the install wrote, and it was left as it is")
	errStateHasUID      = errors.New("a file of the gate's account is still in its state directory")
	errNodeDirLeft      = errors.New("the node's directory is still there, because it holds files the install did not make: remove them by hand when nothing else uses them, then run taskto node uninstall again")
)

type daemonPaths struct {
	label        string
	account      string
	nodeDir      string
	copyDir      string
	program      string
	state        string
	control      string
	gateRuntime  string
	daemonPlist  string
	sessionPlist string
	log          string
	newsyslog    string
}

func (p daemonPaths) sessionLabel() string { return p.label + sessionLabelSuffix }

func productionDaemonPaths() daemonPaths {
	return daemonPaths{
		label:        daemonLabel,
		account:      witnessGateAccount,
		nodeDir:      filepath.Dir(supervisorMetadataPath),
		copyDir:      nodeCopyDir,
		program:      nodeExecutable,
		state:        GateStatePath,
		control:      pairControlDir,
		gateRuntime:  gateLinkDir,
		daemonPlist:  "/Library/LaunchDaemons/" + daemonLabel + ".plist",
		sessionPlist: filepath.Join(filepath.Dir(supervisorMetadataPath), daemonLabel+sessionLabelSuffix+".plist"),
		log:          "/Library/Logs/taskto-node.log",
		newsyslog:    "/etc/newsyslog.d/" + daemonLabel + ".conf",
	}
}

func (p daemonPaths) metadata() string {
	return filepath.Join(p.nodeDir, filepath.Base(supervisorMetadataPath))
}

func (p daemonPaths) records() rootRecordStore { return rootRecordStore{dir: p.nodeDir} }

type daemonRecord struct {
	InstallID       string `json:"install_id"`
	Phase           string `json:"phase"`
	Label           string `json:"label"`
	Person          string `json:"person"`
	PersonUID       uint32 `json:"person_uid"`
	Version         string `json:"version"`
	CDHash          string `json:"cdhash"`
	Updating        string `json:"updating"`
	Program         string `json:"program"`
	UpdatingProgram string `json:"updating_program"`
	DaemonPlist     string `json:"daemon_plist"`
	SessionPlist    string `json:"session_plist"`
	NewsyslogFile   string `json:"newsyslog"`
	Log             string `json:"log"`
	Control         string `json:"control"`
	GateRuntime     string `json:"gate_runtime"`
	StateDir        string `json:"state_dir"`
	Metadata        string `json:"metadata"`
	PriorServices   string `json:"prior_services,omitempty"`
}

func isHexDigest(s string, size int) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == size && s == strings.ToLower(s)
}

func (r daemonRecord) valid(label string) bool {
	optional := func(s string, size int) bool { return s == "" || isHexDigest(s, size) }
	madeOf := func(s string, pending string) bool { return s == "" || s == pending || s == madeMade }
	return isHexDigest(r.InstallID, 32) && (r.Phase == phaseFiles || r.Phase == phaseLoaded) && r.Label == label &&
		validWitnessLogin(r.Person) && r.PersonUID != 0 && len(r.Version) <= 64 && optional(r.CDHash, 40) && optional(r.Updating, 40) &&
		optional(r.Program, 64) && optional(r.UpdatingProgram, 64) &&
		optional(r.DaemonPlist, 64) && optional(r.SessionPlist, 64) && optional(r.NewsyslogFile, 64) &&
		madeOf(r.Log, madeCreating) && madeOf(r.Control, madeExpected) && madeOf(r.GateRuntime, madeExpected) && madeOf(r.StateDir, madeCreating) && madeOf(r.Metadata, madeCreating) &&
		validPriorServices(r.PriorServices)
}

func validPriorServices(prior string) bool {
	if prior == "" {
		return true
	}
	digests := strings.Split(prior, ",")
	if len(digests) != 3 {
		return false
	}
	for _, digest := range digests {
		if digest != "" && !isHexDigest(digest, 64) {
			return false
		}
	}
	return true
}

func (r daemonRecord) priorServices() []string {
	if r.PriorServices == "" {
		return []string{"", "", ""}
	}
	return strings.Split(r.PriorServices, ",")
}

func (r daemonRecord) servicesAs(fresh daemonRecord) bool {
	return r.DaemonPlist == fresh.DaemonPlist && r.SessionPlist == fresh.SessionPlist && r.NewsyslogFile == fresh.NewsyslogFile
}

func (p daemonPaths) loadRecord() (daemonRecord, bool, error) {
	data, err := p.records().read(daemonRecordName, daemonRecordLimit)
	if errors.Is(err, unix.ENOENT) {
		return daemonRecord{}, false, nil
	}
	if err != nil {
		return daemonRecord{}, false, err
	}
	var r daemonRecord
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || !r.valid(p.label) {
		return daemonRecord{}, false, errors.New("invalid install record of the daemon")
	}
	if canonical, err := json.Marshal(r); err != nil || !bytes.Equal(canonical, data) {
		return daemonRecord{}, false, errors.New("invalid install record form of the daemon")
	}
	return r, true, nil
}

func (p daemonPaths) saveRecord(r daemonRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err = p.records().read(daemonRecordName, daemonRecordLimit); errors.Is(err, unix.ENOENT) {
		return p.records().create(daemonRecordName, data)
	} else if err != nil {
		return err
	}
	return p.records().replace(daemonRecordName, data)
}

func newDaemonRecord(label string, person directoryPerson) (daemonRecord, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return daemonRecord{}, err
	}
	return daemonRecord{InstallID: hex.EncodeToString(random[:]), Phase: phaseFiles, Label: label, Person: person.Login, PersonUID: person.UID}, nil
}

func (p daemonPaths) lock(create bool) (func(), error) {
	if create {
		if err := prepareInstallerMetadataDirectoriesAt(p.nodeDir); err != nil {
			return nil, err
		}
	}
	fd, err := openRecordDirectory(p.nodeDir)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), "node records")
	defer func() { _ = dir.Close() }()
	return lockNamed(dir, daemonLockName, errInstallBusy)
}

func xmlText(text string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(text))
	return escaped.String()
}

const daemonPlistTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>@LABEL@</string>
	<key>ProgramArguments</key>
	<array>
		<string>@PROGRAM@</string>
		<string>node</string>
		<string>supervise</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>UserName</key>
	<string>root</string>
	<key>WorkingDirectory</key>
	<string>/var/empty</string>
	<key>Umask</key>
	<integer>63</integer>
	<key>AbandonProcessGroup</key>
	<false/>
	<key>StandardOutPath</key>
	<string>@LOG@</string>
	<key>StandardErrorPath</key>
	<string>@LOG@</string>
</dict>
</plist>
`

const sessionPlistTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>@LABEL@</string>
	<key>ProgramArguments</key>
	<array>
		<string>@PROGRAM@</string>
		<string>node</string>
		<string>run</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>GOCOVERDIR</key>
		<string></string>
		<key>GODEBUG</key>
		<string></string>
		<key>GOGC</key>
		<string></string>
		<key>GOMAXPROCS</key>
		<string></string>
		<key>GOMEMLIMIT</key>
		<string></string>
		<key>GOTRACEBACK</key>
		<string></string>
		<key>PATH</key>
		<string>@PATH@</string>
	</dict>
</dict>
</plist>
`

func (p daemonPaths) daemonPlistBytes() []byte {
	return []byte(strings.NewReplacer("@LABEL@", xmlText(p.label), "@PROGRAM@", xmlText(p.program), "@LOG@", xmlText(p.log)).Replace(daemonPlistTemplate))
}

func (p daemonPaths) sessionPlistBytes() []byte {
	return []byte(strings.NewReplacer("@LABEL@", xmlText(p.sessionLabel()), "@PROGRAM@", xmlText(p.program), "@PATH@", xmlText(nodeSessionPath)).Replace(sessionPlistTemplate))
}

func (p daemonPaths) newsyslogBytes() []byte {
	return fmt.Appendf(nil, "%s\t\t\t%o\t%d\t%d\t*\t%s\n", p.log, logFileMode, newsyslogCount, newsyslogKiB, newsyslogFlags)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (p daemonPaths) serviceFiles() []serviceFile {
	return []serviceFile{
		{p.daemonPlist, plistMode, p.daemonPlistBytes()},
		{p.sessionPlist, plistMode, p.sessionPlistBytes()},
		{p.newsyslog, plistMode, p.newsyslogBytes()},
	}
}

type serviceFile struct {
	path string
	mode uint32
	data []byte
}

func (p daemonPaths) recordServices(r daemonRecord) daemonRecord {
	files := p.serviceFiles()
	r.DaemonPlist, r.SessionPlist, r.NewsyslogFile = sha256Hex(files[0].data), sha256Hex(files[1].data), sha256Hex(files[2].data)
	return r
}

func installNewRootFile(dir, name string, mode uint32, src io.Reader) error {
	return installRootFileWith(dir, name, mode, src, false)
}

func (p daemonPaths) writeServices(r daemonRecord) error {
	recorded := []string{r.DaemonPlist, r.SessionPlist, r.NewsyslogFile}
	prior := r.priorServices()
	for i, file := range p.serviceFiles() {
		if err := ensureInstallDirectory(filepath.Dir(file.path)); err != nil {
			return err
		}
		if err := publishServiceFile(file, recorded[i], prior[i]); err != nil {
			return err
		}
	}
	return nil
}

func publishServiceFile(file serviceFile, recorded, prior string) error {
	dir, name := filepath.Dir(file.path), filepath.Base(file.path)
	have, found, err := fileDigest(dir, name)
	if err != nil {
		return err
	}
	install := installNewRootFile
	if found {
		if (recorded == "" || have != recorded) && (prior == "" || have != prior) {
			return errUnrecorded
		}
		install = installRootFile
	}
	if err = install(dir, name, file.mode, bytes.NewReader(file.data)); errors.Is(err, unix.EEXIST) {
		return errUnrecorded
	}
	return err
}

func (p daemonPaths) rotatedLogName(n int) string {
	return fmt.Sprintf("%s.%d.bz2", filepath.Base(p.log), n)
}

func (p daemonPaths) anyRotatedLog() bool {
	for n := range newsyslogCount {
		if pathPresent(filepath.Join(filepath.Dir(p.log), p.rotatedLogName(n))) {
			return true
		}
	}
	return false
}

func (p daemonPaths) createLog(claim bool) error {
	if p.anyRotatedLog() {
		return errUnrecorded
	}
	flags := unix.O_WRONLY | unix.O_APPEND | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	fd, err := unix.Open(p.log, flags|unix.O_CREAT|unix.O_EXCL, logFileMode)
	if errors.Is(err, unix.EEXIST) {
		if !claim {
			return errUnrecorded
		}
		fd, err = unix.Open(p.log, flags, 0)
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != installOwnerUID {
		return errUntrustedInstallPath
	}
	if err = unix.Fchown(fd, int(installOwnerUID), int(installOwnerGID)); err != nil {
		return err
	}
	return unix.Fchmod(fd, logFileMode)
}

func presentOnDisk(path string) bool { return path != "" && pathPresent(path) }

func (p daemonPaths) removeControl(r daemonRecord) error {
	if r.Control == "" || p.control == "" {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonicalInstallPath(p.control), &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != installOwnerUID {
		return errUntrustedInstallPath
	}
	return removeTree(p.control)
}

func (p daemonPaths) removeGateRuntime(r daemonRecord) error {
	if r.GateRuntime == "" || p.gateRuntime == "" {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonicalInstallPath(p.gateRuntime), &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || !stateOwner(st.Uid) {
		return errUntrustedInstallPath
	}
	return removeTree(p.gateRuntime)
}

func fileDigest(dir, name string) (string, bool, error) {
	dirFD, err := openRootDirectory(dir)
	if errors.Is(err, unix.ENOENT) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer func() { _ = unix.Close(dirFD) }()
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1 {
		return "", false, errServiceChanged
	}
	sum := sha256.New()
	size, err := io.Copy(sum, io.LimitReader(file, digestLimit+1))
	if err != nil {
		return "", false, err
	}
	if size > digestLimit {
		return "", false, errServiceChanged
	}
	return hex.EncodeToString(sum.Sum(nil)), true, nil
}

func removeRecordedFile(path, want string) error {
	have, found, err := fileDigest(filepath.Dir(path), filepath.Base(path))
	if err != nil || !found {
		return err
	}
	if want == "" || have != want {
		return errServiceChanged
	}
	_, err = removeRootFile(filepath.Dir(path), filepath.Base(path))
	return err
}

func (p daemonPaths) removeServices(r daemonRecord) error {
	conf, wrote, err := fileDigest(filepath.Dir(p.newsyslog), filepath.Base(p.newsyslog))
	if err != nil {
		return err
	}
	if wrote && (r.NewsyslogFile == "" || conf != r.NewsyslogFile) {
		return errServiceChanged
	}
	for _, file := range []struct{ path, hash string }{
		{p.daemonPlist, r.DaemonPlist},
		{p.sessionPlist, r.SessionPlist},
	} {
		if err = removeRecordedFile(file.path, file.hash); err != nil {
			return err
		}
	}
	if r.Log != "" {
		if err = p.removeLog(r.Log == madeMade && wrote); err != nil {
			return err
		}
	}
	return removeRecordedFile(p.newsyslog, r.NewsyslogFile)
}

func (p daemonPaths) removeRotatedLogs() error {
	for n := range newsyslogCount {
		name := p.rotatedLogName(n)
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(filepath.Dir(p.log), name), &st); errors.Is(err, unix.ENOENT) {
			continue
		} else if err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1 {
			return errServiceChanged
		}
		if _, err := removeRootFile(filepath.Dir(p.log), name); err != nil {
			return err
		}
	}
	return nil
}

func (p daemonPaths) removeLog(rotations bool) error {
	var st unix.Stat_t
	switch err := unix.Lstat(p.log, &st); {
	case errors.Is(err, unix.ENOENT):
	case err != nil:
		return err
	case st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1:
		return errServiceChanged
	default:
		if _, err = removeRootFile(filepath.Dir(p.log), filepath.Base(p.log)); err != nil {
			return err
		}
	}
	if !rotations {
		return nil
	}
	return p.removeRotatedLogs()
}

func (p daemonPaths) anythingUnrecorded() bool {
	for _, path := range []string{p.daemonPlist, p.sessionPlist, p.newsyslog, p.program, p.state, p.log, p.control, p.gateRuntime, p.metadata()} {
		if presentOnDisk(path) {
			return true
		}
	}
	return false
}

func pathPresent(path string) bool {
	var st unix.Stat_t
	return unix.Lstat(canonicalInstallPath(path), &st) == nil
}

func noFilesOfUID(path string, uid uint32) error {
	parent, err := openDirectoryNoLinks(filepath.Dir(path))
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(parent) }()
	return walkNoFilesOfUID(parent, filepath.Base(path), uid)
}

func walkNoFilesOfUID(parent int, name string, uid uint32) error {
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if st.Uid == uid {
		return errStateHasUID
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	defer func() { _ = dir.Close() }()
	children, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err = walkNoFilesOfUID(fd, child, uid); err != nil {
			return err
		}
	}
	return nil
}

func stateOwner(uid uint32) bool {
	return uid == installOwnerUID || (uid >= idRangeLow && uid <= idRangeHigh)
}

func (p daemonPaths) removeState(r daemonRecord) error {
	if r.StateDir == "" {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonicalInstallPath(p.state), &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || !stateOwner(st.Uid) {
		return errUntrustedInstallPath
	}
	return removeTree(p.state)
}

func (p daemonPaths) removeMetadata(r daemonRecord) error {
	if r.Metadata == "" {
		return nil
	}
	var st unix.Stat_t
	if err := unix.Lstat(canonicalInstallPath(p.metadata()), &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1 {
		return errUntrustedInstallPath
	}
	_, err := removeRootFile(p.nodeDir, filepath.Base(p.metadata()))
	return err
}

func (p daemonPaths) stagingDirectories() []string {
	return []string{p.nodeDir, filepath.Dir(p.daemonPlist), filepath.Dir(p.sessionPlist), filepath.Dir(p.newsyslog)}
}

func (p daemonPaths) finalRecords() []string {
	return []string{p.metadata(), filepath.Join(p.nodeDir, daemonRecordName), p.daemonPlist, p.sessionPlist, p.newsyslog}
}

func (p daemonPaths) removeStaging() error {
	var failures []error
	for _, dir := range p.stagingDirectories() {
		failures = append(failures, removeStagingEntries(dir, p.finalRecords()))
	}
	return errors.Join(failures...)
}

func stagingLinksAreOurs(dirFD int, dir string, staged *unix.Stat_t, finals []string) bool {
	return staged.Nlink == 1 || (staged.Nlink == 2 && sharesInodeWithFinal(dirFD, dir, staged, finals))
}

func sharesInodeWithFinal(dirFD int, dir string, staged *unix.Stat_t, finals []string) bool {
	for _, final := range finals {
		var st unix.Stat_t
		if filepath.Dir(final) != dir || unix.Fstatat(dirFD, filepath.Base(final), &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
			continue
		}
		if st.Mode&unix.S_IFMT == unix.S_IFREG && st.Uid == installOwnerUID && st.Dev == staged.Dev && st.Ino == staged.Ino {
			return true
		}
	}
	return false
}

func removeStagingEntries(dir string, finals []string) error {
	dirFD, err := openRootDirectory(dir)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(dirFD), "staging directory")
	defer func() { _ = file.Close() }()
	entries, err := file.Readdirnames(-1)
	if err != nil {
		return err
	}
	var failures []error
	for _, name := range entries {
		if !strings.HasPrefix(name, installStagingPrefix) {
			continue
		}
		var st unix.Stat_t
		switch err = unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
		case errors.Is(err, unix.ENOENT):
		case err != nil:
			failures = append(failures, err)
		case st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID ||
			!stagingLinksAreOurs(dirFD, dir, &st, finals):
			failures = append(failures, errUntrustedInstallPath)
		default:
			if err = unix.Unlinkat(dirFD, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				failures = append(failures, err)
			}
		}
	}
	if len(failures) == 0 {
		return fullSync(dirFD)
	}
	return errors.Join(failures...)
}

func (p daemonPaths) removeInstallDirectories() error {
	_ = unix.Rmdir(canonicalInstallPath(p.copyDir))
	if err := unix.Rmdir(canonicalInstallPath(p.nodeDir)); err != nil && !errors.Is(err, unix.ENOENT) {
		if errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST) {
			return errNodeDirLeft
		}
		return err
	}
	_ = unix.Rmdir(canonicalInstallPath(filepath.Dir(p.nodeDir)))
	return nil
}
