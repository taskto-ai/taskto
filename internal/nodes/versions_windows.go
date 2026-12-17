package nodes

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes/update"
	"taskto.ai/taskto/internal/winsec"
)

const (
	pointerName   = "current"
	pointerMax    = 128
	stagingPrefix = ".new-"
	pairHalf      = 32

	userLauncherName = "taskto-keeper.exe"
)

var (
	pairName      = regexp.MustCompile(`^[0-9a-f]{32}-[0-9a-f]{32}$`)
	errPairName   = errors.New("the active program pair is not named by a valid identity")
	errPairHashes = errors.New("a program of the pair is not the one its identity names")
	errNotStaged  = errors.New("the new programs were not staged")
	errNoPair     = errors.New("no program pair of this account verifies")
)

func pairID(program, keeper string) string { return program[:pairHalf] + "-" + keeper[:pairHalf] }

func hashOpen(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, update.MaxProgramBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func hashProgram(path string, owner *windows.SID) (string, error) {
	var sum string
	err := winsec.WithProgram(path, owner, func() (err error) {
		sum, err = hashOpen(path)
		return err
	})
	return sum, err
}

func checkedStart(path string, owner *windows.SID, want string, start func() error) error {
	return winsec.WithProgram(path, owner, func() error {
		if want != "" {
			sum, err := hashOpen(path)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(sum, want) {
				return errPairHashes
			}
		}
		return start()
	})
}

func (s *NodeState) pairDir(id string) string { return filepath.Join(s.binDir(), id) }

func (s *NodeState) readPointer() (string, error) {
	file, err := s.policy().Open(s.binDir(), pointerName)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, pointerMax+1))
	if err != nil || len(data) > pointerMax {
		return "", errPairName
	}
	id := strings.TrimSpace(string(data))
	if !pairName.MatchString(id) {
		return "", errPairName
	}
	return id, nil
}

func (s *NodeState) writePointer(id string) error {
	if !pairName.MatchString(id) {
		return errPairName
	}
	return s.policy().Replace(s.binDir(), pointerName, []byte(id+"\n"))
}

func (s *NodeState) verifyPairAt(dir, id string) error {
	if !pairName.MatchString(id) {
		return errPairName
	}
	if err := s.policy().CheckDir(dir); err != nil {
		return err
	}
	for name, want := range map[string]string{userProgramName: id[:pairHalf], userKeeperName: id[pairHalf+1:]} {
		sum, err := hashProgram(filepath.Join(dir, name), s.owner)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(sum, want) {
			return errPairHashes
		}
	}
	return nil
}

func (s *NodeState) verifyPair(id string) error {
	if !pairName.MatchString(id) {
		return errPairName
	}
	return s.verifyPairAt(s.pairDir(id), id)
}

func (s *NodeState) resolvePair(repair bool) (string, error) {
	if id, err := s.readPointer(); err == nil && s.verifyPair(id) == nil {
		return id, nil
	}
	entries, err := os.ReadDir(s.binDir())
	if err != nil {
		return "", err
	}
	var best string
	var newest time.Time
	for _, entry := range entries {
		if !entry.IsDir() || !pairName.MatchString(entry.Name()) || s.verifyPair(entry.Name()) != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(newest) {
			best, newest = entry.Name(), info.ModTime()
		}
	}
	if best == "" {
		return "", errNoPair
	}
	if repair {
		if unlock, err := s.lockUpdate(); err == nil {
			_ = s.writePointer(best)
			unlock()
		}
	}
	return best, nil
}

func (s *NodeState) activePath(name string) (string, error) {
	id, err := s.readPointer()
	if err != nil {
		return "", err
	}
	return filepath.Join(s.pairDir(id), name), nil
}

func (s *NodeState) removeTree(path string, entry os.DirEntry) error {
	policy := s.policy()
	if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
		children, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := s.removeTree(filepath.Join(path, child.Name()), child); err != nil {
				return err
			}
		}
	}
	err := policy.RemoveWork(path, entry.IsDir())
	if err != nil && !notThere(err) {
		return err
	}
	return nil
}

func (s *NodeState) removePair(name string) error {
	if err := s.policy().CheckDir(s.binDir()); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(s.binDir(), name))
}

func (s *NodeState) prune(keep string) bool {
	entries, err := os.ReadDir(s.binDir())
	if err != nil {
		return false
	}
	clean := true
	for _, entry := range entries {
		if entry.Name() == keep || entry.Name() == pointerName || entry.Name() == userLauncherName {
			continue
		}
		if s.removePair(entry.Name()) != nil {
			clean = false
		}
	}
	return clean
}

type windowsTarget struct {
	state   *NodeState
	bin     *os.Root
	staging string
	root    *os.Root
}

func (s *NodeState) openTarget() (updateTarget, error) {
	if err := s.policy().CheckDir(s.binDir()); err != nil {
		return nil, err
	}
	bin, err := os.OpenRoot(s.binDir())
	if err != nil {
		return nil, err
	}
	staging := stagingPrefix + rand.Text()
	if err := s.policy().EnsureDir(filepath.Join(s.binDir(), staging)); err != nil {
		_ = bin.Close()
		return nil, err
	}
	root, err := bin.OpenRoot(staging)
	if err != nil {
		_ = bin.Close()
		return nil, err
	}
	return &windowsTarget{state: s, bin: bin, staging: staging, root: root}, nil
}

func (t *windowsTarget) Root() *os.Root { return t.root }

func (t *windowsTarget) Close() {
	_ = t.root.Close()
	_ = t.bin.Close()
	_ = t.state.removePair(t.staging)
}

func (t *windowsTarget) Install(staged update.Staged, hook func(string) error) error {
	step := func(name string) error {
		if hook == nil {
			return nil
		}
		return hook(name)
	}
	program, keeper := staged.Sums[updateStagedName], staged.Sums[updateKeeperStagedName]
	if len(program) < pairHalf || len(keeper) < pairHalf {
		return errNotStaged
	}
	id := pairID(program, keeper)
	if err := step("name"); err != nil {
		return err
	}
	if err := t.root.Rename(updateStagedName, userProgramName); err != nil {
		return err
	}
	if err := t.root.Rename(updateKeeperStagedName, userKeeperName); err != nil {
		return err
	}
	if err := step("verify"); err != nil {
		return err
	}
	if err := t.state.verifyPairAt(filepath.Join(t.state.binDir(), t.staging), id); err != nil {
		return err
	}
	if err := step("promote"); err != nil {
		return err
	}
	_ = t.root.Close()
	if err := t.promote(id); err != nil {
		return err
	}
	if err := step("switch"); err != nil {
		return err
	}
	if err := t.state.writePointer(id); err != nil {
		return err
	}
	return step("done")
}

func (t *windowsTarget) promote(id string) error {
	if _, err := t.bin.Lstat(id); err == nil {
		return t.state.verifyPair(id)
	}
	return t.bin.Rename(t.staging, id)
}
