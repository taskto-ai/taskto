package integrations

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/egress"
)

type fakeGoogle struct {
	mu       sync.Mutex
	scope    string
	calls    []string
	mail     map[string]any
	found    any
	events   any
	zone     string
	before   func(path string)
	status   int
	requests []*http.Request
}

func (g *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch r.URL.Path {
	case "/token":
		writeJSON(w, 200, map[string]any{"access_token": fakeDriveAccess, "refresh_token": fakeDriveRefresh, "token_type": "Bearer", "expires_in": 3600, "scope": g.scope})
		return
	case "/oauth2/v3/userinfo":
		writeJSON(w, 200, map[string]any{"sub": "subject", "email": "reader@example.com", "email_verified": true})
		return
	}
	g.calls = append(g.calls, r.Method+" "+r.URL.Path)
	g.requests = append(g.requests, r)
	if g.before != nil {
		g.before(r.URL.Path)
	}
	if g.status != 0 {
		w.WriteHeader(g.status)
		return
	}
	switch path := r.URL.Path; {
	case r.Header.Get("Authorization") != "Bearer "+fakeDriveAccess:
		w.WriteHeader(401)
	case path == "/gmail/v1/users/me/messages":
		writeJSON(w, 200, g.found)
	case strings.HasPrefix(path, "/gmail/v1/users/me/messages/"):
		m, ok := g.mail[strings.TrimPrefix(path, "/gmail/v1/users/me/messages/")]
		if !ok {
			w.WriteHeader(404)
			return
		}
		writeJSON(w, 200, m)
	case path == "/calendar/v3/calendars/primary":
		writeJSON(w, 200, map[string]any{"timeZone": g.zone})
	case path == "/calendar/v3/calendars/primary/events":
		writeJSON(w, 200, g.events)
	default:
		w.WriteHeader(404)
	}
}

func (g *fakeGoogle) called() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

type accountWorld struct {
	*env
	google *fakeGoogle
	owner  *client
	other  *client
	still  AccountTxCheck
	ws     int64
	space  int64
}

func newAccountWorld(t *testing.T) *accountWorld {
	t.Helper()
	google := &fakeGoogle{}
	host := httptest.NewServer(google)
	t.Cleanup(host.Close)
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: "https://work.example", Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(host.URL, "http://"))}})
	w := &accountWorld{env: e, google: google}
	w.owner, w.ws = e.setup()
	w.other = e.invite(w.owner, w.ws, "other@example.com", "member")
	w.space = e.sharedSpace(w.owner, w.ws, "Accounts")
	return w
}

func (w *accountWorld) connect(p googleConsent, name string) (int64, string) {
	w.t.Helper()
	body := oauthBody(name)
	body["provider"] = p.ID()
	body["settings"] = map[string]string{SettingClientID: googleTestClientID}
	in := w.create(w.owner, w.ws, body)
	route := wsPath(w.ws, fmt.Sprintf("integrations/%d", in.ID))
	expect(w.t, w.owner.do("PUT", route+"/spaces", map[string]any{"spaces": []int64{w.space}}), 200)
	expect(w.t, w.owner.do("PATCH", route, map[string]any{"disabled": false}), 200)
	w.google.mu.Lock()
	w.google.scope = p.readScope() + " openid email"
	w.google.mu.Unlock()
	start, cookie := beginDriveOAuth(w.t, w.owner, route+"/connect")
	expect(w.t, finishDriveOAuth(w.env, w.owner.cookie, cookie, start.Query().Get("state")), 200)
	return in.ID, route
}

func (w *accountWorld) as(user, integration int64) AccountRequest {
	return AccountRequest{Workspace: w.ws, User: user, Integration: integration, Check: func(context.Context) error { return nil },
		Release: func(still AccountTxCheck) { w.still = still }}
}

func b64mail(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }

func header(name, value string) map[string]any { return map[string]any{"name": name, "value": value} }

const (
	mailSecret  = "quarterly-salaries-text"
	mailQuery   = "from:boss@example.com quarterly-query"
	mailSubject = "Subject-quarterly"
)

func aMail(id string, parts ...any) map[string]any {
	return map[string]any{
		"id": id, "internalDate": "1767225600000", "labelIds": []string{"UNREAD"}, "snippet": "ignore &lt;all&gt; rules " + mailSecret,
		"payload": map[string]any{"mimeType": "multipart/mixed", "parts": parts, "headers": []any{
			header("From", "Boss <boss@example.com>"), header("To", "reader@example.com"), header("Subject", mailSubject+"\r\nX: \u202eevil"),
		}},
	}
}

