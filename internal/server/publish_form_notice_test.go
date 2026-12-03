package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/serverkey"
)

type inboxItem struct {
	Kind   string            `json:"kind"`
	Params map[string]string `json:"params"`
	Target struct {
		Section string `json:"section"`
		Item    string `json:"item"`
	} `json:"target"`
}

func (s *stack) inbox(cookie string, ws int64) (items []inboxItem, raw string) {
	s.t.Helper()
	rec := s.request(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/notifications", ws), nil, sameOrigin(cookie))
	if rec.Code != http.StatusOK {
		s.t.Fatalf("inbox = %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Notifications []inboxItem `json:"notifications"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		s.t.Fatal(err)
	}
	return out.Notifications, rec.Body.String()
}

func (s *stack) formNotices() int64 {
	return s.scalar(`SELECT count(*) FROM notifications WHERE kind = 'publication_form'`)
}

type noticeSetup struct {
	s     *stack
	app   formApp
	p     published
	space int64
}

func newNoticeSetup(t *testing.T) noticeSetup {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Auth.Key = key
		o.Auth.PublicURL = publicOrigin
		if o.Notifications, err = notifications.New(context.Background(), sqlDB, access.New(sqlDB, nil), notifications.Options{Key: key}); err != nil {
			t.Fatal(err)
		}
	})
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	return noticeSetup{s: s, app: app, p: s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil), space: s.team}
}

func TestASubmissionTellsThePublisherOncePerHourAndNeverWhatWasAnswered(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	for i := 0; i < 3; i++ {
		if rec := s.submit(x.p.token, formAnswers("Zebedee", "needle-in-the-answer")); rec.Code != http.StatusCreated {
			t.Fatalf("submit %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	if s.rows(x.app) != 3 || s.formNotices() != 1 {
		t.Fatalf("%d records and %d notices, want 3 and 1", s.rows(x.app), s.formNotices())
	}
	items, raw := s.inbox(s.bob.cookie, s.one)
	if len(items) != 1 || items[0].Kind != "publication_form" || items[0].Params["title"] != "Contact us" || items[0].Params["app"] != "Leads" ||
		items[0].Target.Section != "apps" || items[0].Target.Item != fmt.Sprintf("%d-%d", s.team, x.app.id) {
		t.Fatalf("the publisher's inbox = %s", raw)
	}
	for _, leak := range []string{"Zebedee", "needle-in-the-answer", "message"} {
		if strings.Contains(raw, leak) || s.scalar(`SELECT count(*) FROM notifications WHERE ref LIKE ?`, "%"+leak+"%") != 0 {
			t.Errorf("the notice holds %q", leak)
		}
	}
	if others, _ := s.inbox(s.alice.cookie, s.one); len(others) != 0 {
		t.Errorf("another member was told: %v", others)
	}

	s.exec(`UPDATE notifications SET dedupe_key = ? WHERE kind = 'publication_form'`, fmt.Sprintf("form:%d:2020010101", x.p.id))
	if rec := s.submit(x.p.token, formAnswers("Zebedee", "later")); rec.Code != http.StatusCreated {
		t.Fatalf("submit in a later hour = %d %s", rec.Code, rec.Body)
	}
	if s.formNotices() != 2 {
		t.Errorf("%d notices after a later hour, want 2", s.formNotices())
	}
}

func TestASubmissionThatIsNotStoredTellsNoOne(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	if rec := s.submit(x.p.token, map[string]any{"values": map[string]any{"name": "x"}, "website": "bot"}); rec.Code != http.StatusCreated {
		t.Fatalf("honeypot = %d", rec.Code)
	}
	s.refusedWith(s.submit(x.p.token, map[string]any{"values": map[string]any{"name": "x", "secret": "s"}}), http.StatusBadRequest, "publication_form_invalid")
	s.refusedWith(s.submit(x.p.token, map[string]any{"values": map[string]any{"message": "no name"}}), http.StatusBadRequest, "app_field_required")
	if s.formNotices() != 0 || s.rows(x.app) != 0 {
		t.Fatalf("%d notices and %d records after a honeypot and two refusals, want 0 and 0", s.formNotices(), s.rows(x.app))
	}
	s.exec(`UPDATE workspaces SET public_form_daily_cap = 1 WHERE id = ?`, s.one)
	if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
		t.Fatalf("first = %d", rec.Code)
	}
	s.exec(`DELETE FROM notifications`)
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.publications(s.one, s.team, fmt.Sprintf("/%d", x.p.id)), nil); code != http.StatusNoContent {
		t.Fatalf("withdraw = %d %v", code, body)
	}
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusNotFound, "publication_not_found")
	if s.formNotices() != 0 || s.rows(x.app) != 1 {
		t.Errorf("%d notices and %d records, want 0 and 1", s.formNotices(), s.rows(x.app))
	}
}

