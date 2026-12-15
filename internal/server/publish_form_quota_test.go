package server

import (
	"context"
	"database/sql"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/serverkey"
)

func TestAFormSubmissionHoldsItsQuotaUntilItsTransactionEnds(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var q *quota.Service
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
		q = quota.New(sqlDB, quota.Limits{Workspace: 1 << 40}, o.Search.Knowledge())
		o.Quota = q
	})
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads CRM", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
	var team access.Space
	if err := s.db.QueryRow(`SELECT id, workspace_id, kind, generation FROM spaces WHERE id = ?`, s.team).
		Scan(&team.ID, &team.WorkspaceID, &team.Kind, &team.Generation); err != nil {
		t.Fatal(err)
	}
	room := func() bool {
		t.Helper()
		ctx := context.Background()
		u, err := q.Usage(ctx, s.one)
		if err != nil {
			t.Fatal(err)
		}
		q.SetLimits(quota.Limits{Workspace: u.Total + 1})
		defer q.SetLimits(quota.Limits{Workspace: 1 << 40})
		r, err := q.ReserveDB(ctx, team, 1)
		r.Release()
		return err == nil
	}
	checked := false
	s.hooks.BeforeQuery("INSERT INTO publication_form_notices", s.once(func() {
		checked = true
		if room() {
			t.Error("the form's record holds no quota while its transaction is open")
		}
	}))
	rec := s.submit(p.token, formAnswers("Ann", "Hello"))
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body)
	}
	if !checked {
		t.Fatal("the submission never reached its notice")
	}
	if !room() {
		t.Fatal("a committed form still holds quota")
	}
}
