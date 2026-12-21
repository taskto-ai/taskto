package starterpacks

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/dictation"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/secretscan"
)

var withGlossary = []string{"team", "team-tasks", "team:glossary"}

func (w *world) store() *knowledge.Store {
	s := knowledge.New(w.t.TempDir(), knowledge.Options{})
	w.svc.docs = s
	return s
}

func (w *world) spaceOf(key string) access.Space {
	w.t.Helper()
	id := w.scalar(`SELECT object_id FROM starter_pack_items WHERE workspace_id = ? AND item_key = ?`, w.ws, key)
	return w.access(id)
}

func (w *world) access(id int64) access.Space {
	w.t.Helper()
	sp, err := w.svc.access.Check(context.Background(), w.ann, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return sp
}

func glossaryText(t *testing.T, locale string) string {
	t.Helper()
	text, _ := bundled(t, "team-basics").Spaces[0].Glossary.In(locale)
	return text
}

func read(t *testing.T, s *knowledge.Store, sp access.Space, name string) (string, error) {
	t.Helper()
	doc, err := s.Read(context.Background(), sp, name, "")
	return string(doc.Content), err
}

func commits(t *testing.T, s *knowledge.Store, sp access.Space) int {
	t.Helper()
	h, err := s.History(context.Background(), sp, "", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	return len(h.Commits)
}

func (w *world) writeAsAdmin(s *knowledge.Store, sp access.Space, name, text string) {
	w.t.Helper()
	if _, err := s.Put(context.Background(), sp, name, []byte(text), "", knowledge.Author{Name: "Ann", Email: "ann@example.com"}, "Write"); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) glossaryRows() int64 {
	return w.scalar(`SELECT count(*) FROM starter_pack_items WHERE workspace_id = ? AND kind = 'glossary'`, w.ws)
}

func TestApplyWritesTheGlossaryThroughTheKnowledgeBaseWithTheAdminAsAuthor(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary"); got.State != StateCreated || r.Created != 3 {
		t.Fatalf("result = %+v", r)
	}
	sp := w.spaceOf("team")
	if got, err := read(t, s, sp, GlossaryFile); err != nil || got != glossaryText(t, LocaleEN) {
		t.Fatalf("file = %q, %v", got, err)
	}
	h, err := s.History(context.Background(), sp, GlossaryFile, "", 10)
	if err != nil || len(h.Commits) != 1 || h.Commits[0].Message != GlossaryMessage || h.Commits[0].Author.Name != "Ann" {
		t.Fatalf("history = %+v, %v", h, err)
	}
	if n := w.glossaryRows(); n != 1 {
		t.Errorf("%d ledger rows", n)
	}
	if n := w.scalar(`SELECT glossaries FROM starter_pack_applications`); n != 1 {
		t.Errorf("glossaries = %d", n)
	}
}

func TestGlossaryApplyIsIdempotent(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.mustRun(w.ann, w.ws, withGlossary...)
	sp := w.spaceOf("team")
	before, tables := commits(t, s, sp), w.tables()
	again := w.mustRun(w.ann, w.ws, withGlossary...)
	if again.Created != 0 || again.state(t, "team:glossary").State != StateApplied {
		t.Fatalf("second apply = %+v", again)
	}
	if got := commits(t, s, sp); got != before {
		t.Errorf("%d commits, then %d", before, got)
	}
	w.same(tables)
}

func TestApplyNeverOverwritesAGlossary(t *testing.T) {
	for name, text := range map[string]string{"edited": "My own terms\n\n- Zanzibar\n", "empty": "", "the pack's own text": glossaryText(t, LocaleEN)} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.store()
			space, gen := w.space(w.ws, "Team", w.ann)
			w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, space, gen)
			sp := w.access(space)
			w.writeAsAdmin(s, sp, GlossaryFile, text)
			before := commits(t, s, sp)
			if got := w.preview(w.ann, w.ws, "team:glossary").item(t, "team:glossary").State; got != StateSkippedExists {
				t.Fatalf("preview = %s", got)
			}
			r := w.mustRun(w.ann, w.ws, "team:glossary")
			if got := r.state(t, "team:glossary").State; got != StateSkippedExists {
				t.Errorf("result = %s", got)
			}
			if got, err := read(t, s, sp, GlossaryFile); err != nil || got != text {
				t.Errorf("file = %q, %v", got, err)
			}
			if _, err := s.Metadata(context.Background(), sp, "glossary (2).md"); !errors.Is(err, knowledge.ErrNotFound) {
				t.Errorf("a stray copy: %v", err)
			}
			if got := commits(t, s, sp); got != before || w.glossaryRows() != 0 {
				t.Errorf("%d commits, then %d; %d ledger rows", before, got, w.glossaryRows())
			}
		})
	}
}

