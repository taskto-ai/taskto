package update

import (
	"errors"
	"io"
	"io/fs"
	"os"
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

func syncDir(root *os.Root) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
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

func (s Steps) SwapWindows(current, staged string) error {
	if err := requireRegular(s.Root, staged); err != nil {
		return err
	}
	old := current + WindowsOldSufx
	if err := s.step("retire-current"); err != nil {
		return err
	}
	if err := s.Root.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.Root.Rename(current, old); err != nil {
		return err
	}
	if err := s.step("promote"); err != nil {
		return err
	}
	if err := s.Root.Rename(staged, current); err != nil {
		return err
	}
	if err := s.step("sync"); err != nil {
		return err
	}
	return syncDir(s.Root)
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
