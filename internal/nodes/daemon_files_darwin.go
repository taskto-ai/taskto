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
	newsyslogFlags     = "CNJ"
	newsyslogCount     = 5
	newsyslogKiB       = 1000
	stageNamePrefix    = ".stage-"
)

var ensureInstallDirectory = ensureRootDirectory

var (
	errAlreadyInstalled = errors.New("the protected node is already installed: run taskto node update to change its program, or taskto node uninstall first")
	errUnrecorded       = errors.New("a file, a state directory or a loaded job of the node exists that no install record describes, and it was left as it is: run taskto node uninstall, or remove it by hand when nothing else uses it")
	errNotInstalled     = errors.New("the protected node is not installed")
	errServiceChanged   = errors.New("an installed file differs from what the install wrote, and it was left as it is")
	errStateHasUID      = errors.New("a file of the gate's account is still in its state directory")
)

type daemonPaths struct {
	label        string
	account      string
	nodeDir      string
	copyDir      string
	program      string
	state        string
	control      string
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
		daemonPlist:  "/Library/LaunchDaemons/" + daemonLabel + ".plist",
		sessionPlist: "/Library/LaunchAgents/" + daemonLabel + sessionLabelSuffix + ".plist",
		log:          "/Library/Logs/taskto-node.log",
		newsyslog:    "/etc/newsyslog.d/" + daemonLabel + ".conf",
	}
}

func (p daemonPaths) metadata() string {
	return filepath.Join(p.nodeDir, filepath.Base(supervisorMetadataPath))
}

func (p daemonPaths) records() rootRecordStore { return rootRecordStore{dir: p.nodeDir} }

type daemonRecord struct {
	InstallID     string `json:"install_id"`
	Phase         string `json:"phase"`
	Label         string `json:"label"`
	Person        string `json:"person"`
	PersonUID     uint32 `json:"person_uid"`
	Version       string `json:"version"`
	CDHash        string `json:"cdhash"`
	Updating      string `json:"updating"`
	DaemonPlist   string `json:"daemon_plist"`
	SessionPlist  string `json:"session_plist"`
	NewsyslogFile string `json:"newsyslog"`
	LogMade       bool   `json:"log_made"`
	ControlMade   bool   `json:"control_made"`
}

func isHexDigest(s string, size int) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == size && s == strings.ToLower(s)
}

func (r daemonRecord) valid(label string) bool {
	optional := func(s string, size int) bool { return s == "" || isHexDigest(s, size) }
	return isHexDigest(r.InstallID, 32) && (r.Phase == phaseFiles || r.Phase == phaseLoaded) && r.Label == label &&
		validWitnessLogin(r.Person) && r.PersonUID != 0 && len(r.Version) <= 64 && optional(r.CDHash, 40) && optional(r.Updating, 40) &&
		optional(r.DaemonPlist, 64) && optional(r.SessionPlist, 64) && optional(r.NewsyslogFile, 64)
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
	<false/>
	<key>LimitLoadToSessionType</key>
	<string>Aqua</string>
</dict>
</plist>
`

func (p daemonPaths) daemonPlistBytes() []byte {
	return []byte(strings.NewReplacer("@LABEL@", xmlText(p.label), "@PROGRAM@", xmlText(p.program), "@LOG@", xmlText(p.log)).Replace(daemonPlistTemplate))
}

func (p daemonPaths) sessionPlistBytes() []byte {
	return []byte(strings.NewReplacer("@LABEL@", xmlText(p.sessionLabel()), "@PROGRAM@", xmlText(p.program)).Replace(sessionPlistTemplate))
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

func (p daemonPaths) writeServices() error {
	for _, file := range p.serviceFiles() {
		dir := filepath.Dir(file.path)
		if err := ensureInstallDirectory(dir); err != nil {
			return err
		}
		if err := installRootFile(dir, filepath.Base(file.path), file.mode, bytes.NewReader(file.data)); err != nil {
			return err
		}
	}
	return nil
}

func (p daemonPaths) createLog() error {
	fd, err := unix.Open(p.log, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_APPEND|unix.O_NOFOLLOW|unix.O_CLOEXEC, logFileMode)
	if errors.Is(err, unix.EEXIST) {
		return errUnrecorded
	}
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return errUntrustedInstallPath
	}
	if err = unix.Fchown(fd, int(installOwnerUID), int(installOwnerGID)); err != nil {
		return err
	}
	return unix.Fchmod(fd, logFileMode)
}

func (p daemonPaths) controlPresent() bool { return p.control != "" && pathPresent(p.control) }

func (p daemonPaths) removeControl(r daemonRecord) error {
	if !r.ControlMade || p.control == "" {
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
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return "", false, err
	}
	return sha256Hex(data), true, nil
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
	for _, file := range []struct{ path, hash string }{
		{p.daemonPlist, r.DaemonPlist},
		{p.sessionPlist, r.SessionPlist},
		{p.newsyslog, r.NewsyslogFile},
	} {
		if err := removeRecordedFile(file.path, file.hash); err != nil {
			return err
		}
	}
	if !r.LogMade {
		return nil
	}
	return p.removeLog()
}

func (p daemonPaths) removeLog() error {
	var st unix.Stat_t
	if err := unix.Lstat(p.log, &st); errors.Is(err, unix.ENOENT) {
		return nil
	} else if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != installOwnerUID || st.Nlink != 1 {
		return errServiceChanged
	}
	_, err := removeRootFile(filepath.Dir(p.log), filepath.Base(p.log))
	return err
}

func (p daemonPaths) anythingUnrecorded() bool {
	for _, path := range []string{p.daemonPlist, p.sessionPlist, p.newsyslog, p.program, p.state, p.log, p.control} {
		if path != "" && pathPresent(path) {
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

func (p daemonPaths) removeInstallDirectories() {
	for _, dir := range []string{p.copyDir, p.nodeDir, filepath.Dir(p.nodeDir)} {
		_ = unix.Rmdir(canonicalInstallPath(dir))
	}
}
