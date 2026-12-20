package knowledge

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"taskto.ai/taskto/internal/access"
)

const stashSuffix = ".purging"

func (s *Store) StashSpace(sp access.Space) error {
	st := s.lockSpace(sp, true, true)
	defer st.mu.Unlock()
	if sp.Generation != 0 {
		if st.lastGen.Load() > sp.Generation {
			return nil
		}
		if s.spaceExists != nil {
			ok, err := s.spaceExists(sp)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
		}
	}
	st.serve(sp.Generation)
	st.removed, st.removedGen = true, sp.Generation
	st.size, st.unv = -1, -1
	st.anc.reset()
	st.publish(nil)
	dir := sp.Dir(s.dataDir)
	stash := dir + stashSuffix
	if _, err := os.Lstat(stash); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("knowledge: setting space %d aside: %w", sp.ID, err)
		}
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("knowledge: setting space %d aside: %w", sp.ID, err)
	}
	if err := os.Rename(dir, stash); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("knowledge: setting space %d aside: %w", sp.ID, err)
	}
	return nil
}

func (s *Store) UnstashSpace(sp access.Space) error {
	st := s.lockSpace(sp, true, true)
	defer st.mu.Unlock()
	dir := sp.Dir(s.dataDir)
	stash := dir + stashSuffix
	if _, err := os.Lstat(stash); err == nil {
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("knowledge: bringing space %d back: %w", sp.ID, err)
		}
		if err := os.Rename(stash, dir); err != nil {
			return fmt.Errorf("knowledge: bringing space %d back: %w", sp.ID, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("knowledge: bringing space %d back: %w", sp.ID, err)
	}
	if st.removed && st.removedGen == sp.Generation {
		st.removed, st.removedGen = false, 0
		st.size, st.unv = -1, -1
		st.anc.reset()
		st.publish(nil)
	}
	return nil
}

func (s *Store) DropStashedSpace(sp access.Space) error {
	st := s.lockSpace(sp, true, true)
	defer st.mu.Unlock()
	st.removed, st.removedGen = true, sp.Generation
	st.size, st.unv = -1, -1
	st.anc.reset()
	st.publish(nil)
	if err := os.RemoveAll(sp.Dir(s.dataDir) + stashSuffix); err != nil {
		return fmt.Errorf("knowledge: removing space %d: %w", sp.ID, err)
	}
	return nil
}