func TestAGlossaryWrittenAfterThePreviewIsLeftAloneAndLeavesNoCopy(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.svc.afterCommit = func() error {
		w.writeAsAdmin(s, w.access(w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'shared'`, w.ws)), GlossaryFile, "written meanwhile")
		return nil
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary").State; got != StateSkippedExists {
		t.Fatalf("result = %+v", r)
	}
	sp := w.spaceOf("team")
	if got, _ := read(t, s, sp, GlossaryFile); got != "written meanwhile" {
		t.Errorf("file = %q", got)
	}
	if _, err := s.Metadata(context.Background(), sp, "glossary (2).md"); !errors.Is(err, knowledge.ErrNotFound) {
		t.Errorf("a stray copy: %v", err)
	}
	if w.glossaryRows() != 0 || w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`) != 0 {
		t.Error("the ledger or the application is not settled")
	}
}

func TestGlossaryAdoptsItsOwnWriteAfterACrash(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	boom := errors.New("crash between the commit and the ledger row")
	w.svc.afterWrite = func(it Item) error { return boom }
	if _, err := w.run(w.ann, w.ws, withGlossary...); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	sp := w.spaceOf("team")
	if got, err := read(t, s, sp, GlossaryFile); err != nil || got != glossaryText(t, LocaleEN) {
		t.Fatalf("the file is not there: %q, %v", got, err)
	}
	if w.glossaryRows() != 0 || w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`) != 1 {
		t.Fatal("the crash left the wrong state")
	}
	w.svc.afterWrite = nil
	if got := w.preview(w.ann, w.ws, withGlossary...).item(t, "team:glossary").State; got != StateCreate {
		t.Fatalf("preview of a retry = %s", got)
	}
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary").State; got != StateAdopted {
		t.Fatalf("retry = %+v", r)
	}
	if got := commits(t, s, sp); got != 1 {
		t.Errorf("%d commits: the retry wrote again", got)
	}
	if w.glossaryRows() != 1 || w.scalar(`SELECT count(*) FROM starter_pack_applications WHERE state = 'running'`) != 0 {
		t.Error("the retry did not settle the ledger")
	}
	if n := len(w.auditRows("starter_pack_applied")); n != 2 {
		t.Errorf("%d events: want the crashed apply's and the retry's", n)
	}
	before := w.tables()
	if again := w.mustRun(w.ann, w.ws, withGlossary...); again.Created != 0 || again.state(t, "team:glossary").State != StateApplied {
		t.Errorf("third apply = %+v", again)
	}
	w.same(before)
}

func TestGlossaryIsWrittenOnceWhenTheCrashCameBeforeTheWrite(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	boom := errors.New("crash before the write")
	w.svc.afterCommit = func() error { return boom }
	if _, err := w.run(w.ann, w.ws, withGlossary...); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	sp := w.spaceOf("team")
	if _, err := s.Metadata(context.Background(), sp, GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) {
		t.Fatalf("the file exists: %v", err)
	}
	w.svc.afterCommit = nil
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	if got := r.state(t, "team:glossary").State; got != StateCreated || commits(t, s, sp) != 1 {
		t.Errorf("retry = %+v, %d commits", r, commits(t, s, sp))
	}
}

func TestGlossaryIsAdoptedOnlyWhenItIsProvablyThePacks(t *testing.T) {
	setup := func(t *testing.T, text string) (*world, *knowledge.Store, access.Space) {
		w := newWorld(t)
		s := w.store()
		space, gen := w.space(w.ws, "Team", w.ann)
		w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, space, gen)
		sp := w.access(space)
		w.writeAsAdmin(s, sp, GlossaryFile, text)
		return w, s, sp
	}
	running := func(w *world, locale string) int64 {
		return w.scalar(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at)
			VALUES (?, 'team-basics', 1, ?, ?, 'running', '2026-12-20T09:00:00.000Z') RETURNING id`, w.ws, locale, w.ann)
	}
	t.Run("the pack's text and no unfinished apply", func(t *testing.T) {
		w, _, _ := setup(t, glossaryText(t, LocaleEN))
		if got := w.mustRun(w.ann, w.ws, "team:glossary").state(t, "team:glossary").State; got != StateSkippedExists || w.glossaryRows() != 0 {
			t.Errorf("state = %s, %d rows", got, w.glossaryRows())
		}
	})
	t.Run("an unfinished apply and text that is not the pack's", func(t *testing.T) {
		w, s, sp := setup(t, "someone else's terms\n")
		running(w, LocaleEN)
		if got := w.mustRun(w.ann, w.ws, "team:glossary").state(t, "team:glossary").State; got != StateSkippedExists || w.glossaryRows() != 0 {
			t.Errorf("state = %s, %d rows", got, w.glossaryRows())
		}
		if got, _ := read(t, s, sp, GlossaryFile); got != "someone else's terms\n" {
			t.Errorf("file = %q", got)
		}
	})
	t.Run("an unfinished apply in the other language", func(t *testing.T) {
		w, _, _ := setup(t, glossaryText(t, LocaleEN))
		running(w, LocalePTBR)
		if got := w.mustRun(w.ann, w.ws, "team:glossary").state(t, "team:glossary").State; got != StateSkippedExists {
			t.Errorf("state = %s", got)
		}
	})
	t.Run("an apply that is still running here", func(t *testing.T) {
		w, _, _ := setup(t, glossaryText(t, LocaleEN))
		w.svc.hold(running(w, LocaleEN), true)
		if got := w.preview(w.ann, w.ws, "team:glossary").item(t, "team:glossary").State; got != StateSkippedExists {
			t.Errorf("state = %s", got)
		}
	})
	t.Run("the pack's text and an unfinished apply of the same workspace", func(t *testing.T) {
		w, _, _ := setup(t, glossaryText(t, LocaleEN))
		running(w, LocaleEN)
		if got := w.mustRun(w.ann, w.ws, "team:glossary").state(t, "team:glossary").State; got != StateAdopted || w.glossaryRows() != 1 {
			t.Errorf("state = %s, %d rows", got, w.glossaryRows())
		}
	})
	t.Run("another workspace's unfinished apply", func(t *testing.T) {
		w, _, _ := setup(t, glossaryText(t, LocaleEN))
		w.exec(`INSERT INTO starter_pack_applications (workspace_id, pack_id, pack_version, locale, applied_by, state, started_at)
			VALUES (?, 'team-basics', 1, 'en', ?, 'running', '2026-12-20T09:00:00.000Z')`, w.other, w.carl)
		if got := w.preview(w.ann, w.ws, "team:glossary").item(t, "team:glossary").State; got != StateSkippedExists {
			t.Errorf("state = %s", got)
		}
	})
}