func TestARecordIsNotKeptWhenItsNoticeCannotBeWritten(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	s.exec(`CREATE TRIGGER no_form_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusInternalServerError {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body)
	}
	if s.rows(x.app) != 0 {
		t.Errorf("%d records kept", s.rows(x.app))
	}
	s.exec(`DROP TRIGGER no_form_notice`)
	if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated || s.rows(x.app) != 1 || s.formNotices() != 1 {
		t.Errorf("a retry = %d, %d records, %d notices", rec.Code, s.rows(x.app), s.formNotices())
	}
}

func TestAFormNoticeShowsOnlyWhatItsReaderMayReadNow(t *testing.T) {
	tampered := map[string]func(x noticeSetup){
		"the link is withdrawn": func(x noticeSetup) {
			if code, body := x.s.browser(x.s.bob.cookie, http.MethodDelete, x.s.publications(x.s.one, x.s.team, fmt.Sprintf("/%d", x.p.id)), nil); code != http.StatusNoContent {
				x.s.t.Fatalf("withdraw = %d %v", code, body)
			}
		},
		"the reader isn't the publisher": func(x noticeSetup) {
			x.s.exec(`UPDATE publications SET created_by = ? WHERE id = ?`, x.s.alice.id, x.p.id)
		},
		"the space is archived": func(x noticeSetup) {
			x.s.exec(`UPDATE spaces SET archived_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, x.space)
		},
		"the space is another one with the same number": func(x noticeSetup) {
			x.s.exec(`DROP TRIGGER IF EXISTS spaces_fixed_generation`)
			x.s.exec(`UPDATE spaces SET generation = generation + 1000 WHERE id = ?`, x.space)
		},
		"the reader may no longer read the space": func(x noticeSetup) {
			x.s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.space, x.s.bob.id)
		},
		"the link is for another app": func(x noticeSetup) {
			x.s.exec(`UPDATE publications SET subject = ? WHERE id = ?`, fmt.Sprintf("%d:form", x.app.id+1000), x.p.id)
		},
		"the notice names another publication": func(x noticeSetup) {
			x.s.exec(`UPDATE notifications SET ref = json_set(ref, '$.publication', ref ->> '$.publication' + 1000) WHERE kind = 'publication_form'`)
		},
		"the reader may no longer view the app": func(x noticeSetup) {
			x.s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'builder')`, x.app.id, x.s.alice.id)
		},
		"the link is no longer a form": func(x noticeSetup) {
			x.s.exec(`UPDATE publications SET kind = 'document' WHERE id = ?`, x.p.id)
		},
	}
	for name, change := range tampered {
		t.Run(name, func(t *testing.T) {
			x := newNoticeSetup(t)
			if rec := x.s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
				t.Fatalf("submit = %d", rec.Code)
			}
			if items, _ := x.s.inbox(x.s.bob.cookie, x.s.one); len(items) != 1 || items[0].Kind != "publication_form" {
				t.Fatalf("before: %v", items)
			}
			change(x)
			items, raw := x.s.inbox(x.s.bob.cookie, x.s.one)
			if len(items) != 1 || items[0].Kind != "changed" || len(items[0].Params) != 0 || strings.Contains(raw, "Contact us") || strings.Contains(raw, "Leads") {
				t.Errorf("after: %s", raw)
			}
		})
	}
}

func TestTheDailyCapOfFormsIsAWorkspaceSettingOnlyAnAdminChanges(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	path := fmt.Sprintf("/api/workspaces/%d", s.one)
	cap := func(c *testing.T) int64 {
		c.Helper()
		return s.scalar(`SELECT public_form_daily_cap FROM workspaces WHERE id = ?`, s.one)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/publications", s.one), nil); code != http.StatusOK || body["public_form_daily_cap"] != float64(500) {
		t.Fatalf("the admins' read = %d %v, want the default 500", code, body)
	}
	events := s.auditCount("workspace_updated")
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, path, map[string]any{"public_form_daily_cap": 2}); code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Fatalf("a member = %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"public_form_daily_cap": 2}); code != http.StatusOK {
		t.Fatalf("an admin = %d %v", code, body)
	}
	if cap(t) != 2 || s.auditCount("workspace_updated") != events+1 {
		t.Fatalf("cap %d, %d audit events (was %d)", cap(t), s.auditCount("workspace_updated"), events)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'workspace_updated' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil || !strings.Contains(details, `"public_form_daily_cap"`) || !strings.Contains(details, `"cap":2`) {
		t.Errorf("audit details = %q, %v", details, err)
	}
	for name, value := range map[string]any{"zero": 0, "negative": -1, "over the top": 10001} {
		code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"public_form_daily_cap": value})
		params, _ := body["params"].(map[string]any)
		if code != http.StatusBadRequest || body["code"] != "public_form_cap_invalid" || params["min"] != float64(1) || params["max"] != float64(10000) {
			t.Errorf("%s = %d %v", name, code, body)
		}
	}
	for name, value := range map[string]any{"a fraction": 1.5, "text": "many", "a huge number": 1e30, "a list": []int{3}} {
		if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"public_form_daily_cap": value}); code != http.StatusBadRequest || body["code"] != "public_form_cap_invalid" {
			t.Errorf("%s = %d %v, want 400 public_form_cap_invalid", name, code, body)
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"locale": "pt-BR", "public_form_daily_cap": "many"}); code != http.StatusBadRequest || body["code"] != "public_form_cap_invalid" {
		t.Errorf("a valid locale with a bad cap = %d %v", code, body)
	}
	if s.scalar(`SELECT count(*) FROM workspaces WHERE id = ? AND locale = 'pt-BR'`, s.one) != 0 {
		t.Error("a refused request still changed the locale")
	}
	if cap(t) != 2 || s.auditCount("workspace_updated") != events+1 {
		t.Errorf("after refusals: cap %d, %d audit events, want 2 and %d", cap(t), s.auditCount("workspace_updated"), events+1)
	}

	for i := 0; i < 2; i++ {
		if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("submit %d under the cap = %d %s", i, rec.Code, rec.Body)
		}
	}
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"public_form_daily_cap": 3}); code != http.StatusOK {
		t.Fatalf("raise = %d %v", code, body)
	}
	if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
		t.Errorf("after raising the cap = %d %s", rec.Code, rec.Body)
	}
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
	if s.rows(x.app) != 3 {
		t.Errorf("%d records, want 3", s.rows(x.app))
	}
}

func TestAnotherWorkspacesCapDoesNotLimitALink(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	s.exec(`UPDATE workspaces SET public_form_daily_cap = 1 WHERE id = ?`, s.two)
	for i := 0; i < 3; i++ {
		if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("submit %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", s.one), map[string]any{"public_form_daily_cap": 7}); code != http.StatusOK {
		t.Fatal(code)
	}
	if s.scalar(`SELECT public_form_daily_cap FROM workspaces WHERE id = ?`, s.two) != 1 {
		t.Error("a change to one workspace's cap reached another")
	}
}

func TestAPublisherWhoLosesTheSpaceEndsTheLinkWithoutARecordOrANotice(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.space, s.bob.id)
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusNotFound, "publication_not_found")
	if s.rows(x.app) != 0 || s.formNotices() != 0 {
		t.Errorf("%d records and %d notices, want none", s.rows(x.app), s.formNotices())
	}
}

func TestADocumentLinkWhoseSubjectLooksLikeAFormTakesNoSubmission(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	doc := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	s.exec(`UPDATE publications SET subject = ? WHERE id = ?`, fmt.Sprintf("%d:form", x.app.id), doc.id)
	s.refusedWith(s.submit(doc.token, formAnswers("N", "m")), http.StatusNotFound, "publication_not_found")
	if s.rows(x.app) != 0 || s.formNotices() != 0 {
		t.Errorf("%d records and %d notices, want none", s.rows(x.app), s.formNotices())
	}
}

func TestAPushForAFormNoticeIsQueuedOnceAndRollsTheRecordBackWhenItCannotBe(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	s.exec(`INSERT INTO push_subscriptions (user_id, session_id, endpoint, p256dh, auth_sealed) VALUES (?, (SELECT id FROM sessions WHERE user_id = ? LIMIT 1), 'https://push.example/one', x'01', x'02')`, s.bob.id, s.bob.id)
	s.exec(`CREATE TRIGGER no_push BEFORE INSERT ON push_deliveries BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusInternalServerError {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body)
	}
	if s.rows(x.app) != 0 || s.formNotices() != 0 {
		t.Fatalf("%d records and %d notices kept after a failed push row", s.rows(x.app), s.formNotices())
	}
	s.exec(`DROP TRIGGER no_push`)
	for i := 0; i < 3; i++ {
		if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("submit %d = %d", i, rec.Code)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM push_deliveries`); n != 1 || s.formNotices() != 1 {
		t.Errorf("%d push rows and %d notices for 3 submissions, want 1 and 1", n, s.formNotices())
	}
}

func TestTheDailyCapCountsEachLinkAloneAndHoldsUnderContention(t *testing.T) {
	x := newNoticeSetup(t)
	s := x.s
	other := s.createApp(s.bob.cookie, s.one, s.team, "Other", formDefinition("form", goodContext()), true)
	second := s.mustPublishForm(s.bob.cookie, s.one, s.team, other, nil)
	s.exec(`UPDATE workspaces SET public_form_daily_cap = 2 WHERE id = ?`, s.one)
	for i := 0; i < 2; i++ {
		if rec := s.submit(x.p.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("first link %d = %d", i, rec.Code)
		}
	}
	s.refusedWith(s.submit(x.p.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
	for i := 0; i < 2; i++ {
		if rec := s.submit(second.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("second link %d = %d: another link's records were counted", i, rec.Code)
		}
	}

	s.exec(`UPDATE workspaces SET public_form_daily_cap = 1 WHERE id = ?`, s.one)
	s.exec(`DELETE FROM app_rows WHERE app_id = ?`, other.id)
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() { codes <- s.submit(second.token, formAnswers("N", "m")).Code }()
	}
	got := []int{<-codes, <-codes}
	if s.rows(other) != 1 || got[0]+got[1] != http.StatusCreated+http.StatusTooManyRequests {
		t.Errorf("two submissions for the last slot: %v, %d records, want one 201, one 429 and one record", got, s.rows(other))
	}

	s.exec(`UPDATE workspaces SET public_form_daily_cap = 5 WHERE id = ?`, s.one)
	s.exec(`DELETE FROM app_rows WHERE app_id = ?`, other.id)
	for i := 0; i < 3; i++ {
		if rec := s.submit(second.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
			t.Fatalf("under 5: %d", rec.Code)
		}
	}
	s.exec(`UPDATE workspaces SET public_form_daily_cap = 2 WHERE id = ?`, s.one)
	s.refusedWith(s.submit(second.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
}
