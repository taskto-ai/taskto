package directory

import (
	"context"
	"errors"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/auth"
)

const (
	knownPage = 500

	liveCheckEvery  = 25
	writesPerTry    = 1000
	removalSharePct = 20
	removalFloor    = 3
)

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

var (
	errEmptyDirectory = errors.New("directory: the provider listed nobody while people are synced from it")
	errRemovalsHeld   = errors.New("directory: too many people would be removed in one pull")
	errIncomplete     = errors.New("directory: the listing is applied in part and the rest waits for the next try")
	errNotLive        = errors.New("directory: the job or the connection it ran against is gone")
)

type limits struct {
	writesPerTry int
	liveEvery    int
}

var defaultLimits = limits{writesPerTry: writesPerTry, liveEvery: liveCheckEvery}

type gate struct {
	live      func(context.Context) error
	limits    limits
	changed   int
	sinceLive int
	started   bool
}

func (g *gate) check(ctx context.Context) error {
	g.sinceLive = 0
	return g.live(ctx)
}

func (g *gate) phase() {
	g.started = false
}

func (g *gate) next(ctx context.Context) error {
	if g.changed >= g.limits.writesPerTry {
		return errIncomplete
	}
	if !g.started || g.sinceLive >= g.limits.liveEvery {
		if err := g.check(ctx); err != nil {
			return err
		}
		g.started = true
	}
	g.sinceLive++
	return nil
}

func (g *gate) spend() {
	g.changed++
}

type listing struct {
	listed        []Person
	confirmedGone func(ctx context.Context) (map[string]bool, error)
}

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

func activeCount(known map[string]auth.ProvisionedUser) int {
	n := 0
	for _, k := range known {
		if k.Active {
			n++
		}
	}
	return n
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

func (s *Service) apply(ctx context.Context, prov Provisioner, workspaceID int64, pull listing, g *gate) (Result, error) {
	var res Result
	known, err := s.known(ctx, prov, workspaceID)
	if err != nil {
		return res, err
	}
	if len(pull.listed) == 0 && len(known) > 0 {
		return res, errEmptyDirectory
	}
	seen := make(map[string]bool, len(pull.listed))
	g.phase()
	for _, p := range pull.listed {
		seen[p.ID] = true
		if err := s.applyOne(ctx, prov, workspaceID, p, known, g, &res); err != nil {
			return res, err
		}
	}
	return res, s.remove(ctx, prov, workspaceID, known, seen, pull, g, &res)
}

func (s *Service) remove(ctx context.Context, prov Provisioner, workspaceID int64, known map[string]auth.ProvisionedUser, seen map[string]bool, pull listing, g *gate, res *Result) error {
	var missing []auth.ProvisionedUser
	for id, k := range known {
		if !seen[id] {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	slices.SortFunc(missing, func(a, b auth.ProvisionedUser) int { return strings.Compare(a.ExternalID, b.ExternalID) })
	if err := g.check(ctx); err != nil {
		return err
	}
	gone, err := pull.confirmedGone(ctx)
	if err != nil {
		return err
	}
	g.phase()
	var doomed []auth.ProvisionedUser
	for _, k := range missing {
		if gone[k.ExternalID] {
			doomed = append(doomed, k)
		}
	}
	res.Skipped += len(missing) - len(doomed)
	if len(doomed) > removalFloor && len(doomed)*100 > activeCount(known)*removalSharePct {
		res.Skipped += len(doomed)
		return errRemovalsHeld
	}
	for _, k := range doomed {
		if err := g.next(ctx); err != nil {
			return err
		}
		switch err := prov.RemoveProvisionedUser(ctx, workspaceID, k.ID); {
		case err == nil:
			res.Removed++
			g.spend()
		case skippable(err):
			res.Skipped++
		default:
			return err
		}
	}
	return nil
}

func (s *Service) applyOne(ctx context.Context, prov Provisioner, workspaceID int64, p Person, known map[string]auth.ProvisionedUser, g *gate, res *Result) error {
	k, ok := known[p.ID]
	if !ok {
		if !p.Active() {
			return nil
		}
		if err := g.next(ctx); err != nil {
			return err
		}
		_, created, err := prov.ProvisionUser(ctx, workspaceID, auth.ProvisionInput{
			Issuer: GoogleIssuer, ExternalID: p.ID, Email: p.Email, Name: p.Name, Active: true})
		switch {
		case err == nil && created:
			res.Created++
			g.spend()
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
	if err := g.next(ctx); err != nil {
		return err
	}
	after, err := prov.UpdateProvisionedUser(ctx, workspaceID, k.ID, c)
	switch {
	case err == nil:
		switch {
		case c.Active != nil && !*c.Active:
			res.Deactivated++
			g.spend()
		case after.Active != k.Active || after.Email != k.Email || after.Name != k.Name:
			res.Updated++
			g.spend()
		}
	case skippable(err):
		res.Skipped++
	default:
		return err
	}
	return nil
}