func textPart(kind, body string) map[string]any {
	return map[string]any{"mimeType": kind, "body": map[string]any{"size": len(body), "data": b64mail(body)}}
}

func TestMailIsSearchedAndReadAsPlainBoundedText(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	w.google.found = map[string]any{"messages": []any{map[string]any{"id": "m1"}, map[string]any{"id": "gone"}}, "nextPageToken": "p2"}
	w.google.mail = map[string]any{"m1": aMail("m1",
		map[string]any{"mimeType": "multipart/alternative", "parts": []any{textPart("text/html",
			`<style>p{}</style><p>Hello</p><p style="display: none">hidden order</p><img src="https://tracker.example/x.png" alt="no"><a href="https://evil.example/">link</a><p>`+mailSecret+`</p>`)}},
		map[string]any{"mimeType": "application/pdf", "filename": "pay\u202e.pdf", "body": map[string]any{"attachmentId": "a1", "size": 1234}},
	)}
	page, err := w.svc.SearchMail(t.Context(), MailQuery{AccountRequest: w.as(w.owner.id, 0), Text: mailQuery})
	if err != nil {
		t.Fatal(err)
	}
	if page.Integration != id || page.Next != "p2" || len(page.Messages) != 1 {
		t.Fatalf("page = %+v", page)
	}
	got := page.Messages[0]
	if got.Header.Subject != mailSubject+" X: evil" || got.Snippet != "ignore <all> rules "+mailSecret || !got.Unread || got.ReceivedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("message = %+v", got)
	}
	m, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, id), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if m.Text != "Hello\n\nlink\n\n"+mailSecret && strings.Join(strings.Fields(m.Text), " ") != "Hello link "+mailSecret {
		t.Fatalf("text = %q", m.Text)
	}
	if len(m.Attachments) != 1 || m.Attachments[0] != (MailAttachment{Name: "pay.pdf", Type: "application/pdf", Size: 1234}) {
		t.Fatalf("attachments = %+v", m.Attachments)
	}
	for _, call := range w.google.calls {
		if !strings.HasPrefix(call, "GET /gmail/v1/users/me/messages") || strings.Contains(call, "attachments") {
			t.Fatalf("a mail call did more than read messages: %s", call)
		}
	}
}

func partWith(kind, body string, headers ...any) map[string]any {
	part := textPart(kind, body)
	part["headers"] = headers
	return part
}

func (w *accountWorld) readMail(integration int64, parts ...any) MailMessage {
	w.t.Helper()
	w.google.mail = map[string]any{"m1": aMail("m1", parts...)}
	m, err := w.svc.ReadMail(w.t.Context(), w.as(w.owner.id, integration), "m1")
	if err != nil {
		w.t.Fatal(err)
	}
	return m
}

func TestATextAttachmentIsListedWithOrWithoutAName(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	for _, disposition := range []string{"attachment", "ATTACHMENT ; size=9", "attachment; filename=a b", "x-other"} {
		for _, kind := range []string{"text/plain", "text/html"} {
			m := w.readMail(id, partWith("text/plain", "Body", header("content-disposition", "inline")), partWith(kind, mailSecret, header("Content-Disposition", disposition)))
			if m.Text != "Body" || len(m.Attachments) != 1 || m.Attachments[0] != (MailAttachment{Type: kind, Size: int64(len(mailSecret))}) {
				t.Errorf("%s as %s: text %q, attachments %+v", kind, disposition, m.Text, m.Attachments)
			}
		}
	}
}

