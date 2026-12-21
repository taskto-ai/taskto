package starterpacks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/secretscan"
)

type failingDocs struct {
	Docs
	err error
}

func (d failingDocs) Put(context.Context, access.Space, string, []byte, string, knowledge.Author, string) (knowledge.Result, error) {
	return knowledge.Result{}, d.err
}

func (w *world) running() int64 {
	return w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`)
}

func (w *world) crashAfterTheClaim() {
	w.t.Helper()
	boom := errors.New("crash after the write")
	w.svc.afterWrite = func(Item) error { return boom }
	if _, err := w.run(w.ann, w.ws, withGlossary...); !errors.Is(err, boom) {
		w.t.Fatalf("err = %v", err)
	}
	w.svc.afterWrite = nil
	if w.running() != 1 {
		w.t.Fatal("the crash left no running application")
	}
}

func (w *world) secondAdmin() int64 {
	w.t.Helper()
	dan := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('dan@example.com', 'Dan', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, dan)
	return dan
}

func (w *world) detail(row map[string]any, key string) float64 {
	w.t.Helper()
	v, _ := row["details"].(map[string]any)[key].(float64)
	return v
}

func twoSpacePack(t *testing.T) Pack {
	t.Helper()
	two := bundled(t, "team-basics")
	ops := two.Spaces[0]
	ops.Key, ops.Name = "ops", Text{EN: "Operations", PTBR: "Operações"}
	ops.Boards = []Board{{Key: "ops-board", Name: Text{EN: "Ops board", PTBR: "Quadro de operações"}}}
	ops.Glossary, ops.Apps = nil, nil
	two.Spaces = append(slices.Clone(two.Spaces), ops)
	return two
}

func TestGlossaryIsNotWrittenToASpaceOfAnotherGenerationAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	var id, was int64
	w.svc.afterCommit = func() error {
		id = w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
		was = w.scalar(`SELECT generation FROM spaces WHERE id = ?`, id)
		w.exec(`DELETE FROM spaces WHERE id = ?`, id)
		w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team')`, id, w.ws)
		w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, id, w.ann)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if now := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, id); now == was {
		t.Fatalf("the space kept generation %d", now)
	}
	if got := r.state(t, "team:glossary"); got.State != StateRefused || got.Reason != ReasonNotWritable {
		t.Errorf("glossary = %+v", got)
	}
	if _, err := s.Metadata(context.Background(), w.access(id), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 {
		t.Errorf("a file or a row: %v", err)
	}
}

func TestAnApplyThatMakesNothingRecordsNoEvent(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	space, gen := w.space(w.ws, "Team", w.ann)
	w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, space, gen)
	w.svc.afterCommit = func() error {
		w.writeAsAdmin(s, w.access(space), GlossaryFile, "My own terms\n")
		return nil
	}
	r := w.mustRun(w.ann, w.ws, "team:glossary")
	if got := r.state(t, "team:glossary").State; got != StateSkippedExists || r.Created != 0 {
		t.Fatalf("result = %+v", r)
	}
	if n := len(w.auditRows("starter_pack_applied")); n != 0 {
		t.Errorf("%d events for an apply that made nothing", n)
	}
	if w.running() != 0 || w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'finished' AND glossaries = 0 AND spaces = 0 AND boards = 0 AND started_at <> '2026-12-20T09:00:00.000Z'`) != 1 {
		t.Error("the application was not settled with zero counts")
	}
}

func TestTwoAdminsApplyingAGlossaryAtOnceWriteItOnce(t *testing.T) {
	for name, hook := range map[string]string{"before the first writes": "afterCommit", "after the first wrote": "afterWrite"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.store()
			dan := w.secondAdmin()
			var nested Result
			var nestedErr error
			started := false
			nestedRun := func() {
				if started {
					return
				}
				started = true
				w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws), dan)
				nested, nestedErr = w.run(dan, w.ws, withGlossary...)
			}
			if hook == "afterCommit" {
				w.svc.afterCommit = func() error { nestedRun(); return nil }
			} else {
				w.svc.afterWrite = func(Item) error { nestedRun(); return nil }
			}
			first := w.mustRun(w.ann, w.ws, withGlossary...)
			if nestedErr != nil {
				t.Fatal(nestedErr)
			}
			created := 0
			for _, r := range []Result{first, nested} {
				switch got := r.state(t, "team:glossary").State; got {
				case StateCreated:
					created++
				case StateSkippedExists:
				default:
					t.Errorf("a glossary is %s", got)
				}
			}
			if created != 1 {
				t.Errorf("%d applies wrote the glossary", created)
			}
			sp := w.spaceOf("team")
			if got, err := read(t, s, sp, GlossaryFile); err != nil || got != glossaryText(t, LocaleEN) {
				t.Errorf("file = %q, %v", got, err)
			}
			if n := commits(t, s, sp); n != 1 {
				t.Errorf("%d commits", n)
			}
			if n := w.glossaryRows(); n != 1 {
				t.Errorf("%d ledger rows", n)
			}
			if w.running() != 0 {
				t.Error("an application is still running")
			}
			wantEvents := map[string]int{"before the first writes": 2, "after the first wrote": 1}[name]
			if n := len(w.auditRows("starter_pack_applied")); n != wantEvents {
				t.Errorf("%d events, want %d", n, wantEvents)
			}
		})
	}
}

func TestSettleDoesNotInsertALedgerRowThatAlreadyExists(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.svc.afterWrite = func(Item) error {
		w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team:glossary", KindGlossary,
			w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws),
			w.scalar(`SELECT generation FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws))
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary").State; got != StateApplied {
		t.Errorf("glossary = %s", got)
	}
	if n := w.glossaryRows(); n != 1 || w.running() != 0 {
		t.Errorf("%d ledger rows, %d running", n, w.running())
	}
	if n := commits(t, s, w.spaceOf("team")); n != 1 {
		t.Errorf("%d commits", n)
	}
}