func TestGlossaryIsNotWrittenToAPrivateOrArchivedSpace(t *testing.T) {
	t.Run("private", func(t *testing.T) {
		w := newWorld(t)
		s := w.store()
		private := w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND kind = 'private' AND owner_id = ?`, w.ws, w.ann)
		w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, private, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, private))
		plan := w.preview(w.ann, w.ws, "team:glossary")
		wantState(t, plan, "team:glossary", StateRefused, ReasonNeedsItem)
		w.mustRun(w.ann, w.ws, "team:glossary")
		if _, err := s.Metadata(context.Background(), w.access(private), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) {
			t.Errorf("the private space has a glossary: %v", err)
		}
	})
	t.Run("archived before the apply", func(t *testing.T) {
		w := newWorld(t)
		s := w.store()
		space, gen := w.space(w.ws, "Team", w.ann)
		w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, space, gen)
		sp := w.access(space)
		w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE id = ?`, space)
		wantState(t, w.preview(w.ann, w.ws, "team:glossary"), "team:glossary", StateRefused, ReasonNeedsItem)
		w.mustRun(w.ann, w.ws, "team:glossary")
		if _, err := s.Metadata(context.Background(), sp, GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) {
			t.Errorf("an archived space has a glossary: %v", err)
		}
	})
	t.Run("archived between the claim and the write", func(t *testing.T) {
		w := newWorld(t)
		s := w.store()
		w.svc.afterCommit = func() error {
			w.exec(`UPDATE spaces SET archived_at = '2026-12-20T10:00:00.000Z' WHERE workspace_id = ? AND kind = 'shared'`, w.ws)
			return nil
		}
		r := w.mustRun(w.ann, w.ws, withGlossary...)
		if got := r.state(t, "team:glossary"); got.State != StateRefused || got.Reason != ReasonNotWritable {
			t.Errorf("glossary = %+v", got)
		}
		sp := w.spaceOf("team")
		if _, err := s.Metadata(context.Background(), sp, GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 {
			t.Errorf("a file or a row: %v", err)
		}
	})
}