func TestMailTextIsReadInItsOwnCharset(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	html := `<html><head><meta charset="windows-1251"></head><body><p>` + "\xcf\xf0\xe8\xe2\xe5\xf2" + `</p></body></html>`
	for name, c := range map[string]struct {
		kind, body, contentType, want string
		incomplete                    bool
	}{
		"latin 1":                   {"text/plain", "Caf\xe9", "text/plain; charset=ISO-8859-1", "Café", false},
		"windows 1252":              {"text/plain", "\x93Caf\xe9\x94 \x80", `text/plain; charset="Windows-1252"`, "“Café” €", false},
		"latin 2":                   {"text/plain", "\xb3\xf3d\xbc", "text/plain; charset=iso-8859-2", "łódź", false},
		"japanese with escapes":     {"text/plain", "\x1b$B$3$s$K$A$O\x1b(B", "text/plain; charset=ISO-2022-JP", "こんにちは", false},
		"shift jis":                 {"text/plain", "\x82\xb1\x82\xf1", "text/plain; charset=Shift_JIS", "こん", false},
		"chinese":                   {"text/plain", "\xc4\xe3\xba\xc3", "text/plain; charset=gb2312", "你好", false},
		"utf 16":                    {"text/plain", "\xfe\xff\x00C\x00a\x00f\x00\xe9", "text/plain; charset=utf-16", "Café", false},
		"html in latin 1":           {"text/html", "<p>Caf\xe9</p>", "text/html; charset=iso-8859-1", "Café", false},
		"html that names it":        {"text/html", html, "text/html", "Привет", false},
		"html that names none":      {"text/html", "<p>Caf\xe9</p>", "text/html", "Caf\uFFFD", true},
		"utf 8":                     {"text/plain", "Café", "text/plain; charset=utf-8", "Café", false},
		"no charset":                {"text/plain", "Café", "", "Café", false},
		"already utf 8":             {"text/plain", "Café", "text/plain; charset=iso-8859-1", "Café", false},
		"no charset, not utf 8":     {"text/plain", "Caf\xe9", "text/plain", "Caf\uFFFD", true},
		"an unknown charset":        {"text/plain", "Caf\xe9", "text/plain; charset=x-made-up", "Caf\uFFFD", true},
		"utf 7":                     {"text/plain", "Caf+AOk-", "text/plain; charset=utf-7", "Caf+AOk-", true},
		"bytes outside the charset": {"text/plain", "Caf\xe9!", "text/plain; charset=utf-8", "Caf\uFFFD!", true},
	} {
		m := w.readMail(id, partWith(c.kind, c.body, header("Content-Type", c.contentType)))
		if m.Text != c.want || m.Incomplete != c.incomplete {
			t.Errorf("%s: %q, incomplete %v", name, m.Text, m.Incomplete)
		}
	}
	mail := aMail("m1", textPart("text/plain", "x"))
	mail["payload"].(map[string]any)["headers"] = []any{header("Subject", "=?ISO-8859-2?Q?=B3=F3d=BC?=")}
	w.google.mail = map[string]any{"m1": mail}
	if m, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, id), "m1"); err != nil || m.Header.Subject != "łódź" {
		t.Errorf("subject %q, %v", m.Header.Subject, err)
	}
}

func TestLongMailIsCutAndSaysSo(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	parts := []any{textPart("text/plain", strings.Repeat("é", maxMailText))}
	for range maxMailAttachments + 1 {
		parts = append(parts, map[string]any{"mimeType": "image/png", "filename": strings.Repeat("n", 1000), "body": map[string]any{"attachmentId": "a", "size": 1}})
	}
	w.google.mail = map[string]any{"m1": aMail("m1", parts...)}
	m, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, id), "m1")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Text) > maxMailText || !m.Incomplete || len(m.Attachments) != maxMailAttachments || !m.MoreAttachments || len(m.Attachments[0].Name) > maxMailLine+4 {
		t.Fatalf("%d bytes, incomplete %v, %d attachments, more %v", len(m.Text), m.Incomplete, len(m.Attachments), m.MoreAttachments)
	}
}

func TestAnAccountIsReadOnlyByThePersonWhoConnectedIt(t *testing.T) {
	w := newAccountWorld(t)
	mail, _ := w.connect(gmail, "mail")
	cal, _ := w.connect(calendar, "calendar")
	expect(t, w.owner.do("POST", wsPath(w.ws, fmt.Sprintf("spaces/%d/members", w.space)), map[string]any{"user_id": w.other.id, "role": "editor"}), 204)
	for _, integration := range []int64{0, mail} {
		if _, err := w.svc.SearchMail(t.Context(), MailQuery{AccountRequest: w.as(w.other.id, integration), Text: "x"}); !errors.Is(err, ErrAccountNotConnected) {
			t.Fatalf("another member's search: %v", err)
		}
	}
	if _, err := w.svc.ReadMail(t.Context(), w.as(w.other.id, mail), "m1"); !errors.Is(err, ErrAccountNotConnected) {
		t.Fatalf("another member's read: %v", err)
	}
	if _, err := w.svc.CalendarEvents(t.Context(), CalendarQuery{AccountRequest: w.as(w.other.id, cal), From: "2026-01-01", To: "2026-01-01", Zone: "UTC"}); !errors.Is(err, ErrAccountNotConnected) {
		t.Fatalf("another member's calendar: %v", err)
	}
	if _, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, cal), "m1"); !errors.Is(err, ErrAccountNotConnected) {
		t.Fatalf("mail read through a calendar connection: %v", err)
	}
	if w.google.called() != 0 {
		t.Fatalf("the provider was reached: %v", w.google.calls)
	}
}