func TestARunningApplicationIsEndedByTheNextApplyWhateverItSelects(t *testing.T) {
	t.Run("an apply that makes nothing", func(t *testing.T) {
		w := newWorld(t)
		s := w.store()
		w.crashAfterTheClaim()
		r := w.mustRun(w.ann, w.ws, spaceAndBoard...)
		if r.Created != 0 || r.AppliedBefore != 2 {
			t.Fatalf("result = %+v", r)
		}
		rows := w.auditRows("starter_pack_applied")
		if len(rows) != 1 || rows[0]["actor"] != w.ann || w.detail(rows[0], "created") != 2 {
			t.Errorf("events = %v", rows)
		}
		if w.running() != 0 {
			t.Error("the crashed application is still running")
		}
		if _, err := s.Metadata(context.Background(), w.spaceOf("team"), GlossaryFile); err != nil {
			t.Errorf("the glossary is gone: %v", err)
		}
		before := w.tables()
		w.mustRun(w.ann, w.ws, spaceAndBoard...)
		w.same(before)
		if n := len(w.auditRows("starter_pack_applied")); n != 1 {
			t.Errorf("%d events after a repeat", n)
		}
	})
	t.Run("an apply that makes something else and does not select the glossary", func(t *testing.T) {
		w := newWorld(t)
		w.store()
		w.svc.pack = func(string) (Pack, bool, error) { return twoSpacePack(t), true, nil }
		w.crashAfterTheClaim()
		r := w.mustRun(w.ann, w.ws, "ops", "ops-board")
		if r.Created != 2 {
			t.Fatalf("result = %+v", r)
		}
		rows := w.auditRows("starter_pack_applied")
		if len(rows) != 2 {
			t.Fatalf("%d events, want the crashed apply's and this one's", len(rows))
		}
		counts := []float64{w.detail(rows[0], "created"), w.detail(rows[1], "created")}
		slices.Sort(counts)
		if !slices.Equal(counts, []float64{2, 2}) {
			t.Errorf("counts = %v", counts)
		}
		if w.running() != 0 {
			t.Error("the crashed application is still running")
		}
		if got := w.preview(w.ann, w.ws, withGlossary...).item(t, "team:glossary").State; got != StateSkippedExists {
			t.Errorf("a glossary nobody is left to adopt is %s", got)
		}
	})
	t.Run("an application of another language", func(t *testing.T) {
		w := newWorld(t)
		w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, spaces, boards)
			VALUES (?, 'team-basics', 1, 'pt-BR', ?, 'running', '2026-12-20T09:00:00.000Z', 1, 0)`, w.ws, w.ann)
		w.mustRun(w.ann, w.ws, spaceAndBoard...)
		if w.running() != 0 || len(w.auditRows("starter_pack_applied")) != 2 {
			t.Errorf("%d running, %d events", w.running(), len(w.auditRows("starter_pack_applied")))
		}
	})
	t.Run("another workspace's and one that is held", func(t *testing.T) {
		w := newWorld(t)
		w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, spaces)
			VALUES (?, 'team-basics', 1, 'en', ?, 'running', '2026-12-20T09:00:00.000Z', 1)`, w.other, w.carl)
		held := w.scalar(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, spaces)
			VALUES (?, 'team-basics', 1, 'en', ?, 'running', '2026-12-20T09:00:00.000Z', 1) RETURNING id`, w.ws, w.ann)
		w.svc.hold(held, true)
		w.mustRun(w.ann, w.ws, spaceAndBoard...)
		if w.running() != 2 || len(w.auditRows("starter_pack_applied")) != 1 {
			t.Errorf("%d running, %d events", w.running(), len(w.auditRows("starter_pack_applied")))
		}
	})
	t.Run("a refused apply", func(t *testing.T) {
		w := newWorld(t)
		w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at, spaces)
			VALUES (?, 'team-basics', 1, 'en', ?, 'running', '2026-12-20T09:00:00.000Z', 1)`, w.ws, w.ann)
		digest := w.preview(w.ann, w.ws, spaceAndBoard...).Digest
		if _, err := w.svc.Apply(context.Background(), w.bob, w.ws, "team-basics", LocaleEN, spaceAndBoard, digest); err == nil {
			t.Fatal("a member applied")
		}
		if _, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, spaceAndBoard, "stale"); err == nil {
			t.Fatal("a stale digest applied")
		}
		if w.running() != 1 || len(w.auditRows("starter_pack_applied")) != 0 {
			t.Errorf("%d running, %d events", w.running(), len(w.auditRows("starter_pack_applied")))
		}
	})
}

