package unattended

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type book struct {
	t *testing.T
	d *sql.DB
}

func open(t *testing.T) *book {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	return &book{t: t, d: d}
}

func (b *book) in(step func(tx *sql.Tx) error) error {
	b.t.Helper()
	tx, err := b.d.Begin()
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := step(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *book) must(step func(tx *sql.Tx) error) {
	b.t.Helper()
	if err := b.in(step); err != nil {
		b.t.Fatal(err)
	}
}

func (b *book) state(turn string) State {
	b.t.Helper()
	r, _, err := ByTurn(context.Background(), b.d, turn)
	if err != nil {
		b.t.Fatal(err)
	}
	return r.State
}

type told struct {
	Kind
	ends []End
}

func (k *told) Ended(_ context.Context, _ *sql.Tx, _ Work, end End) error {
	k.ends = append(k.ends, end)
	return nil
}

var (
	errand = Work{Kind: "errand", Item: "1", Workspace: 1, User: 2, Conversation: 3, CLI: "claude", Model: "default", Account: "claude.1"}
	at     = time.UnixMilli(1_000_000)
)

func claim(turn string) func(tx *sql.Tx) error {
	return func(tx *sql.Tx) error {
		_, _, err := Claim(context.Background(), tx, errand, "someone", turn, "sent", at)
		return err
	}
}

func TestOneWorkItemHasOneTurnForEver(t *testing.T) {
	b, ctx := open(t), context.Background()
	b.must(claim("t1"))
	b.must(claim("t1"))
	if err := b.in(claim("t2")); !errors.Is(err, ErrUsed) {
		t.Fatalf("a second turn = %v", err)
	}
	b.must(func(tx *sql.Tx) error {
		_, err := Finish(ctx, tx, nil, "t1", Outcome{Known: true, Launched: true, Status: "ok"}, at)
		return err
	})
	if err := b.in(claim("t2")); !errors.Is(err, ErrUsed) {
		t.Fatalf("a second turn after the first ended = %v", err)
	}
	if err := b.in(func(tx *sql.Tx) error {
		return Refused(ctx, tx, nil, errand, "someone", "t2", ReasonUnavailable, "failed", at)
	}); !errors.Is(err, ErrUsed) {
		t.Fatalf("a refused second turn = %v", err)
	}
	if b.state("t2") != "" || b.state("t1") != Ended {
		t.Fatal("a refused second turn left a record")
	}
}

func TestAStopBeforeTheStartKeepsTheTurnFromStarting(t *testing.T) {
	b, ctx := open(t), context.Background()
	b.must(claim("t1"))
	b.must(func(tx *sql.Tx) error { return Stop(ctx, tx, errand, "first") })
	b.must(func(tx *sql.Tx) error { return Stop(ctx, tx, errand, "second") })
	b.must(func(tx *sql.Tx) error {
		moved, err := Start(ctx, tx, "t1")
		if moved {
			t.Error("a stopped turn started")
		}
		return err
	})
	k := &told{}
	for range 2 {
		b.must(func(tx *sql.Tx) error {
			_, err := Finish(ctx, tx, k, "t1", Outcome{Known: true, Status: "stopped"}, at)
			return err
		})
	}
	if len(k.ends) != 1 || k.ends[0] != (End{Turn: "t1", Confirmed: true, Reason: "first", Status: "stopped"}) {
		t.Fatalf("told %+v", k.ends)
	}
}

func replacing(kind, item, turn string) string {
	return `INSERT OR REPLACE INTO unattended_turns (kind, item, turn, user_id, workspace_id, conversation_id, cli, model, account, login, state, created_at)
		SELECT ` + kind + `, ` + item + `, ` + turn + `, user_id, workspace_id, conversation_id, cli, model, account, login, 'claimed', 1 FROM unattended_turns`
}

func TestARecordOnlyMovesForwardAndAnOpenOneIsKept(t *testing.T) {
	b, ctx := open(t), context.Background()
	b.must(claim("t1"))
	b.must(func(tx *sql.Tx) error {
		moved, err := Start(ctx, tx, "t1")
		if moved {
			t.Error("a turn started before its offer was saved")
		}
		return err
	})
	for _, o := range []struct {
		launch int
		want   bool
	}{{2, false}, {0, false}, {1, true}, {1, false}, {3, false}, {2, true}, {1, false}, {2, false}} {
		if offered, err := Offer(ctx, b.d, "t1", o.launch); err != nil || offered != o.want {
			t.Fatalf("launch %d = %v, %v", o.launch, offered, err)
		}
	}
	b.must(func(tx *sql.Tx) error { _, err := Start(ctx, tx, "t1"); return err })
	for _, query := range []string{
		`UPDATE unattended_turns SET state = 'claimed'`,
		`UPDATE unattended_turns SET turn = 't2'`,
		`UPDATE unattended_turns SET item = '2'`,
		`UPDATE unattended_turns SET launches = 0`,
		`DELETE FROM unattended_turns`,
		`INSERT OR REPLACE INTO unattended_turns SELECT * FROM unattended_turns`,
		replacing("kind", "item", "'t2'"),
		replacing("'other'", "'9'", "turn"),
	} {
		if _, err := b.d.Exec(query); err == nil {
			t.Errorf("%s went through", query)
		}
	}
	b.must(func(tx *sql.Tx) error { return StopTurn(ctx, tx, "t1", "over") })
	if _, err := b.d.Exec(`UPDATE unattended_turns SET stop_reason = ''`); err == nil {
		t.Error("an owed stop was taken back")
	}
	if offered, err := Offer(ctx, b.d, "t1", 3); err != nil || offered {
		t.Fatalf("a launch was authorized after the stop: %v, %v", offered, err)
	}
	if err := Sweep(ctx, b.d); err != nil || b.state("t1") != Started {
		t.Fatalf("the sweep took an open record: %v", err)
	}
	b.must(func(tx *sql.Tx) error {
		_, err := Finish(ctx, tx, nil, "t1", Outcome{Known: true, Launched: true, Status: "ok"}, at)
		return err
	})
	if _, err := b.d.Exec(`UPDATE unattended_turns SET state = 'started', ended_at = NULL`); err == nil {
		t.Error("an ended turn was opened again")
	}
	if err := Sweep(ctx, b.d); err != nil || b.state("t1") != "" {
		t.Fatalf("the sweep kept the record of a conversation that is gone: %v", err)
	}
}

func TestAnOpenTurnOrWaitOfARunIsNeverReplacedAndWhatItStandsForNeverChanges(t *testing.T) {
	b, ctx := open(t), context.Background()
	run := errand
	run.Kind = "routine"
	b.must(func(tx *sql.Tx) error { return Wait(ctx, tx, run, "someone", at) })
	err := b.in(func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, replacing(`kind`, `'2'`, `'t2'`))
		return err
	})
	if err == nil || b.state(WaitTurn("routine", "1")) != Claimed {
		t.Fatalf("an open wait was replaced: %v", err)
	}
	for _, change := range []string{
		`UPDATE unattended_turns SET waits = 0`,
		`UPDATE unattended_turns SET continues = 1`,
		`UPDATE unattended_turns SET after_wait = 'another'`,
		`UPDATE unattended_turns SET conversation_id = 9`,
	} {
		if err := b.in(func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, change)
			return err
		}); err == nil {
			t.Fatalf("%s was saved", change)
		}
	}
	b.must(func(tx *sql.Tx) error { return Stop(ctx, tx, run, "over") })
	b.must(func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, replacing(`kind`, `'2'`, `'t2'`))
		return err
	})
}

