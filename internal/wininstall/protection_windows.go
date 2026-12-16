package wininstall

import "context"

// USER_INFO_23 flags. Windows may also set UF_SCRIPT on a local user.
const (
	disabled  = 0x2
	gateFlags = 0x200 | 0x10000 // UF_NORMAL_ACCOUNT | UF_DONT_EXPIRE_PASSWD
)

type gateOperations struct {
	account      func() (Account, uint32, error)
	add          func(string) error
	setDisabled  func(bool) error
	groups       func() ([]string, error)
	defaultGroup func(string) bool
	leaveUsers   func(string, string) error
	rights       func(string) ([]string, error)
	changeRights func(string, bool) error
	hidden       func() (bool, error)
	hide         func(bool) error
	delete       func() error
}

func (g gateOperations) match(sid string) (bool, error) {
	a, flags, err := g.account()
	if err != nil || sid == "" || a.SID != sid || flags&^(disabled|1) != gateFlags {
		return false, ErrConflict
	}
	return flags&disabled != 0, nil
}

func (g gateOperations) CreateAccount(ctx context.Context, id string) error {
	i := Intent{ID: id, Name: GateName, Phase: "account"}
	if !i.valid() {
		return ErrState
	}
	a, _, err := g.account()
	if err != nil || a != (Account{}) {
		return ErrConflict
	}
	if present, err := g.hidden(); err != nil || present {
		return ErrConflict
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := g.add(id); err != nil {
		return err
	}
	a, flags, err := g.account()
	if err != nil || !i.Owns(a) || flags&disabled == 0 {
		return ErrConflict
	}
	return nil
}

var denyRights = [...]string{
	"SeDenyInteractiveLogonRight",
	"SeDenyRemoteInteractiveLogonRight",
	"SeDenyNetworkLogonRight",
	"SeDenyBatchLogonRight",
}

// Accept a subset during interrupted setup or removal, never additional rights.
func protection(rights []string) (bool, error) {
	left := make(map[string]bool)
	for _, right := range denyRights {
		left[right] = true
	}
	for _, right := range rights {
		if !left[right] {
			return false, ErrConflict
		}
		delete(left, right)
	}
	return len(left) == 0, nil
}

func (g gateOperations) verify(sid string, wantDisabled bool) error {
	off, err := g.match(sid)
	if err != nil || off != wantDisabled {
		return ErrConflict
	}
	groups, err := g.groups()
	if err != nil || len(groups) != 0 {
		return ErrConflict
	}
	rights, err := g.rights(sid)
	if err != nil {
		return err
	}
	if ok, err := protection(rights); err != nil || !ok {
		return ErrConflict
	}
	return nil
}

func (g gateOperations) ProtectAccount(ctx context.Context, sid string) error {
	off, err := g.match(sid)
	if err != nil {
		return err
	}
	if off {
		groups, err := g.groups()
		if err != nil || len(groups) > 1 {
			return ErrConflict
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(groups) == 1 {
			if err := g.leaveUsers(sid, groups[0]); err != nil {
				return err
			}
		}
		rights, err := g.rights(sid)
		if err != nil {
			return err
		}
		if ok, err := protection(rights); err != nil {
			return err
		} else if !ok {
			if err := g.changeRights(sid, true); err != nil {
				return err
			}
		}
		if _, err := g.match(sid); err != nil {
			return err
		}
		if present, err := g.hidden(); err != nil {
			return err
		} else if !present {
			if err := g.hide(true); err != nil {
				return err
			}
		}
	}
	if present, err := g.hidden(); err != nil || !present {
		return ErrConflict
	}
	if err := g.verify(sid, off); err != nil || !off {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if stillOff, err := g.match(sid); err != nil || !stillOff {
		return ErrConflict
	}
	if err := g.setDisabled(false); err != nil {
		return err
	}
	return g.verify(sid, false)
}

func (g gateOperations) RemoveAccount(ctx context.Context, sid string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	off, err := g.match(sid)
	if err != nil {
		return err
	}
	if !off {
		if err := g.setDisabled(true); err != nil {
			return err
		}
	}
	if off, err := g.match(sid); err != nil || !off {
		return ErrConflict
	}
	if present, err := g.hidden(); err != nil {
		return err
	} else if present {
		if err := g.hide(false); err != nil {
			return err
		}
	}
	rights, err := g.rights(sid)
	if err != nil {
		return err
	}
	if _, err := protection(rights); err != nil {
		return err
	}
	if len(rights) > 0 {
		if err := g.changeRights(sid, false); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// NetUserDel takes a name. Resolve it again after the last cleanup step.
	if off, err := g.match(sid); err != nil || !off {
		return ErrConflict
	}
	return g.delete()
}
