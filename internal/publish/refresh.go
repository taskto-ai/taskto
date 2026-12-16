package publish

import (
	"context"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/access"
)

type refreshTarget struct {
	id, creator, space, generation, revision int64
}

func (s *Service) refreshTargets(ctx context.Context) ([]refreshTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.created_by, p.space_id, p.space_generation, p.revision
 FROM publications p JOIN workspaces w ON w.id=p.workspace_id
 WHERE p.automatic=1 AND p.revoked_at IS NULL AND p.created_by IS NOT NULL
 AND (p.access='team' OR w.public_links='on') ORDER BY p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []refreshTarget
	for rows.Next() {
		var t refreshTarget
		if err := rows.Scan(&t.id, &t.creator, &t.space, &t.generation, &t.revision); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (s *Service) refresh(ctx context.Context, last map[refreshTarget]string) map[refreshTarget]string {
	targets, err := s.refreshTargets(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("publish: could not list automatic updates")
		}
		return last
	}
	next := map[refreshTarget]string{}
	for _, t := range targets {
		if ctx.Err() != nil {
			break
		}
		sp, err := s.spaces.Check(ctx, t.creator, t.space)
		if err != nil || sp.Generation != t.generation || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
			continue
		}
		head, err := s.docs.Head(ctx, sp)
		if err != nil || head == "" {
			continue
		}
		if last[t] != head {
			if err := s.update(ctx, t.creator, sp, t.id, &t); err != nil {
				continue
			}
		}
		next[t] = head
	}
	return next
}

func (s *Service) Refresher() func(context.Context) {
	var last map[refreshTarget]string
	return func(ctx context.Context) { last = s.refresh(ctx, last) }
}

func (s *Service) Maintain(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	refresh := s.Refresher()
	for {
		refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
