package export

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/agentprofiles"
)

func (s *Service) WithAgentProfiles(store *agentprofiles.Store) *Service {
	s.profiles = store
	return s
}

func (ex *run) rootAgents(ctx context.Context) error {
	return ex.agents(ctx, place{})
}

func (ex *run) agents(ctx context.Context, p place) error {
	if ex.svc.profiles == nil {
		return nil
	}
	owner := agentprofiles.Owner{WorkspaceID: ex.ws.WorkspaceID}
	var list []agentprofiles.Profile
	var err error
	if ex.mf.Scope == "workspace" {
		owner.Scope = agentprofiles.ScopeWorkspace
		if p.shared {
			owner.Scope = agentprofiles.ScopeSpace
			owner.SpaceID, owner.SpaceGeneration = p.space.ID, p.space.Generation
		}
		err = ex.readAsAdmin(ctx, func(tx *sql.Tx) error {
			profiles, err := ex.svc.profiles.ListTx(ctx, tx, owner, ex.user.ID)
			list = profiles
			return err
		})
		if p.shared && errors.Is(err, agentprofiles.ErrNotFound) {
			return errLostAccess
		}
	} else {
		owner.Scope, owner.UserID = agentprofiles.ScopeUser, ex.user.ID
		list, err = ex.svc.profiles.List(ctx, owner, ex.user.ID)
	}
	if err != nil || len(list) == 0 {
		return err
	}
	if ex.mf.Scope == "workspace" && !p.shared {
		if err := ex.checkAdmin(ctx); err != nil {
			return err
		}
	} else if err := ex.check(ctx, p); err != nil {
		return err
	}
	if err := ex.json(ex.names.claim(p.path("agents.json")...), agentprofiles.ProfileList{Agents: list}); err != nil {
		return err
	}
	ex.mf.Counts["agents"] += len(list)
	return nil
}