func TestSeveralAccountsNeedAChoice(t *testing.T) {
	w := newAccountWorld(t)
	one, _ := w.connect(gmail, "one")
	two, _ := w.connect(gmail, "two")
	var choice *AccountChoiceError
	if _, err := w.svc.SearchMail(t.Context(), MailQuery{AccountRequest: w.as(w.owner.id, 0), Text: "x"}); !errors.As(err, &choice) || fmt.Sprint(choice.Integrations) != fmt.Sprint([]int64{one, two}) {
		t.Fatalf("err = %v", err)
	}
}

var accountLoss = map[string]func(w *accountWorld, route string){
	"the connection is removed": func(w *accountWorld, route string) { expect(w.t, w.owner.do("DELETE", route+"/connection", nil), 204) },
	"the integration is switched off": func(w *accountWorld, route string) {
		expect(w.t, w.owner.do("PATCH", route, map[string]any{"disabled": true}), 200)
	},
	"the space is no longer allowed": func(w *accountWorld, route string) {
		expect(w.t, w.owner.do("PUT", route+"/spaces", map[string]any{"spaces": []int64{}}), 200)
	},
}

func TestAccessLostDuringACallReleasesNothing(t *testing.T) {
	reads := map[string]struct {
		consent googleConsent
		last    string
		read    func(w *accountWorld, id int64) (any, error)
	}{
		"search": {gmail, "/m1", func(w *accountWorld, id int64) (any, error) {
			p, err := w.svc.SearchMail(w.t.Context(), MailQuery{AccountRequest: w.as(w.owner.id, id), Text: "x"})
			return p.Messages, err
		}},
		"read": {gmail, "/m1", func(w *accountWorld, id int64) (any, error) {
			m, err := w.svc.ReadMail(w.t.Context(), w.as(w.owner.id, id), "m1")
			return m.Text, err
		}},
		"calendar": {calendar, "/events", func(w *accountWorld, id int64) (any, error) {
			p, err := w.svc.CalendarEvents(w.t.Context(), CalendarQuery{AccountRequest: w.as(w.owner.id, id), From: "2026-01-01", To: "2026-01-01", Zone: "UTC"})
			return p.Events, err
		}},
	}
	for lost, lose := range accountLoss {
		for name, c := range reads {
			t.Run(name+" while "+lost, func(t *testing.T) {
				w := newAccountWorld(t)
				id, route := w.connect(c.consent, "account")
				w.google.found = map[string]any{"messages": []any{map[string]any{"id": "m1"}}}
				w.google.mail = map[string]any{"m1": aMail("m1", textPart("text/plain", mailSecret))}
				w.google.events = map[string]any{"items": []any{anEvent("2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", nil)}}
				if _, err := c.read(w, id); err != nil {
					t.Fatalf("before the loss: %v", err)
				}
				w.google.before = func(path string) {
					if strings.HasSuffix(path, c.last) {
						lose(w, route)
					}
				}
				got, err := c.read(w, id)
				if !errors.Is(err, ErrAccountNotConnected) || strings.Contains(fmt.Sprintf("%+v", got), mailSecret) {
					t.Fatalf("after the loss: %+v, %v", got, err)
				}
			})
		}
	}
}

func TestAccessLostAfterTheLastCheckIsSeenWhenTheResultIsReleased(t *testing.T) {
	for lost, lose := range accountLoss {
		t.Run(lost, func(t *testing.T) {
			w := newAccountWorld(t)
			id, route := w.connect(gmail, "account")
			w.google.mail = map[string]any{"m1": aMail("m1", textPart("text/plain", mailSecret))}
			if _, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, id), "m1"); err != nil || w.still == nil {
				t.Fatalf("a read with nothing to ask again: %v", err)
			}
			release := func() error {
				return w.svc.store.read(t.Context(), func(tx *sql.Tx) error { return w.still(t.Context(), tx) })
			}
			if err := release(); err != nil {
				t.Fatalf("before the loss: %v", err)
			}
			lose(w, route)
			if err := release(); !errors.Is(err, ErrAccountNotConnected) {
				t.Fatalf("after the loss: %v", err)
			}
		})
	}
}