func TestGlossaryRespectsTheSpaceQuota(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	s.SetQuota(func(access.Space, int64) (func(), error) {
		return nil, &quota.Error{Scope: quota.ScopeWorkspace, Limit: 1, Used: 1}
	})
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	got := r.state(t, "team:glossary")
	if got.State != StateRefused || got.Reason != ReasonQuota || got.Code != apierr.CodeQuotaWorkspace {
		t.Fatalf("glossary = %+v", got)
	}
	if _, err := s.Metadata(context.Background(), w.spaceOf("team"), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 {
		t.Errorf("a file or a row: %v", err)
	}
	if r.state(t, "team").State != StateCreated || r.Refused != 1 {
		t.Errorf("the quota stopped the others: %+v", r)
	}
}

func TestGlossaryIsRefusedByTheUploadSecretScan(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	s.SetUploadScan(func(context.Context, access.Space) (secretscan.Mode, error) { return secretscan.Block, nil })
	p := bundled(t, "team-basics")
	p.Spaces = slices.Clone(p.Spaces)
	leaky := "- Standup\n- ghp_" + strings.Repeat("a1", 18) + "\n"
	p.Spaces[0].Glossary = &Text{EN: leaky, PTBR: leaky}
	w.svc.pack = func(string) (Pack, bool, error) { return p, true, nil }
	r := w.mustRun(w.ann, w.ws, withGlossary...)
	got := r.state(t, "team:glossary")
	if got.State != StateRefused || got.Reason != ReasonWriteRefused || got.Code != apierr.CodeUploadSecretFound {
		t.Fatalf("glossary = %+v", got)
	}
	if _, err := s.Metadata(context.Background(), w.spaceOf("team"), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) || w.glossaryRows() != 0 {
		t.Errorf("a file or a row: %v", err)
	}
}

func TestStarterGlossaryTermsReachDictation(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.mustRun(w.ann, w.ws, withGlossary...)
	space := w.spaceOf("team")
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, space.ID, w.bob)
	termsOf := func(user int64) []string {
		spaces, err := w.svc.access.Readable(context.Background(), user, w.ws)
		if err != nil {
			t.Fatal(err)
		}
		var terms []string
		for _, sp := range spaces {
			if doc, err := s.Read(context.Background(), sp, GlossaryFile, ""); err == nil {
				terms = append(terms, dictation.ParseGlossary(doc.Content)...)
			}
		}
		return terms
	}
	want := dictation.ParseGlossary([]byte(glossaryText(t, LocaleEN)))
	if len(want) == 0 {
		t.Fatal("the pack has no terms")
	}
	if got := termsOf(w.bob); !slices.Equal(got, want) {
		t.Errorf("a member of the space gets %v, want %v", got, want)
	}
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.carl)
	if got := termsOf(w.carl); len(got) != 0 {
		t.Errorf("a person who cannot read the space gets %v", got)
	}
}

