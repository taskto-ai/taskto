package access

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
)

func (w *world) setOffline(s Space, on bool) {
	w.e.t.Helper()
	if _, err := w.e.db.Exec(`UPDATE spaces SET offline_downloads = ? WHERE id = ?`, on, s.ID); err != nil {
		w.e.t.Fatal(err)
	}
}

func TestAComputerTurnIsRefusedASpaceKeptOffDevicesByEveryCheck(t *testing.T) {
	w := newWorld(t)
	plain := context.Background()
	computer := ForComputerTurn(plain)
	w.setOffline(w.shared, false)

	for _, who := range []*user{w.alice, w.bob} {
		if _, err := w.e.c.Check(plain, who.id, w.shared.ID); err != nil {
			t.Fatalf("Check off a computer: %v", err)
		}
		if _, err := w.e.c.Check(computer, who.id, w.shared.ID); !errors.Is(err, ErrKeptOffComputers) {
			t.Fatalf("Check on a computer = %v, want ErrKeptOffComputers", err)
		}
		if _, err := w.e.c.CheckWith(computer, who.id, w.shared.ID, `1`, ``, nil, new(int)); !errors.Is(err, ErrKeptOffComputers) {
			t.Fatalf("CheckWith on a computer = %v, want ErrKeptOffComputers", err)
		}
		read, err := w.e.c.CanRead(computer, who.id, w.shared.ID)
		if err != nil || read {
			t.Fatalf("CanRead on a computer = %v, %v, want false", read, err)
		}
		write, err := w.e.c.CanWrite(computer, who.id, w.shared.ID)
		if err != nil || (write && who == w.bob) {
			t.Fatalf("CanWrite on a computer = %v, %v", write, err)
		}
		if want, err := w.e.c.CanRead(plain, who.id, w.shared.ID); err != nil || !want {
			t.Fatalf("CanRead off a computer = %v, %v, want true", want, err)
		}
		tx, err := w.e.db.BeginTx(plain, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		_, txErr := w.e.c.CheckTx(computer, tx, who.id, w.shared.ID)
		_, memberErr := w.e.c.CheckMemberTx(computer, tx, who.id, w.shared.ID)
		_ = tx.Rollback()
		if !errors.Is(txErr, ErrKeptOffComputers) || !errors.Is(memberErr, ErrKeptOffComputers) {
			t.Fatalf("CheckTx, CheckMemberTx on a computer = %v, %v", txErr, memberErr)
		}
	}

	onComputer, err := w.e.c.Readable(computer, w.alice.id, w.ws)
	if err != nil || len(onComputer) != 2 {
		t.Fatalf("Readable on a computer = %+v, %v", onComputer, err)
	}
	for _, s := range onComputer {
		if s.ID == w.shared.ID {
			t.Fatalf("Readable on a computer lists the space kept off devices: %+v", onComputer)
		}
	}
	offComputer, err := w.e.c.Readable(plain, w.alice.id, w.ws)
	if err != nil || len(offComputer) != len(onComputer)+1 {
		t.Fatalf("Readable off a computer = %+v, %v", offComputer, err)
	}
	manageable, err := w.e.c.Manageable(computer, w.owner.id, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range manageable {
		if s.ID == w.shared.ID {
			t.Fatalf("Manageable on a computer lists the space kept off devices")
		}
	}
}

func TestAComputerTurnNeverLearnsOfASpaceItsUserCannotRead(t *testing.T) {
	w := newWorld(t)
	computer := ForComputerTurn(context.Background())
	w.setOffline(w.shared, false)
	w.setOffline(w.alicePrivate, false)
	for name, c := range map[string]struct {
		who   *user
		space Space
	}{
		"a workspace member outside the space": {w.mallory, w.shared},
		"another member's private space":       {w.bob, w.alicePrivate},
		"an admin, another member's private":   {w.owner, w.alicePrivate},
		"another workspace's space":            {w.alice, w.otherShared},
		"a space that does not exist":          {w.owner, Space{ID: 9999}},
	} {
		if _, err := w.e.c.Check(computer, c.who.id, c.space.ID); !errors.Is(err, ErrNotFound) || errors.Is(err, ErrKeptOffComputers) {
			t.Errorf("%s: Check = %v, want only ErrNotFound", name, err)
		}
	}
}

func TestAComputerTurnReadsASpaceWithOfflineDownloadsOnAndOneContextCanFlipBack(t *testing.T) {
	w := newWorld(t)
	computer := ForComputerTurn(context.Background())
	for _, off := range []bool{false, true, false} {
		w.setOffline(w.shared, !off)
		_, err := w.e.c.Check(computer, w.alice.id, w.shared.ID)
		if off != errors.Is(err, ErrKeptOffComputers) || (!off && err != nil) {
			t.Fatalf("offline downloads off=%v: Check = %v", off, err)
		}
	}
}

func TestTheRefusalForAComputerIsAnAPIErrorWithItsCode(t *testing.T) {
	if ErrKeptOffComputers.Status != http.StatusForbidden || ErrKeptOffComputers.Code != "space_kept_off_computers" {
		t.Fatalf("%+v", ErrKeptOffComputers)
	}
}