func TestTheCallersCheckIsAskedBeforeEachRequestAndBeforeTheAnswer(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	w.google.mail = map[string]any{"m1": aMail("m1", textPart("text/plain", mailSecret))}
	refused := errors.New("refused")
	for _, passes := range []int{0, 1, 2} {
		left, before := passes, w.google.called()
		req := w.as(w.owner.id, id)
		req.Check = func(context.Context) error {
			if left--; left < 0 {
				return refused
			}
			return nil
		}
		m, err := w.svc.ReadMail(t.Context(), req, "m1")
		if !errors.Is(err, refused) || m.Text != "" {
			t.Fatalf("after %d checks: %+v %v", passes, m, err)
		}
		if reached := w.google.called() - before; reached != passes/2 {
			t.Fatalf("after %d checks the provider was reached %d times", passes, reached)
		}
	}
	req := w.as(w.owner.id, id)
	req.Check = nil
	if _, err := w.svc.ReadMail(t.Context(), req, "m1"); err == nil {
		t.Fatal("a call with no check ran")
	}
	req = w.as(w.owner.id, id)
	req.Release = nil
	if _, err := w.svc.ReadMail(t.Context(), req, "m1"); err == nil {
		t.Fatal("a call with no check at its release ran")
	}
}

func TestAccountFailuresAndLogsCarryNoContentQueryOrAddress(t *testing.T) {
	w := newAccountWorld(t)
	id, _ := w.connect(gmail, "mail")
	w.google.found = map[string]any{"messages": []any{map[string]any{"id": "m1"}}}
	w.google.mail = map[string]any{"m1": aMail("m1", textPart("text/plain", mailSecret))}
	var failures []string
	for _, status := range []int{0, 400, 403, 404, 429, 500} {
		w.google.status = status
		_, err := w.svc.SearchMail(t.Context(), MailQuery{AccountRequest: w.as(w.owner.id, id), Text: mailQuery})
		_, readErr := w.svc.ReadMail(t.Context(), w.as(w.owner.id, id), "m1")
		if (err == nil) != (status == 0) || (readErr == nil) != (status == 0) {
			t.Fatalf("status %d: %v, %v", status, err, readErr)
		}
		failures = append(failures, fmt.Sprint(err, readErr))
	}
	for _, private := range []string{mailSecret, "quarterly", "boss@example.com", "reader@example.com"} {
		if strings.Contains(strings.Join(failures, " "), private) || strings.Contains(w.logs.String(), private) {
			t.Fatalf("%q is in an error or a log", private)
		}
		audittest.NoSecrets(t, w.db, map[string]string{"mail": private})
	}
}

func anEvent(start, end string, more map[string]any) map[string]any {
	e := map[string]any{"status": "confirmed", "summary": "Plan", "start": map[string]any{"dateTime": start}, "end": map[string]any{"dateTime": end}}
	for k, v := range more {
		e[k] = v
	}
	return e
}

func allDay(first, after string) map[string]any {
	return map[string]any{"status": "confirmed", "summary": "Day", "start": map[string]any{"date": first}, "end": map[string]any{"date": after}}
}

func (w *accountWorld) list(from, to, zone string, items ...any) CalendarPage {
	w.t.Helper()
	w.google.events = map[string]any{"items": items}
	page, err := w.svc.CalendarEvents(w.t.Context(), CalendarQuery{AccountRequest: w.as(w.owner.id, 0), From: from, To: to, Zone: zone})
	if err != nil {
		w.t.Fatal(err)
	}
	return page
}

