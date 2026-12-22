package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestTheCommitHookFinishesWhenTheCallersContextEndsDuringIt(t *testing.T) {
	ctx := context.Background()
	var errs []error
	var written int64
	cancelCaller := func() {}
	hook := func(hctx context.Context, c TxConn) error {
		cancelCaller()
		errs = append(errs, hctx.Err())
		n, err := c.Exec(`INSERT INTO hooked (n) VALUES (1)`)
		written += n
		return err
	}
	d, err := OpenServer(ctx, filepath.Join(t.TempDir(), FileName), nil, hook)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE hooked (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		txCtx, cancel := context.WithCancel(ctx)
		cancelCaller = cancel
		tx, err := d.BeginTx(txCtx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO hooked (n) VALUES (0)`); err != nil {
			t.Fatal(err)
		}
		_ = tx.Commit()
		cancelCaller = func() {}
	}
	for _, err := range errs {
		if err != nil {
			t.Fatalf("the hook saw the caller's context end: %v", err)
		}
	}
	if written != 20 {
		t.Fatalf("the hook's statements wrote %d rows of 20", written)
	}
	var changes, hooked int64
	if err := d.QueryRow(`SELECT count(*) FILTER (WHERE n = 0), count(*) FILTER (WHERE n = 1) FROM hooked`).Scan(&changes, &hooked); err != nil {
		t.Fatal(err)
	}
	if changes != hooked {
		t.Fatalf("%d changes committed with %d of their hook's rows", changes, hooked)
	}
}
