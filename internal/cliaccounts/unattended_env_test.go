//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/unattended"
)

type errandKind struct{}

func (errandKind) Name() string { return "errand" }

func (errandKind) Find(ctx context.Context, tx *sql.Tx, conversation int64, inputs []int64) (unattended.Work, bool, error) {
	for _, input := range inputs {
		w := unattended.Work{Item: strconv.FormatInt(input, 10)}
		err := tx.QueryRowContext(ctx, `SELECT c.workspace_id, c.owner_id, 'claude', 'default', e.account, e.login, e.tools
			FROM errands e JOIN conversations c ON c.id = e.conversation_id WHERE e.id = ? AND e.conversation_id = ?`, input, conversation).
			Scan(&w.Workspace, &w.User, &w.CLI, &w.Model, &w.Account, &w.Login, &w.Tools)
		if err == nil {
			return w, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return unattended.Work{}, false, err
		}
	}
	return unattended.Work{}, false, nil
}

func (errandKind) Allowed(ctx context.Context, tx *sql.Tx, w unattended.Work) error {
	var allowed bool
	if err := tx.QueryRowContext(ctx, `SELECT allowed FROM errands WHERE id = ?`, w.Item).Scan(&allowed); err != nil {
		return err
	}
	if !allowed {
		return unattended.Refuse("errand_over", "this errand is over")
	}
	return nil
}