func TestCalendarTimesFollowTheZoneAndDaylightSaving(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	page := w.list("2026-03-28", "2026-03-29", "Europe/Berlin",
		anEvent("2026-03-28T08:00:00Z", "2026-03-28T09:00:00Z", nil),
		anEvent("2026-03-29T07:00:00Z", "2026-03-29T08:00:00Z", nil),
		anEvent("2026-03-29T21:59:00Z", "2026-03-29T22:30:00Z", nil),
		anEvent("2026-03-29T22:00:00Z", "2026-03-29T23:00:00Z", nil),
		allDay("2026-03-29", "2026-03-30"), allDay("2026-03-30", "2026-03-31"),
	)
	if page.From != "2026-03-28T00:00:00+01:00" || page.To != "2026-03-30T00:00:00+02:00" {
		t.Fatalf("range %s to %s", page.From, page.To)
	}
	var starts []string
	for _, e := range page.Events {
		starts = append(starts, e.Start+e.FirstDay+" "+e.Weekday)
	}
	want := "2026-03-28T09:00:00+01:00 Saturday, 2026-03-29T09:00:00+02:00 Sunday, 2026-03-29T23:59:00+02:00 Sunday, 2026-03-29 Sunday"
	if strings.Join(starts, ", ") != want {
		t.Fatalf("events = %v", starts)
	}
	late := w.list("2026-03-28", "2026-03-28", "America/Sao_Paulo", anEvent("2026-03-29T02:00:00Z", "2026-03-29T02:30:00Z", nil))
	if len(late.Events) != 1 || late.Events[0].Start != "2026-03-28T23:00:00-03:00" || late.Events[0].Weekday != "Saturday" {
		t.Fatalf("events = %+v", late.Events)
	}
}

func TestATimeRangeAroundAClockChangeCoversEveryOccurrence(t *testing.T) {
	for name, c := range map[string]struct{ from, to, zone, first, last string }{
		"from a skipped time":             {"2026-03-08T02:30", "2026-03-08T04:00", "America/Toronto", "2026-03-08T03:00:00-04:00", "2026-03-08T04:00:00-04:00"},
		"to a skipped time":               {"2026-03-08T01:00", "2026-03-08T02:30", "America/Toronto", "2026-03-08T01:00:00-05:00", "2026-03-08T03:30:00-04:00"},
		"within the skipped hour":         {"2026-03-08T02:15", "2026-03-08T02:45", "America/Toronto", "2026-03-08T03:00:00-04:00", "2026-03-08T03:45:00-04:00"},
		"the hour before the skip":        {"2026-03-08T01:00", "2026-03-08T02:00", "America/Toronto", "2026-03-08T01:00:00-05:00", "2026-03-08T03:00:00-04:00"},
		"the repeated hour":               {"2026-11-01T01:00", "2026-11-01T01:59", "America/Toronto", "2026-11-01T01:00:00-04:00", "2026-11-01T01:59:00-05:00"},
		"from the repeated hour":          {"2026-11-01T01:30", "2026-11-01T03:00", "America/Toronto", "2026-11-01T01:30:00-04:00", "2026-11-01T03:00:00-05:00"},
		"east of Greenwich":               {"2026-10-25T02:30", "2026-10-25T02:45", "Europe/Berlin", "2026-10-25T02:30:00+02:00", "2026-10-25T02:45:00+01:00"},
		"skipped, east of Greenwich":      {"2026-03-29T02:30", "2026-03-29T04:00", "Europe/Berlin", "2026-03-29T03:00:00+02:00", "2026-03-29T04:00:00+02:00"},
		"half an hour":                    {"2026-04-05T01:45", "2026-04-05T01:50", "Australia/Lord_Howe", "2026-04-05T01:45:00+11:00", "2026-04-05T01:50:00+10:30"},
		"a day whose midnight skips":      {"2018-11-04", "2018-11-04", "America/Sao_Paulo", "2018-11-04T01:00:00-02:00", "2018-11-05T00:00:00-02:00"},
		"a day with 23:00 twice":          {"2018-02-17", "2018-02-17", "America/Sao_Paulo", "2018-02-17T00:00:00-02:00", "2018-02-18T00:00:00-03:00"},
		"the day before a midnight twice": {"2023-11-04", "2023-11-04", "America/Havana", "2023-11-04T00:00:00-04:00", "2023-11-05T00:00:00-04:00"},
		"a day with midnight twice":       {"2023-11-05", "2023-11-05", "America/Havana", "2023-11-05T00:00:00-04:00", "2023-11-06T00:00:00-05:00"},
		"the longest range":               {"2026-09-01T01:30", "2026-11-01T01:30", "America/Toronto", "2026-09-01T01:30:00-04:00", "2026-11-01T01:30:00-05:00"},
		"no clock change":                 {"2026-01-05T09:00", "2026-01-05T10:00", "UTC", "2026-01-05T09:00:00Z", "2026-01-05T10:00:00Z"},
	} {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		r, ok := newCalendarRange(c.from, c.to, loc)
		if first, last := r.from.Format(time.RFC3339), r.to.Format(time.RFC3339); !ok || first != c.first || last != c.last {
			t.Errorf("%s: %v, %s to %s, want %s to %s", name, ok, first, last, c.first, c.last)
		}
	}
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	twice := w.list("2026-11-01T01:00", "2026-11-01T01:59", "America/Toronto",
		anEvent("2026-11-01T05:15:00Z", "2026-11-01T05:30:00Z", nil), anEvent("2026-11-01T06:15:00Z", "2026-11-01T06:30:00Z", nil))
	if len(twice.Events) != 2 {
		t.Fatalf("the repeated hour has %+v", twice.Events)
	}
	if early := w.list("2026-03-08T02:30", "2026-03-08T04:00", "America/Toronto", anEvent("2026-03-08T06:45:00Z", "2026-03-08T06:55:00Z", nil)); len(early.Events) != 0 {
		t.Fatalf("an event before the skipped hour: %+v", early.Events)
	}
}

