package integrations

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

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
	return AccountRequest{Workspace: w.ws, User: user, Integration: integration, Check: func(context.Context) error { return nil }}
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

func TestAccessLostDuringACallReleasesNothing(t *testing.T) {
	loss := map[string]func(w *accountWorld, route string){
		"the connection is removed": func(w *accountWorld, route string) { expect(w.t, w.owner.do("DELETE", route+"/connection", nil), 204) },
		"the integration is switched off": func(w *accountWorld, route string) {
			expect(w.t, w.owner.do("PATCH", route, map[string]any{"disabled": true}), 200)
		},
		"the space is no longer allowed": func(w *accountWorld, route string) {
			expect(w.t, w.owner.do("PUT", route+"/spaces", map[string]any{"spaces": []int64{}}), 200)
		},
	}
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
	for lost, lose := range loss {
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
