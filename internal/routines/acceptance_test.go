package routines

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

func TestCodingRoutineNeedsAcceptanceBeforeEveryStart(t *testing.T) {
	w := newRunWorld(t)
	ctx := context.Background()
	r := w.create(w.bob, "Schedule")
	w.exec("UPDATE routines SET provider='cli-codex',model_id='default',cli_account='codex.1' WHERE id=?", r.ID)
	if _, err := w.svc.RunNow(ctx, w.ws, w.bob, r.ID); !errors.Is(err, ErrAcceptance) {
		t.Fatalf("run now = %v", err)
	}
	if _, err := w.svc.RunApproved(ctx, w.ws, w.bob, r.ID, r.Version); !errors.Is(err, ErrAcceptance) {
		t.Fatalf("approved request = %v", err)
	}
	assistant := auth.AssistantClient{User: w.bob, Token: auth.Token{WorkspaceID: w.ws, Assistant: &auth.AssistantGrant{Routines: true}}}
	for _, action := range []string{"activate_routine", "run_routine"} {
		if _, err := w.svc.RequestAction(ctx, assistant, action, r.ID); !errors.Is(err, ErrAcceptance) {
			t.Fatalf("%s = %v", action, err)
		}
	}
	w.at(firstDue)
	w.runDue()
	if w.scalar("SELECT count(*) FROM routine_runs") != 0 || len(w.st.starts) != 0 {
		t.Fatal("unaccepted schedule started")
	}
	if _, err := w.svc.SetEnabled(ctx, w.ws, w.ann, r.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetEnabled(ctx, w.ws, w.ann, r.ID, true); !errors.Is(err, ErrAcceptance) {
		t.Fatalf("admin resume = %v", err)
	}
}

func TestCodingAcceptanceRechecksTheOwnerAndPolicy(t *testing.T) {
	for _, change := range []string{"disabled", "removed", "policy", "login", "account", "automatic"} {
		t.Run(change, func(t *testing.T) {
			w := newRunWorld(t)
			ctx := context.Background()
			login := int64(7)
			w.svc.SetLoginCheck(func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error) {
				return login, true, nil
			})
			in := input("Morning")
			in.Model = Model{Provider: "cli-codex", ModelID: "default", Account: "codex.1"}
			r, err := w.svc.Create(ctx, w.ws, w.bob, in)
			if err != nil {
				t.Fatal(err)
			}
			w.exec("UPDATE routines SET accepted_at=created_at,accepted_by=owner_id,accepted_login=? WHERE id=?", login, r.ID)
			accepted, err := w.svc.Get(ctx, w.ws, w.bob, r.ID)
			if err != nil {
				t.Fatal(err)
			}
			verify := func() error {
				return w.svc.tx(ctx, func(tx *sql.Tx) error { return w.svc.checkAcceptance(ctx, tx, w.bob, accepted) })
			}
			if err := verify(); err != nil {
				t.Fatalf("valid acceptance = %v", err)
			}
			if _, err := w.svc.RunNow(ctx, w.ws, w.bob, r.ID); !errors.Is(err, ErrModelCLI) {
				t.Fatalf("execution not supported yet = %v", err)
			}
			switch change {
			case "disabled":
				w.exec("UPDATE users SET disabled_at=? WHERE id=?", r.CreatedAt, w.bob)
			case "removed":
				w.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", w.bob, w.ws)
			case "policy":
				w.allowOnly(w.ws, w.ann, "acme/inst")
			case "login":
				login++
			default:
				next := Model{}
				if change == "account" {
					next = in.Model
					next.Account = "codex-2.2"
				}
				edited, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Model: &next})
				if err != nil || edited.AcceptedAt != nil {
					t.Fatalf("changed account = %+v %v", edited, err)
				}
				return
			}
			if err := verify(); err == nil {
				t.Fatal("acceptance remained valid")
			}
		})
	}
}