func TestAnEndedApplicationWithNoApplierIsRecordedWithNoActor(t *testing.T) {
	w := newWorld(t)
	w.store()
	w.crashAfterTheClaim()
	w.exec(`UPDATE starter_pack_applications SET applied_by = NULL WHERE state = 'running'`)
	ctx := audit.WithActor(context.Background(), w.ann)
	plan, err := w.svc.Preview(ctx, w.ann, w.ws, "team-basics", LocaleEN, withGlossary)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Apply(ctx, w.ann, w.ws, "team-basics", LocaleEN, withGlossary, plan.Digest); err != nil {
		t.Fatal(err)
	}
	var actors []int64
	for _, row := range w.auditRows("starter_pack_applied") {
		actors = append(actors, row["actor"].(int64))
	}
	slices.Sort(actors)
	if !slices.Equal(actors, []int64{0, w.ann}) {
		t.Errorf("actors = %v: the ended application belongs to no one, this apply to the admin", actors)
	}
}

func TestGlossaryIsRefusedWhenTheAdminIsNoLongerAnAdminAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.svc.afterCommit = func() error {
		w.exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary"); got.State != StateRefused || got.Reason != ReasonNotWritable {
		t.Errorf("glossary = %+v", got)
	}
	if r.state(t, "team").State != StateCreated {
		t.Errorf("the claimed space = %+v", r)
	}
	if _, err := s.Metadata(context.Background(), w.spaceOf("team"), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 || w.running() != 0 {
		t.Errorf("a file, a row or a running application: %v", err)
	}
}

func TestGlossaryIsRefusedWhenTheWorkspaceIsSuspendedAfterTheClaim(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.svc.afterCommit = func() error {
		w.exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
			SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, w.ws)
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary"); got.State != StateRefused || got.Reason != ReasonWorkspaceClosing {
		t.Errorf("glossary = %+v", got)
	}
	w.exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z'`)
	sp := w.spaceOf("team")
	if _, err := s.Metadata(context.Background(), sp, GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 || w.running() != 0 {
		t.Errorf("a file, a row or a running application: %v", err)
	}
}

func TestAnUnexpectedFailureOfTheWriteIsReportedAndTheApplicationIsSettled(t *testing.T) {
	cases := map[string]struct {
		err    error
		reason Reason
		code   apierr.Code
	}{
		"git I/O":           {errors.New("write .git: input/output error"), ReasonWriteFailed, ""},
		"quota unavailable": {&quota.UnavailableError{Err: errors.New("walk")}, ReasonWriteFailed, apierr.CodeQuotaUnavailable},
		"account disabled":  {access.ErrDisabled, ReasonNotWritable, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.svc.docs = failingDocs{Docs: w.store(), err: c.err}
			r, err := w.run(w.ann, w.ws, withGlossary...)
			if err != nil {
				t.Fatalf("the apply failed: %v", err)
			}
			if got := r.state(t, "team:glossary"); got.State != StateRefused || got.Reason != c.reason || got.Code != c.code {
				t.Errorf("glossary = %+v", got)
			}
			if r.Created != 2 || r.Refused != 1 || w.running() != 0 || w.glossaryRows() != 0 {
				t.Errorf("result = %+v, %d running, %d rows", r, w.running(), w.glossaryRows())
			}
			rows := w.auditRows("starter_pack_applied")
			if len(rows) != 1 || w.detail(rows[0], "created") != 2 || w.detail(rows[0], "refused") != 1 {
				t.Errorf("events = %v", rows)
			}
		})
	}
}

func TestAGlossaryWrittenWithAWarningReportsTheFindings(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return secretscan.Warn, nil })
	p := bundled(t, "team-basics")
	p.Spaces = slices.Clone(p.Spaces)
	leaky := "- Standup\n- ghp_" + strings.Repeat("a1", 18) + "\n"
	p.Spaces[0].Glossary = &Text{EN: leaky, PTBR: leaky}
	w.svc.pack = func(string) (Pack, bool, error) { return p, true, nil }
	got := w.mustRun(w.ann, w.ws, withGlossary...).state(t, "team:glossary")
	if got.State != StateCreated || len(got.SecretFindings) != 1 || got.SecretFindings[0].Line != 2 {
		t.Fatalf("glossary = %+v", got)
	}
	if text, err := read(t, s, w.spaceOf("team"), GlossaryFile); err != nil || text != leaky {
		t.Errorf("file = %q, %v", text, err)
	}
}