func (errandKind) Ended(ctx context.Context, tx *sql.Tx, w unattended.Work, end unattended.End) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO errand_ends (errand, turn, ran, reason, status) VALUES (?, ?, ?, ?, ?)`, w.Item, end.Turn, end.MayHaveRun, end.Reason, end.Status)
	return err
}

type filesKind struct {
	errandKind
	files bool
}

func (k filesKind) Find(ctx context.Context, tx *sql.Tx, conversation int64, inputs []int64) (unattended.Work, bool, error) {
	w, found, err := k.errandKind.Find(ctx, tx, conversation, inputs)
	w.Files = k.files
	return w, found, err
}

type relayWorker struct {
	Worker
	mu        sync.Mutex
	onStart   func()
	onBegin   func()
	onAllow   func()
	onFind    func()
	onEnd     func()
	eachAllow func()
	eachKnown func(ctx context.Context)
	eachAsked func() error
	noMark    bool
	keepsWeb  bool
	gone      bool
	lostTold  bool
	lostHow   error
	lostSays  int
	begun     []int
	refuses   bool
	unknown   string
	stops     []string
	starts    int
}

func (r *relayWorker) hook(pick func() *func()) {
	r.mu.Lock()
	at := pick()
	run := *at
	*at = nil
	r.mu.Unlock()
	if run != nil {
		run()
	}
}

func put[T any](r *relayWorker, field *T, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	*field = v
}

func get[T any](r *relayWorker, field *T) T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return *field
}

func (r *relayWorker) unreachable(gone bool) { put(r, &r.gone, gone) }

func (r *relayWorker) forget(id string) { put(r, &r.unknown, id) }

func (r *relayWorker) out() error {
	if get(r, &r.gone) {
		return cliworker.ErrUnreachable
	}
	return nil
}

func (r *relayWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	r.hook(func() *func() { return &r.onStart })
	if err := r.out(); err != nil {
		return nil, false, err
	}
	if get(r, &r.refuses) {
		return nil, false, errors.New("no room")
	}
	t, attached, err := r.Worker.StartTurn(spec)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts++
	if r.lostTold && err == nil {
		if r.lostHow != nil {
			return nil, false, r.lostHow
		}
		r.gone = true
		return nil, false, cliworker.ErrUnreachable
	}
	return relayTurn{Turn: t, r: r}, attached, err
}

func (r *relayWorker) FindTurn(a cliowner.Account, id string) (Turn, error) {
	r.hook(func() *func() { return &r.onFind })
	if err := r.out(); err != nil {
		return nil, err
	}
	if get(r, &r.unknown) == id {
		return nil, cliworker.ErrNotFound
	}
	if strings.HasPrefix(id, "stuck") {
		return nil, cliworker.ErrUnreachable
	}
	t, err := r.Worker.FindTurn(a, id)
	if err != nil {
		return nil, err
	}
	return relayTurn{Turn: t, r: r}, nil
}

func (r *relayWorker) StopTurn(a cliowner.Account, id string) error {
	if err := r.out(); err != nil {
		return err
	}
	return r.Worker.StopTurn(a, id)
}

func (r *relayWorker) EndTurn(ctx context.Context, a cliowner.Account, id string) (cliworker.TurnEnd, error) {
	if err := r.out(); err != nil {
		return cliworker.TurnEnd{}, err
	}
	if strings.HasPrefix(id, "stuck") {
		return cliworker.TurnEnd{}, cliworker.ErrUnreachable
	}
	r.mu.Lock()
	r.stops = append(r.stops, id)
	onEnd := r.onEnd
	r.mu.Unlock()
	if onEnd != nil {
		onEnd()
	}
	return r.Worker.EndTurn(ctx, a, id)
}

func (r *relayWorker) KnownTurns(ctx context.Context) ([]cliworker.KnownTurn, error) {
	if each := get(r, &r.eachKnown); each != nil {
		if each(ctx); ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if err := r.out(); err != nil {
		return nil, err
	}
	return r.Worker.KnownTurns(ctx)
}

func (r *relayWorker) AvailabilityMap(context.Context) (map[cliworker.CLI]bool, error) {
	if each := get(r, &r.eachAsked); each != nil {
		if err := each(); err != nil {
			return nil, err
		}
	}
	out := map[cliworker.CLI]bool{}
	for _, cli := range cliworker.Binaries {
		out[cli] = r.Available(cli)
	}
	return out, nil
}

func (r *relayWorker) Mark(ctx context.Context) (cliworker.Mark, error) {
	if get(r, &r.noMark) {
		return cliworker.Mark{}, cliworker.ErrNotFound
	}
	if err := r.out(); err != nil {
		return cliworker.Mark{}, err
	}
	m, err := r.Worker.Mark(ctx)
	m.WebOff = m.WebOff && !get(r, &r.keepsWeb)
	return m, err
}

func (r *relayWorker) BeginTurn(ctx context.Context, a cliowner.Account, id string, launch int, m cliworker.Mark) error {
	r.hook(func() *func() { return &r.onBegin })
	if err := r.out(); err != nil {
		return err
	}
	err := r.Worker.BeginTurn(ctx, a, id, launch, m)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.begun = append(r.begun, launch)
	if r.lostSays > 0 {
		r.lostSays--
		return cliworker.ErrBadReply
	}
	return err
}

func (r *relayWorker) begins() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.begun)
}

func (r *relayWorker) AllowQuestion(ctx context.Context, a cliowner.Account, id, question string, m cliworker.Mark) error {
	r.hook(func() *func() { return &r.onAllow })
	if each := get(r, &r.eachAllow); each != nil {
		each()
	}
	return r.Worker.AllowQuestion(ctx, a, id, question, m)
}

type relayTurn struct {
	Turn
	r *relayWorker
}

func (t relayTurn) Wait(ctx context.Context, after int) ([]cliworker.Event, bool, error) {
	if err := t.r.out(); err != nil {
		return nil, false, err
	}
	return t.Turn.Wait(ctx, after)
}

type errandEnv struct {
	*turnEnv
	relay *relayWorker
	conv  int64
}

func newErrandEnv(t *testing.T, tune func(*cliworker.Config)) *errandEnv {
	t.Helper()
	return errandsOn(newTurnEnvIn(t, Container, tune))
}

func errandsOn(e *turnEnv) *errandEnv {
	e.t.Helper()
	r := &relayWorker{Worker: LocalWorker(e.worker)}
	e.swappable().use(r)
	e.owner.connect(cliworker.Claude)
	e.ws = e.secondWorkspace(e.owner)
	e.svc.SetUnattended(errandKind{})
	e.svc.holdEvery = 20 * time.Millisecond
	x := &errandEnv{turnEnv: e, relay: r, conv: e.conversation(e.owner)}
	x.sql(`CREATE TABLE errands (id INTEGER PRIMARY KEY, conversation_id INTEGER NOT NULL, account TEXT NOT NULL, login INTEGER NOT NULL, tools INTEGER NOT NULL DEFAULT 0, allowed INTEGER NOT NULL DEFAULT 1)`)
	x.sql(`CREATE TABLE errand_ends (errand TEXT PRIMARY KEY, turn TEXT NOT NULL, ran INTEGER NOT NULL, reason TEXT NOT NULL, status TEXT NOT NULL)`)
	x.errand(1)
	return x
}

func (x *errandEnv) sql(query string, args ...any) {
	x.t.Helper()
	if _, err := x.db.Exec(query, args...); err != nil {
		x.t.Fatal(err)
	}
}

func (x *errandEnv) number(query string, args ...any) int64 {
	x.t.Helper()
	var n int64
	if err := x.db.QueryRow(query, args...).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *errandEnv) account() row { return x.rowOf(x.owner.id, cliworker.Claude, 1) }

func (x *errandEnv) errand(id int64) {
	r := x.account()
	x.sql(`INSERT INTO errands (id, conversation_id, account, login) VALUES (?, ?, ?, ?)`, id, x.conv, r.selection(), r.waitLogin)
}

func (x *errandEnv) body(turn string, errand int64) turnBody {
	return turnBody{Turn: turn, CLI: "claude", Model: "default", Account: x.account().selection(), Prompt: "run it", Inputs: []int64{errand}}
}

func (x *errandEnv) id(turn string) string { return "c" + strconv.FormatInt(x.conv, 10) + "-" + turn }

func (x *errandEnv) scenario(s clitest.Scenario) {
	clitest.WriteScenario(x.t, x.dirs(x.owner.id).Config(cliworker.Claude), s)
}

func (x *errandEnv) runs() int {
	return len(turnCalls(x.t, x.dirs(x.owner.id).Config(cliworker.Claude)))
}

func (x *errandEnv) inBackground(ctx context.Context, body turnBody) chan cliworker.Event {
	ended := make(chan cliworker.Event, 1)
	ctx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, events, _ := x.postWith(ctx, x.conv, "/cli/turn", body)
		if len(events) == 0 {
			ended <- cliworker.Event{}
			return
		}
		ended <- events[len(events)-1]
	}()
	x.t.Cleanup(func() {
		cancel()
		<-finished
	})
	return ended
}

func (x *errandEnv) ends(ended chan cliworker.Event) cliworker.Event {
	x.t.Helper()
	select {
	case d := <-ended:
		return d
	case <-time.After(20 * time.Second):
		x.t.Fatal("the turn went on")
		return cliworker.Event{}
	}
}

func (x *errandEnv) question() cliworker.PermissionRequest {
	x.t.Helper()
	var asked []cliworker.PermissionRequest
	eventually(x.t, "no question came", func() bool {
		asked, _ = x.svc.Questions(context.Background(), x.owner.id, x.conv)
		return len(asked) == 1
	})
	return asked[0]
}

func (x *errandEnv) state(turn string) (state, reason string) {
	x.t.Helper()
	r, found, err := unattended.ByTurn(context.Background(), x.db, x.id(turn))
	if err != nil {
		x.t.Fatal(err)
	}
	if !found {
		return "", ""
	}
	return string(r.State), r.StopReason
}

func (x *errandEnv) endedAs() (out unattended.End, times int) {
	x.t.Helper()
	times = int(x.number(`SELECT count(*) FROM errand_ends`))
	if times == 0 {
		return out, 0
	}
	if err := x.db.QueryRow(`SELECT turn, ran, reason, status FROM errand_ends LIMIT 1`).Scan(&out.Turn, &out.MayHaveRun, &out.Reason, &out.Status); err != nil {
		x.t.Fatal(err)
	}
	return out, times
}

func (x *errandEnv) follow() error { return x.svc.FollowUnattended(context.Background()) }

func (x *errandEnv) stopped(id string) bool {
	x.relay.mu.Lock()
	defer x.relay.mu.Unlock()
	return slices.Contains(x.relay.stops, id)
}

func (x *errandEnv) withdraw() error {
	tx, err := x.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE errands SET allowed = 0`); err != nil {
		return err
	}
	if err := unattended.Stop(context.Background(), tx, unattended.Work{Kind: "errand", Item: "1"}, "errand_over"); err != nil {
		return err
	}
	return tx.Commit()
}