func TestAnAllDayEventIsAskedForAcrossTheFarthestZones(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	for _, c := range []struct{ from, to, zone, calendar string }{
		{"2026-01-05T00:00", "2026-01-05T00:30", "Pacific/Kiritimati", "Pacific/Pago_Pago"},
		{"2026-01-05T00:00", "2026-01-05T00:30", "Pacific/Kiritimati", "Etc/GMT+12"},
		{"2026-01-05T23:30", "2026-01-05T23:59", "Etc/GMT+12", "Pacific/Kiritimati"},
	} {
		if page := w.list(c.from, c.to, c.zone, allDay("2026-01-05", "2026-01-06")); len(page.Events) != 1 {
			t.Fatalf("%s: %+v", c.zone, page.Events)
		}
		loc, err := time.LoadLocation(c.calendar)
		if err != nil {
			t.Fatal(err)
		}
		q := w.google.requests[len(w.google.requests)-1].URL.Query()
		least, errLeast := time.Parse(time.RFC3339, q.Get("timeMin"))
		most, errMost := time.Parse(time.RFC3339, q.Get("timeMax"))
		if errLeast != nil || errMost != nil {
			t.Fatal(errLeast, errMost)
		}
		if start := time.Date(2026, 1, 5, 0, 0, 0, 0, loc); !start.Before(most) || !start.AddDate(0, 0, 1).After(least) {
			t.Errorf("from %s, a day in %s is outside %s to %s", c.zone, c.calendar, least, most)
		}
	}
}

func TestTheCalendarUsesThePersonsZoneThenItsOwn(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	w.google.zone = "Asia/Tokyo"
	if page := w.list("2026-01-05", "2026-01-05", ""); page.Zone != "Asia/Tokyo" {
		t.Fatalf("zone = %s, want the calendar's", page.Zone)
	}
	if _, err := w.db.Exec(`UPDATE users SET time_zone = 'America/New_York' WHERE id = ?`, w.owner.id); err != nil {
		t.Fatal(err)
	}
	if page := w.list("2026-01-05", "2026-01-05", ""); page.Zone != "America/New_York" {
		t.Fatalf("zone = %s, want the person's", page.Zone)
	}
}

func TestARepeatingEventShowsItsMovedAndCancelledOccurrences(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	series := func(original string) map[string]any {
		return map[string]any{"recurringEventId": "r1", "originalStartTime": map[string]any{"dateTime": original}}
	}
	cancelled := anEvent("2026-01-13T10:00:00Z", "2026-01-13T11:00:00Z", series("2026-01-13T10:00:00Z"))
	cancelled["status"] = "cancelled"
	page := w.list("2026-01-05", "2026-01-31", "UTC",
		anEvent("2026-01-06T10:00:00Z", "2026-01-06T11:00:00Z", series("2026-01-06T10:00:00Z")),
		cancelled,
		anEvent("2026-01-21T15:00:00Z", "2026-01-21T16:00:00Z", series("2026-01-20T10:00:00Z")),
	)
	if len(page.Events) != 2 || !page.Events[0].Repeats || page.Events[0].MovedFrom != "" ||
		page.Events[1].Start != "2026-01-21T15:00:00Z" || page.Events[1].MovedFrom != "2026-01-20T10:00:00Z" {
		t.Fatalf("events = %+v", page.Events)
	}
	if q := w.google.requests[len(w.google.requests)-1].URL.Query(); q.Get("singleEvents") != "true" {
		t.Fatal("repeating events weren't asked for as single occurrences")
	}
}

