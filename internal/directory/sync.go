package directory

import (
	"context"
	"errors"
	"strings"

	"taskto.ai/taskto/internal/auth"
)

const knownPage = 500

type Provisioner interface {
	ProvisionedUsers(ctx context.Context, workspaceID int64, email string, offset, limit int) (auth.ProvisionedPage, error)
	ProvisionUser(ctx context.Context, workspaceID int64, in auth.ProvisionInput) (auth.ProvisionedUser, bool, error)
	UpdateProvisionedUser(ctx context.Context, workspaceID, userID int64, change auth.ProvisionChange) (auth.ProvisionedUser, error)
	RemoveProvisionedUser(ctx context.Context, workspaceID, userID int64) error
}

type Result struct {
	Created     int
	Updated     int
	Deactivated int
	Removed     int
	Skipped     int
}

var errEmptyDirectory = errors.New("directory: the provider listed nobody while people are synced from it")

func skippable(err error) bool {
	return errors.Is(err, auth.ErrProvisionedExists) || errors.Is(err, auth.ErrProvisionInvalid) ||
		errors.Is(err, auth.ErrLastAdmin) || errors.Is(err, auth.ErrDeletionPending) || errors.Is(err, auth.ErrProvisionedNotFound)
}

func (s *Service) known(ctx context.Context, prov Provisioner, workspaceID int64) (map[string]auth.ProvisionedUser, error) {
	known := map[string]auth.ProvisionedUser{}
	for offset := 0; ; offset += knownPage {
		page, err := prov.ProvisionedUsers(ctx, workspaceID, "", offset, knownPage)
		if err != nil {
			return nil, err
		}
		for _, u := range page.Users {
			if u.Issuer == GoogleIssuer {
				known[u.ExternalID] = u
			}
		}
		if len(page.Users) < knownPage {
			return known, nil
		}
	}
}

func change(known auth.ProvisionedUser, p Person) (auth.ProvisionChange, bool) {
	var c auth.ProvisionChange
	changed := false
	if email := strings.ToLower(strings.TrimSpace(p.Email)); email != "" && email != known.Email {
		c.Email, changed = &email, true
	}
	if p.Name != "" && p.Name != known.Name {
		name := p.Name
		c.Name, changed = &name, true
	}
	if p.Active() != known.Active {
		active := p.Active()
		c.Active, changed = &active, true
	}
	return c, changed
}

func (s *Service) apply(ctx context.Context, prov Provisioner, workspaceID int64, listed []Person) (Result, error) {
	var res Result
	known, err := s.known(ctx, prov, workspaceID)
	if err != nil {
		return res, err
	}
	if len(listed) == 0 && len(known) > 0 {
		return res, errEmptyDirectory
	}
	seen := make(map[string]bool, len(listed))
	for _, p := range listed {
		seen[p.ID] = true
		if err := s.applyOne(ctx, prov, workspaceID, p, known, &res); err != nil {
			return res, err
		}
	}
	for id, k := range known {
		if seen[id] {
			continue
		}
		switch err := prov.RemoveProvisionedUser(ctx, workspaceID, k.ID); {
		case err == nil:
			res.Removed++
		case skippable(err):
			res.Skipped++
		default:
			return res, err
		}
	}
	return res, nil
}

func (s *Service) applyOne(ctx context.Context, prov Provisioner, workspaceID int64, p Person, known map[string]auth.ProvisionedUser, res *Result) error {
	k, ok := known[p.ID]
	if !ok {
		if !p.Active() {
			return nil
		}
		_, created, err := prov.ProvisionUser(ctx, workspaceID, auth.ProvisionInput{
			Issuer: GoogleIssuer, ExternalID: p.ID, Email: p.Email, Name: p.Name, Active: true})
		switch {
		case err == nil && created:
			res.Created++
		case err == nil:
		case skippable(err):
			res.Skipped++
		default:
			return err
		}
		return nil
	}
	c, changed := change(k, p)
	if !changed {
		return nil
	}
	after, err := prov.UpdateProvisionedUser(ctx, workspaceID, k.ID, c)
	switch {
	case err == nil:
		switch {
		case c.Active != nil && !*c.Active:
			res.Deactivated++
		case after.Active != k.Active || after.Email != k.Email || after.Name != k.Name:
			res.Updated++
		}
	case skippable(err):
		res.Skipped++
	default:
		return err
	}
	return nil
}
