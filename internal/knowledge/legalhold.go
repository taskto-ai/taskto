package knowledge

import (
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
)

func (s *Store) SetLegalHold(check func(sp access.Space) (bool, error)) {
	s.legalHold = check
}

type holdCheck struct {
	ask   func() (bool, error)
	asked bool
	held  bool
	err   error
}

func (s *Store) holdCheck(sp access.Space) *holdCheck {
	return &holdCheck{ask: func() (bool, error) {
		if s.legalHold == nil {
			return false, nil
		}
		return s.legalHold(sp)
	}}
}

func (c *holdCheck) inForce() (bool, error) {
	if !c.asked {
		c.held, c.err = c.ask()
		c.asked = true
	}
	return c.held, c.err
}

func (r *repo) refuseIfHeld(name string) error {
	if r.hold == nil {
		return nil
	}
	held, err := r.hold.inForce()
	if err != nil {
		return fmt.Errorf("knowledge: reading the space's legal holds: %w", err)
	}
	if held {
		return errorf(apierr.CodeLegalHoldInForce, pathParams(name), "%w: a legal hold is in force on this space, so %s can't lose its old versions or its bytes", ErrConflict, name)
	}
	return nil
}

func (r *repo) refuseUnversionedRemoval(name string, h plumbing.Hash) error {
	_, p, err := r.describe(name, h)
	if err != nil || p == nil {
		return err
	}
	return r.refuseIfHeld(name)
}

func (r *repo) refuseUnversioning(name string, cur *object.TreeEntry) error {
	if cur == nil || cur.Mode == filemode.Dir {
		return nil
	}
	_, p, err := r.describe(name, cur.Hash)
	if err != nil || p != nil {
		return err
	}
	return r.refuseIfHeld(name)
}

func (r *repo) keepsUnversionedBytes() bool {
	if r.hold == nil {
		return false
	}
	held, err := r.hold.inForce()
	return held || err != nil
}