func TestAnEndedWaitCanBeMadeAgainAndAnEndedAttemptCannot(t *testing.T) {
	b, ctx := open(t), context.Background()
	run := errand
	run.Kind = "routine"
	wait := func(tx *sql.Tx) error { return Wait(ctx, tx, run, "someone", at) }
	b.must(wait)
	turn := WaitTurn("routine", "1")
	again := func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM unattended_turns WHERE turn = ? AND waits = 1`, turn); err != nil {
			return err
		}
		return wait(tx)
	}
	if err := b.in(again); err == nil {
		t.Fatal("an open wait was made again")
	}
	b.must(func(tx *sql.Tx) error { return Stop(ctx, tx, run, "refused") })
	b.must(again)
	if b.state(turn) != Claimed {
		t.Fatal("the wait was not made again")
	}
	b.must(func(tx *sql.Tx) error { return Stop(ctx, tx, run, "over") })
	attempt := run
	attempt.Item = "1:2"
	claim := func(turn string) func(tx *sql.Tx) error {
		return func(tx *sql.Tx) error {
			_, _, err := Claim(ctx, tx, attempt, "someone", turn, "sent", at)
			return err
		}
	}
	b.must(claim("t1"))
	b.must(func(tx *sql.Tx) error {
		_, err := Finish(ctx, tx, nil, "t1", Outcome{}, at)
		return err
	})
	if err := b.in(claim("t2")); !errors.Is(err, ErrUsed) {
		t.Fatalf("an ended attempt was claimed again: %v", err)
	}
	if err := b.in(func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, replacing(`kind`, `'1:2'`, `'t2'`)+` WHERE turn = 't1'`)
		return err
	}); err == nil || b.state("t1") != Ended {
		t.Fatalf("an ended attempt was replaced: %v", err)
	}
}
