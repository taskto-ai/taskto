package recordaccess

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/access"
)

type Op string

const (
	List   Op = "list"
	Get    Op = "get"
	Create Op = "create"
	Update Op = "update"
	Delete Op = "delete"
)

type Collection struct {
	WorkspaceID int64
	SpaceID     int64
	Generation  int64
	AppID       int64
	Scope       access.Scope
}

type Decision struct {
	Space  access.Space
	UserID int64
	Scope  access.Scope
}

func (d Decision) Sees(creator sql.NullInt64) bool {
	switch d.Scope {
	case access.ScopeAll:
		return true
	case access.ScopeOwn:
		return creator.Valid && creator.Int64 == d.UserID
	}
	return false
}

var (
	ErrForbidden     = errors.New("this operation on the collection's records is not allowed")
	ErrBadCollection = errors.New("a collection's scope is own or all")
	ErrBadOp         = errors.New("unknown record operation")
)

type Checker struct {
	access *access.Checker
}

func New(c *access.Checker) *Checker { return &Checker{access: c} }

func (c *Checker) Check(ctx context.Context, userID int64, col Collection, op Op) (Decision, error) {
	return decide(ctx, c.access, userID, col, op)
}

func (c *Checker) CheckTx(ctx context.Context, tx *sql.Tx, userID int64, col Collection, op Op) (Decision, error) {
	return decide(ctx, c.access.On(tx), userID, col, op)
}

func decide(ctx context.Context, checker *access.Checker, userID int64, col Collection, op Op) (Decision, error) {
	if col.Scope != access.ScopeOwn && col.Scope != access.ScopeAll {
		return Decision{}, ErrBadCollection
	}
	if !op.valid() {
		return Decision{}, ErrBadOp
	}
	var d Decision
	err := checker.Snapshot(ctx, func(snap *access.Checker, _ *sql.Tx) error {
		sp, err := snap.Check(ctx, userID, col.SpaceID)
		if err != nil {
			return err
		}
		if sp.WorkspaceID != col.WorkspaceID || sp.Generation != col.Generation {
			return access.ErrNotFound
		}
		g := spaceGrant(sp, col.Scope)
		if col.AppID != 0 {
			acc, err := snap.App(ctx, userID, col.SpaceID, col.AppID)
			if err != nil {
				return err
			}
			g = appGrant(acc, col.Scope)
		}
		scope := g.scope(op)
		if scope == access.ScopeNone {
			return ErrForbidden
		}
		d = Decision{Space: sp, UserID: userID, Scope: scope}
		return nil
	})
	if err != nil {
		return Decision{}, err
	}
	return d, nil
}

func (op Op) valid() bool {
	switch op {
	case List, Get, Create, Update, Delete:
		return true
	}
	return false
}

type grant struct {
	read, modify access.Scope
	create       bool
}

func (g grant) scope(op Op) access.Scope {
	switch op {
	case List, Get:
		return g.read
	case Create:
		if g.create {
			return access.ScopeOwn
		}
	case Update, Delete:
		return g.modify
	}
	return access.ScopeNone
}

func spaceGrant(sp access.Space, col access.Scope) grant {
	g := grant{read: access.ScopeNone, modify: access.ScopeNone}
	switch sp.Role {
	case access.RoleOwner:
		g.read = access.ScopeAll
	case access.RoleEditor:
		g.read = col
	case access.RoleViewer:
		if col == access.ScopeAll {
			g.read = access.ScopeAll
		}
	}
	if sp.Access.Allows(access.Write) && g.read != access.ScopeNone {
		g.modify, g.create = g.read, true
	}
	return g
}

func appGrant(acc access.AppAccess, col access.Scope) grant {
	return grant{
		read:   acc.ReadRecords.Narrower(col),
		modify: acc.ModifyRecords.Narrower(col),
		create: acc.Submit,
	}
}

func ForApp(acc access.AppAccess, userID int64, op Op) Decision {
	return Decision{UserID: userID, Scope: appGrant(acc, access.ScopeAll).scope(op)}
}
