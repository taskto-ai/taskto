package cliworker

import (
	"context"
	"errors"
	"os/exec"
	"sort"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

var groupLiveNow = groupLive

var startPauseForTest func()

var launchPauseForTest func()

var reapPauseForTest func()

var exitPauseForTest func()

func (w *Worker) launch(cmd *exec.Cmd) error {
	if pause := launchPauseForTest; pause != nil {
		pause()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.revoked {
		return ErrRevoked
	}
	return w.startProcess(cmd)
}

func (w *Worker) startProcess(cmd *exec.Cmd) error {
	if err := cmd.Start(); err != nil {
		return err
	}
	w.processesStarted.Add(1)
	return nil
}

func expired(t *time.Timer) bool {
	select {
	case <-t.C:
		return true
	default:
		return false
	}
}

var errNoTurn = errors.New("unknown turn")

type ToolRelay interface {
	Register(execution, serverToken string) (Tools, func(), error)
}

var errNoRelay = badRequest{errors.New("this computer cannot relay taskto's tools")}

const downgradeNotice = "this computer asks before it acts on the CLI's own tools and commands, whatever the conversation allows, until its owner turns that off here"

func (w *Worker) nodeAccess(a cliowner.Account) error {
	return w.nodeAccessContext(context.Background(), a)
}

func (w *Worker) nodeAccessContext(ctx context.Context, a cliowner.Account) error {
	if w.node == nil {
		return ErrNotNode
	}
	if !a.Valid() {
		return badRequest{errors.New("invalid account")}
	}
	if err := w.node.mu.LockContext(ctx); err != nil {
		return err
	}
	defer w.node.mu.Unlock()
	return w.node.access(a)
}

func (w *Worker) StartNode(spec NodeTurnSpec) (bool, error) {
	return w.StartNodeContext(context.Background(), spec)
}

func (w *Worker) StartNodeContext(ctx context.Context, spec NodeTurnSpec) (bool, error) {
	return w.startNodeAt(ctx, time.Now(), spec)
}

func (w *Worker) startNodeAt(ctx context.Context, arrived time.Time, spec NodeTurnSpec) (bool, error) {
	ns := w.node
	if ns == nil {
		return false, ErrNotNode
	}
	a := cliowner.Account{User: spec.User, Identity: spec.Identity}
	if err := spec.Check(); err != nil || !a.Valid() {
		return false, badRequest{errors.New("invalid turn")}
	}
	if err := ns.mu.LockContext(ctx); err != nil {
		return false, err
	}
	defer ns.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := ns.access(a); err != nil && !errors.Is(err, errUnbound) {
		return false, err
	}
	if w.bin(spec.CLI) == "" {
		return false, ErrUnavailable
	}
	if ns.busy[spec.Conversation] {
		return false, ErrBusy
	}
	if key := (tombKey{spec.User, spec.ID}); ns.stoppedBefore(key) || ns.endedByPerson(key) {
		return false, ErrStopped
	}
	ttl := time.Duration(spec.TTLMillis) * time.Millisecond
	opts := turnOpts{fallback: spec.FallbackSession, deadline: arrived.Add(ttl), ttl: ttl}
	if _, running := w.Turn(spec.ID); !running {
		f, dir, err := ns.openConversation(spec.Conversation)
		if err != nil {
			return false, err
		}
		opts.work, opts.dir = f, dir
	}
	ts := spec.TurnSpec()
	if ts.Permissions == AllowAll && ns.refuse.Restricted() {
		closeFile(opts)
		return false, ErrAsksAlways
	}
	if ts.Permissions == AllowAll && !ns.allow {
		ts.Permissions, opts.notice = Ask, downgradeNotice
	}
	if pause := startPauseForTest; pause != nil {
		pause()
	}
	if err := ctx.Err(); err != nil {
		closeFile(opts)
		return false, err
	}
	opts.bind = func() error {
		if err := ns.bind(a); err != nil {
			return err
		}
		if !opts.deadline.After(time.Now()) {
			return errTimePassed
		}
		return ctx.Err()
	}
	if spec.ToolsToken != "" {
		if ns.relay == nil {
			closeFile(opts)
			return false, errNoRelay
		}
		opts.tools = func() (Tools, func(), error) { return ns.relay.Register(spec.ID, spec.ToolsToken) }
	}
	_, attached, err := w.startWith(ts, opts)
	if err != nil || attached {
		closeFile(opts)
	}
	return attached, err
}

func closeFile(o turnOpts) {
	if o.work != nil {
		_ = o.work.Close()
	}
}

func (w *Worker) StopNode(a cliowner.Account, id string) (bool, error) {
	if w.node == nil {
		return false, ErrNotNode
	}
	if !a.Valid() || !turnIDPattern.MatchString(id) {
		return false, badRequest{errors.New("invalid account or turn")}
	}
	w.node.mu.Lock()
	if err := w.node.access(a); err != nil && !errors.Is(err, errUnbound) {
		w.node.mu.Unlock()
		return false, err
	}
	t, ok := w.TurnOf(a, id)
	if !ok {
		err := w.node.tombstone(tombKey{a.User, id})
		w.node.mu.Unlock()
		return err == nil, err
	}
	w.node.mu.Unlock()
	t.stop()
	return w.reaped(t), nil
}

func (w *Worker) reaped(t *Turn) bool {
	limit := time.NewTimer(nodeStopWait)
	defer limit.Stop()
	select {
	case <-t.ended:
	case <-limit.C:
		return false
	}
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	group, probe := t.group(), groupLiveNow
	for {
		live := make(chan bool, 1)
		go func() { live <- probe(group) }()
		if p := reapPauseForTest; p != nil {
			p()
		}
		select {
		case l := <-live:
			if !l {
				return !expired(limit)
			}
		case <-limit.C:
			return false
		}
		select {
		case <-tick.C:
		case <-limit.C:
			return false
		}
	}
}

func (w *Worker) NodeTurnOf(a cliowner.Account, id string) (*Turn, error) {
	return w.NodeTurnOfContext(context.Background(), a, id)
}

func (w *Worker) NodeTurnOfContext(ctx context.Context, a cliowner.Account, id string) (*Turn, error) {
	if err := w.nodeAccessContext(ctx, a); err != nil {
		if errors.Is(err, errUnbound) {
			return nil, errNoTurn
		}
		return nil, err
	}
	t, ok := w.TurnOf(a, id)
	if !ok {
		return nil, w.noTurn(ctx, a, id)
	}
	return t, nil
}

func (w *Worker) NodeTurnList(a cliowner.Account) ([]NodeTurnSummary, error) {
	if err := w.nodeAccess(a); err != nil {
		if errors.Is(err, errUnbound) {
			return []NodeTurnSummary{}, nil
		}
		return nil, err
	}
	w.mu.Lock()
	out := []NodeTurnSummary{}
	for id, t := range w.turns {
		if t.acct.id == a.Identity && t.spec.User == a.User {
			out = append(out, NodeTurnSummary{ID: id, Over: t.Over()})
		}
	}
	w.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Over != out[j].Over {
			return !out[i].Over
		}
		return out[i].ID < out[j].ID
	})
	return out[:min(len(out), NodeMaxListed)], nil
}

func (w *Worker) NodeQuestions(a cliowner.Account, conversation int64) ([]PermissionRequest, error) {
	if err := w.nodeAccess(a); err != nil {
		if errors.Is(err, errUnbound) {
			return []PermissionRequest{}, nil
		}
		return nil, err
	}
	return w.Permissions(a, conversation), nil
}

func (w *Worker) NodeAnswerQuestion(a cliowner.Account, conversation int64, id string, allow bool) error {
	if err := w.nodeAccess(a); err != nil {
		if errors.Is(err, errUnbound) {
			return ErrNoPermission
		}
		return err
	}
	return w.Answer(a, conversation, id, allow)
}