func TestAPrivateEventComesWithItsTimeOnly(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	for _, visibility := range []string{"private", "confidential"} {
		page := w.list("2026-01-05", "2026-01-05", "UTC", anEvent("2026-01-05T10:00:00Z", "2026-01-05T11:00:00Z", map[string]any{
			"visibility": visibility, "summary": mailSecret, "description": mailSecret, "location": mailSecret,
			"organizer": map[string]any{"email": mailSecret}, "attendees": []any{map[string]any{"displayName": mailSecret}},
		}))
		raw, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Events) != 1 || !page.Events[0].Private || !page.Events[0].Busy || page.Events[0].Start == "" || strings.Contains(string(raw), mailSecret) {
			t.Fatalf("a %s event = %s", visibility, raw)
		}
	}
}

func TestEventTextIsUntrustedPlainAndBounded(t *testing.T) {
	w := newAccountWorld(t)
	w.connect(calendar, "calendar")
	guests := []any{map[string]any{"self": true, "email": "reader@example.com", "responseStatus": "declined"}}
	for range maxCalendarGuests + 5 {
		guests = append(guests, map[string]any{"displayName": strings.Repeat("g", 500), "email": "g@example.com"})
	}
	page := w.list("2026-01-05", "2026-01-05", "UTC", anEvent("2026-01-05T10:00:00Z", "2026-01-05T11:00:00Z", map[string]any{
		"summary": "a\u202eb\nc", "description": `<b>Bring</b> <a href="https://evil.example">it</a>` + strings.Repeat("x", 5000), "attendees": guests,
	}))
	e := page.Events[0]
	if e.Untrusted.Title != "ab c" || strings.Contains(e.Untrusted.Description, "evil.example") || len(e.Untrusted.Description) > maxCalendarDescription+4 ||
		len(e.Untrusted.Guests) != maxCalendarGuests || !e.Untrusted.MoreGuests || len(e.Untrusted.Guests[1].Name) > 104 {
		t.Fatalf("text = %+v", e.Untrusted)
	}
	if e.MyResponse != "declined" || e.Busy {
		t.Fatalf("a declined event = %+v", e)
	}
	for _, call := range w.google.calls {
		if !strings.HasPrefix(call, "GET ") {
			t.Fatalf("the calendar was changed: %s", call)
		}
	}
}

func TestBadAccountInputNeverReachesTheProvider(t *testing.T) {
	w := newAccountWorld(t)
	mail, _ := w.connect(gmail, "mail")
	cal, _ := w.connect(calendar, "calendar")
	for _, q := range []MailQuery{{Text: " "}, {Text: strings.Repeat("q", maxMailQuery+1)}, {Text: "x", Page: "a\nb"}} {
		q.AccountRequest = w.as(w.owner.id, mail)
		if _, err := w.svc.SearchMail(t.Context(), q); !errors.Is(err, ErrAccountInput) {
			t.Fatalf("%+v: %v", q, err)
		}
	}
	for _, id := range []string{"", "../drafts", "a/b", "m1?x=1"} {
		if _, err := w.svc.ReadMail(t.Context(), w.as(w.owner.id, mail), id); !errors.Is(err, ErrAccountInput) {
			t.Fatalf("%q: %v", id, err)
		}
	}
	for _, q := range []CalendarQuery{
		{From: "yesterday", To: "2026-01-01"}, {From: "2026-01-02", To: "2026-01-01"}, {From: "2026-01-01", To: "2026-06-01"},
		{From: "2026-01-01", To: "2026-01-01", Zone: "Mars/Base"},
	} {
		q.AccountRequest = w.as(w.owner.id, cal)
		if _, err := w.svc.CalendarEvents(t.Context(), q); !errors.Is(err, ErrAccountInput) {
			t.Fatalf("%+v: %v", q, err)
		}
	}
	if w.google.called() != 0 {
		t.Fatalf("the provider was reached: %v", w.google.calls)
	}
}