func TestPreviewListsTheTermsDictationWillUse(t *testing.T) {
	w := newWorld(t)
	for locale, text := range map[string]string{LocaleEN: glossaryText(t, LocaleEN), LocalePTBR: glossaryText(t, LocalePTBR)} {
		plan, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", locale, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := plan.item(t, "team:glossary").Terms, dictation.ParseGlossary([]byte(text)); len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("%s: terms = %v, want %v", locale, got, want)
		}
	}
}

func TestLedgerSurvivesAGlossaryBeingEditedOrDeleted(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	w.mustRun(w.ann, w.ws, withGlossary...)
	sp := w.spaceOf("team")
	by := knowledge.Author{Name: "Ann", Email: "ann@example.com"}
	doc, err := s.Read(context.Background(), sp, GlossaryFile, "")
	if err != nil {
		t.Fatal(err)
	}
	edited, err := s.Put(context.Background(), sp, GlossaryFile, []byte("- Edited\n"), doc.Version, by, "Edit")
	if err != nil {
		t.Fatal(err)
	}
	before := commits(t, s, sp)
	if got := w.mustRun(w.ann, w.ws, withGlossary...).state(t, "team:glossary").State; got != StateApplied {
		t.Errorf("after an edit: %s", got)
	}
	if got, _ := read(t, s, sp, GlossaryFile); got != "- Edited\n" {
		t.Errorf("file = %q", got)
	}
	if _, err := s.Delete(context.Background(), sp, GlossaryFile, edited.Doc.Version, by, "Delete"); err != nil {
		t.Fatal(err)
	}
	before++
	wantState(t, w.preview(w.ann, w.ws, withGlossary...), "team:glossary", StateRemoved, "")
	if got := w.mustRun(w.ann, w.ws, withGlossary...).state(t, "team:glossary").State; got != StateRemoved {
		t.Errorf("after a delete: %s", got)
	}
	if _, err := s.Metadata(context.Background(), sp, GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) {
		t.Errorf("the glossary was written again: %v", err)
	}
	if got := commits(t, s, sp); got != before {
		t.Errorf("%d commits, want %d", got, before)
	}
}

func TestAMemberCannotApplyAGlossaryAndARefusedApplyRecordsNothing(t *testing.T) {
	w := newWorld(t)
	s := w.store()
	space, gen := w.space(w.ws, "Team", w.ann)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, space, w.bob)
	w.record(w.ws, w.apply(w.ws, "team-basics", LocaleEN), "team", KindSpace, space, gen)
	digest := w.preview(w.ann, w.ws, "team:glossary").Digest
	before := w.tables()
	if _, err := w.svc.Apply(context.Background(), w.bob, w.ws, "team-basics", LocaleEN, []string{"team:glossary"}, digest); err == nil {
		t.Fatal("a member applied")
	}
	if _, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, []string{"team:glossary"}, "stale"); err == nil {
		t.Fatal("a stale digest applied")
	}
	if _, err := s.Metadata(context.Background(), w.access(space), GlossaryFile); !errors.Is(err, knowledge.ErrNotFound) {
		t.Errorf("a refused apply wrote the glossary: %v", err)
	}
	w.same(before)
}
