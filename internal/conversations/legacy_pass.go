package conversations

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/access"
)

const (
	classifyBatch     = 50
	classifyRetryWait = time.Second
	maxUnreadable     = 3
	readableProbes    = 5
)

type classifyPass struct {
	rt      Runtime
	waiting []pendingConversation
	failed  map[int64]error
}

func (s *Service) classifyPending(ctx context.Context) error {
	rt, err := s.exportRuntime(ctx)
	if err != nil {
		return err
	}
	pass := &classifyPass{rt: rt, failed: map[int64]error{}}
	for _, open := range []bool{true, false} {
		if err := s.classifyGroup(ctx, pass, open); err != nil {
			return err
		}
	}
	for _, err := range pass.failed {
		return err
	}
	s.forgetHistories()
	return nil
}

func (s *Service) classifyGroup(ctx context.Context, pass *classifyPass, open bool) error {
	var after int64
	for {
		batch, err := s.pendingScans(ctx, open, after)
		if err != nil || len(batch) == 0 {
			return err
		}
		for _, p := range batch {
			again, err := s.classifyOne(ctx, pass, p, s.admitLimit)
			if err != nil {
				return err
			}
			if again && open {
				pass.waiting = append(pass.waiting, p)
			}
			after = p.id
		}
		if open {
			continue
		}
		if err := s.classifyWaiting(ctx, pass); err != nil {
			return err
		}
	}
}

func (s *Service) classifyWaiting(ctx context.Context, pass *classifyPass) error {
	waiting := pass.waiting
	pass.waiting = nil
	for _, p := range waiting {
		again := true
		if busy, err := pass.rt.Busy(ctx, p.agent); err == nil && !busy {
			if again, err = s.classifyOne(ctx, pass, p, classifyRetryWait); err != nil {
				return err
			}
		}
		if again {
			pass.waiting = append(pass.waiting, p)
		}
	}
	return ctx.Err()
}

func (s *Service) classifyOne(ctx context.Context, pass *classifyPass, p pendingConversation, gateWait time.Duration) (again bool, stop error) {
	err := s.classifyHeld(ctx, pass.rt, p, gateWait)
	delete(pass.failed, p.id)
	var broken *UnreadableHistory
	switch {
	case ctx.Err() != nil:
		return false, ctx.Err()
	case err == nil:
		pending, queued, err := s.stillToClassify(ctx, p.id)
		return pending || queued, err
	case errors.As(err, &broken):
		return false, s.countUnreadable(ctx, pass.rt, p, broken)
	case errors.Is(err, ErrNoTranscript):
		return false, err
	case errors.Is(err, access.ErrDisabled):
		return false, nil
	}
	pass.failed[p.id] = err
	return errors.Is(err, errClassifyBusy), nil
}

func (s *Service) classifyHeld(ctx context.Context, rt Runtime, p pendingConversation, gateWait time.Duration) error {
	c := p.conversation()
	pending, _, err := s.stillToClassify(ctx, p.id)
	if err != nil {
		return err
	}
	if pending {
		err = s.readAhead(ctx, rt, c)
	} else {
		_, _, err = s.historyOf(ctx, rt, c)
	}
	if err != nil {
		return err
	}
	gateCtx, cancel := context.WithTimeout(ctx, gateWait)
	defer cancel()
	release, err := s.gate.Change(gateCtx, p.id)
	if err != nil {
		return errClassifyBusy
	}
	defer release()
	err = s.settlePrivateReads(ctx, rt, c)
	if !pending {
		s.forgetHistory(c.ID)
		return err
	}
	return errors.Join(s.classifyLegacy(ctx, rt, c), err)
}

func (s *Service) stillToClassify(ctx context.Context, id int64) (pending, queued bool, err error) {
	if pending, _, err = s.legacyState(ctx, id); err != nil {
		return false, false, err
	}
	queued, err = s.readsToSettle(ctx, id)
	return pending, queued, err
}

func (p pendingConversation) conversation() Conversation {
	return Conversation{ID: p.id, WorkspaceID: p.workspace, Owner: Person{ID: p.owner}, viewer: p.owner, agentID: p.agent}
}

func (s *Service) countUnreadable(ctx context.Context, rt Runtime, p pendingConversation, broken *UnreadableHistory) error {
	if broken.Conversation != p.id {
		return nil
	}
	if !broken.certain() {
		if readable, err := s.readsAnother(ctx, rt, p.id); err != nil || !readable {
			return err
		}
	}
	pending, _, err := s.stillToClassify(ctx, p.id)
	if err != nil {
		return err
	}
	s.historyMu.Lock()
	s.unreadable[p.id]++
	passes := s.unreadable[p.id]
	s.historyMu.Unlock()
	if passes < maxUnreadable {
		if passes == 1 && pending {
			slog.WarnContext(ctx, "conversations: a conversation's history can't be read, so nobody else can read it yet", "conversation", p.id, "err", broken)
		}
		return nil
	}
	if err := s.recordReadsProof(ctx, p.id, unproven); err != nil {
		return err
	}
	if pending {
		if err := s.recordVerdict(ctx, p.conversation(), legacyVerdict{first: 1, affected: true}); err != nil {
			return err
		}
	}
	s.historyMu.Lock()
	delete(s.unreadable, p.id)
	s.historyMu.Unlock()
	if !pending {
		slog.WarnContext(ctx, "conversations: a conversation's history can't be read, so whether its agent read the owner's private space stays unknown", "conversation", p.id, "err", broken)
		return nil
	}
	slog.WarnContext(ctx, "conversations: a conversation whose history can't be read is now only for its owner", "conversation", p.id, "passes", passes, "err", broken)
	return nil
}

func (s *Service) readsAnother(ctx context.Context, rt Runtime, id int64) (bool, error) {
	others, err := s.otherConversations(ctx, id)
	if err != nil {
		return false, err
	}
	for _, c := range others {
		_, _, err := s.exportPageOf(ctx, rt, c, 0)
		if err == nil {
			return true, nil
		}
		if broken := (*UnreadableHistory)(nil); !errors.As(err, &broken) {
			return false, err
		}
	}
	return false, nil
}

func (s *Service) otherConversations(ctx context.Context, id int64) ([]Conversation, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, agent_id FROM conversations WHERE id <> ? ORDER BY id DESC LIMIT ?`, id, readableProbes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		if err := rows.Scan(&c.ID, &c.agentID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
