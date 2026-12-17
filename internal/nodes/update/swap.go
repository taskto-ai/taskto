package update

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"slices"
)

const (
	PreviousName   = "taskto.previous"
	WindowsOldSufx = ".old"
)

type Steps struct {
	Root *os.Root
	Hook func(step string) error
}

func (s Steps) step(name string) error {
	if s.Hook == nil {
		return nil
	}
	return s.Hook(name)
}

func requireRegular(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return fail(CodeNotStaged, nil, "%s is not there", name)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fail(CodeNotStaged, nil, "%s is not a regular file", name)
	}
	return nil
}

func (s Steps) SwapUnix(current, staged, want string) error {
	if err := requireRegular(s.Root, staged); err != nil {
		return err
	}
	if err := requireRegular(s.Root, current); err != nil {
		return err
	}
	held, err := s.Root.Open(staged)
	if err != nil {
		return err
	}
	defer func() { _ = held.Close() }()
	sum := newHash()
	if _, err := io.Copy(sum, io.LimitReader(held, MaxProgramBytes+1)); err != nil {
		return err
	}
	if hexOf(sum) != want {
		return fail(CodeHashMismatch, nil, "the new program is not the one that was checked")
	}
	if err := s.step("keep-previous"); err != nil {
		return err
	}
	if err := s.Root.Remove(PreviousName); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.Root.Link(current, PreviousName); err != nil {
		return err
	}
	if err := s.step("replace"); err != nil {
		return err
	}
	heldInfo, err := held.Stat()
	if err != nil {
		return err
	}
	pathInfo, err := s.Root.Lstat(staged)
	if err != nil || !os.SameFile(heldInfo, pathInfo) {
		return fail(CodeNotStaged, err, "the new program was replaced after it was checked")
	}
	if err := s.Root.Rename(staged, current); err != nil {
		return err
	}
	if err := s.step("sync"); err != nil {
		return err
	}
	return syncDir(s.Root)
}

type WindowsPair struct {
	Current string
	Staged  string
	Want    string
}

type interrupted struct{ err error }

func (e interrupted) Error() string { return e.err.Error() }

func (e interrupted) Unwrap() error { return e.err }

func (s Steps) interruptible(name string) error {
	if err := s.step(name); err != nil {
		return interrupted{err}
	}
	return nil
}

func (s Steps) hashOf(name string) (string, error) {
	file, err := s.Root.Open(name)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := newHash()
	if _, err := io.Copy(sum, io.LimitReader(file, MaxProgramBytes+1)); err != nil {
		return "", err
	}
	return hexOf(sum), nil
}

func (s Steps) SwapWindows(current, staged, want string) error {
	return s.SwapWindowsAll([]WindowsPair{{Current: current, Staged: staged, Want: want}})
}

func (s Steps) SwapWindowsAll(pairs []WindowsPair) error {
	for _, p := range pairs {
		if err := requireRegular(s.Root, p.Staged); err != nil {
			return err
		}
		if err := requireRegular(s.Root, p.Current); err != nil {
			return err
		}
		sum, err := s.hashOf(p.Staged)
		if err != nil {
			return err
		}
		if sum != p.Want {
			return fail(CodeHashMismatch, nil, "the new program is not the one that was checked")
		}
	}
	for i, p := range pairs {
		if err := s.swapOne(p); err != nil {
			if !errors.As(err, new(interrupted)) {
				for _, done := range slices.Backward(pairs[:i]) {
					_ = s.undo(done)
				}
			}
			return err
		}
	}
	if err := s.interruptible("sync"); err != nil {
		return err
	}
	return syncDir(s.Root)
}

func (s Steps) swapOne(p WindowsPair) error {
	old := p.Current + WindowsOldSufx
	if err := s.interruptible("retire-current"); err != nil {
		return err
	}
	if err := s.Root.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.Root.Rename(p.Current, old); err != nil {
		return err
	}
	if err := s.interruptible("promote"); err != nil {
		return err
	}
	if err := s.Root.Rename(p.Staged, p.Current); err != nil {
		_ = s.Root.Rename(old, p.Current)
		return err
	}
	sum, err := s.hashOf(p.Current)
	if err != nil || sum != p.Want {
		_ = s.undo(p)
		if err == nil {
			err = fail(CodeHashMismatch, nil, "the new program is not the one that was checked")
		}
		return err
	}
	return nil
}

func (s Steps) undo(p WindowsPair) error {
	if err := s.Root.Rename(p.Current, p.Staged); err != nil {
		return err
	}
	return s.Root.Rename(p.Current+WindowsOldSufx, p.Current)
}

func RepairWindows(root *os.Root, current string) error {
	old := current + WindowsOldSufx
	if _, err := root.Lstat(current); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := root.Rename(old, current); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return syncDir(root)
}

func FinishWindows(root *os.Root, current string) error {
	if err := root.Remove(current + WindowsOldSufx); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
