package integrations

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/auth"
)

const (
	calendarPath           = "/calendar/v3/calendars/primary"
	calendarPageSize       = 250
	maxCalendarPages       = 4
	maxCalendarDays        = 62
	allDayMargin           = 48 * time.Hour
	maxCalendarBytes       = 4 << 20
	maxCalendarGuests      = 20
	maxCalendarDescription = 1 << 10
	calendarDate           = "2006-01-02"
	calendarMinute         = "2006-01-02T15:04"
)

type CalendarQuery struct {
	AccountRequest
	From string
	To   string
	Zone string
}

type CalendarGuest struct {
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Response string `json:"response,omitempty"`
}

type CalendarText struct {
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Place       string          `json:"place,omitempty"`
	Organizer   *CalendarGuest  `json:"organizer,omitempty"`
	Guests      []CalendarGuest `json:"guests,omitempty"`
	MoreGuests  bool            `json:"more_guests,omitempty"`
}

type CalendarEvent struct {
	Start      string        `json:"start,omitempty"`
	End        string        `json:"end,omitempty"`
	FirstDay   string        `json:"first_day,omitempty"`
	LastDay    string        `json:"last_day,omitempty"`
	Weekday    string        `json:"weekday"`
	AllDay     bool          `json:"all_day"`
	Busy       bool          `json:"busy"`
	Tentative  bool          `json:"tentative,omitempty"`
	Repeats    bool          `json:"repeats,omitempty"`
	MovedFrom  string        `json:"moved_from,omitempty"`
	MyResponse string        `json:"my_response,omitempty"`
	Private    bool          `json:"private,omitempty"`
	Untrusted  *CalendarText `json:"untrusted,omitempty"`
}

type CalendarPage struct {
	Integration int64
	Zone        string
	From        string
	To          string
	Events      []CalendarEvent
	Truncated   bool
}

type googleTime struct {
	Date     string `json:"date"`
	DateTime string `json:"dateTime"`
}

type googlePerson struct {
	Name     string `json:"displayName"`
	Email    string `json:"email"`
	Response string `json:"responseStatus"`
	Self     bool   `json:"self"`
}

type googleEvent struct {
	Status        string         `json:"status"`
	Summary       string         `json:"summary"`
	Description   string         `json:"description"`
	Location      string         `json:"location"`
	Visibility    string         `json:"visibility"`
	Transparency  string         `json:"transparency"`
	Start         googleTime     `json:"start"`
	End           googleTime     `json:"end"`
	OriginalStart googleTime     `json:"originalStartTime"`
	RecurringID   string         `json:"recurringEventId"`
	Organizer     *googlePerson  `json:"organizer"`
	Attendees     []googlePerson `json:"attendees"`
	MoreAttendees bool           `json:"attendeesOmitted"`
}

const calendarFields = "nextPageToken,items(status,summary,description,location,visibility,transparency,start,end,originalStartTime," +
	"recurringEventId,organizer(displayName,email),attendees(displayName,email,responseStatus,self),attendeesOmitted)"

type calendarRange struct{ from, to time.Time }

func wallInstants(wall time.Time, loc *time.Location) (first, last time.Time) {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, loc)
	since, until := at.ZoneBounds()
	near := []time.Time{at}
	if !since.IsZero() {
		near = append(near, since.Add(-time.Nanosecond))
	}
	if !until.IsZero() {
		near = append(near, until)
	}
	for _, zoned := range near {
		_, offset := zoned.Zone()
		read := wall.Add(-time.Duration(offset) * time.Second).In(loc)
		if read.Format(calendarMinute) != wall.Format(calendarMinute) {
			continue
		}
		if first.IsZero() || read.Before(first) {
			first = read
		}
		if last.IsZero() || read.After(last) {
			last = read
		}
	}
	if !first.IsZero() {
		return first, last
	}
	jump := since
	if at.Format(calendarMinute) < wall.Format(calendarMinute) {
		jump = until
	}
	_, before := jump.Add(-time.Nanosecond).Zone()
	return jump, wall.Add(-time.Duration(before) * time.Second).In(loc)
}

func parseCalendarTime(value string) (wall time.Time, day, ok bool) {
	if wall, err := time.Parse(calendarDate, value); err == nil {
		return wall, true, true
	}
	wall, err := time.Parse(calendarMinute, value)
	return wall, false, err == nil
}

func newCalendarRange(from, to string, loc *time.Location) (calendarRange, bool) {
	start, _, okStart := parseCalendarTime(from)
	end, wholeDay, okEnd := parseCalendarTime(to)
	if wholeDay {
		end = end.AddDate(0, 0, 1)
	}
	if !okStart || !okEnd || start.Year() < 1970 || end.Year() >= 9999 || !start.Before(end) || end.After(start.AddDate(0, 0, maxCalendarDays)) {
		return calendarRange{}, false
	}
	first, _ := wallInstants(start, loc)
	dayEnd, last := wallInstants(end, loc)
	if wholeDay {
		last = dayEnd
	}
	return calendarRange{first, last}, first.Before(last)
}

func (r calendarRange) holds(start, end time.Time) bool {
	return start.Before(r.to) && (end.After(r.from) || start.Equal(end) && !start.Before(r.from))
}

func (r calendarRange) holdsDays(first, last string) bool {
	return first <= r.to.Add(-time.Nanosecond).Format(calendarDate) && last >= r.from.Format(calendarDate)
}

func (s *Service) CalendarEvents(ctx context.Context, q CalendarQuery) (CalendarPage, error) {
	if _, ok := newCalendarRange(q.From, q.To, time.UTC); !ok {
		return CalendarPage{}, ErrAccountInput
	}
	if q.Zone != "" {
		if _, err := auth.LoadTimeZone(q.Zone); err != nil {
			return CalendarPage{}, ErrAccountInput
		}
	}
	a, err := s.openAccount(ctx, calendar, q.AccountRequest)
	if err != nil {
		return CalendarPage{}, err
	}
	loc, err := a.calendarZone(ctx, q.Zone)
	if err != nil {
		return CalendarPage{}, err
	}
	within, ok := newCalendarRange(q.From, q.To, loc)
	if !ok {
		return CalendarPage{}, ErrAccountInput
	}
	page := CalendarPage{
		Integration: a.req.Integration, Zone: loc.String(), Events: []CalendarEvent{},
		From: within.from.Format(time.RFC3339), To: within.to.Format(time.RFC3339),
	}
	next := ""
	for range maxCalendarPages {
		var list struct {
			Items []googleEvent `json:"items"`
			Next  string        `json:"nextPageToken"`
		}
		values := url.Values{
			"singleEvents": {"true"}, "orderBy": {"startTime"}, "showDeleted": {"false"},
			"timeMin": {within.from.Add(-allDayMargin).Format(time.RFC3339)}, "timeMax": {within.to.Add(allDayMargin).Format(time.RFC3339)},
			"timeZone": {loc.String()}, "maxResults": {strconv.Itoa(calendarPageSize)}, "maxAttendees": {strconv.Itoa(maxCalendarGuests)},
			"fields": {calendarFields},
		}
		if next != "" {
			values.Set("pageToken", next)
		}
		if err := a.get(ctx, calendar, driveHost, calendarPath+"/events", values, maxCalendarBytes, &list); err != nil {
			return CalendarPage{}, err
		}
		for _, raw := range list.Items {
			if event, ok := raw.within(within, loc); ok {
				page.Events = append(page.Events, event)
			}
		}
		if next = list.Next; next == "" {
			break
		}
	}
	page.Truncated = next != ""
	if err := a.release(ctx, calendar); err != nil {
		return CalendarPage{}, err
	}
	return page, nil
}

func (a *accountCall) calendarZone(ctx context.Context, asked string) (*time.Location, error) {
	if asked == "" {
		var err error
		if asked, err = auth.UserTimeZone(ctx, a.svc.store.db, a.req.User); err != nil {
			return nil, err
		}
	}
	if loc, err := auth.LoadTimeZone(asked); err == nil {
		return loc, nil
	}
	var own struct {
		Zone string `json:"timeZone"`
	}
	if err := a.get(ctx, calendar, driveHost, calendarPath, url.Values{"fields": {"timeZone"}}, 16<<10, &own); err != nil {
		return nil, err
	}
	loc, err := auth.LoadTimeZone(own.Zone)
	if err != nil {
		return nil, ErrAccountRefused
	}
	return loc, nil
}

func (e googleEvent) within(r calendarRange, loc *time.Location) (CalendarEvent, bool) {
	if e.Status == "cancelled" {
		return CalendarEvent{}, false
	}
	out := CalendarEvent{AllDay: e.Start.Date != "", Tentative: e.Status == "tentative", Repeats: e.RecurringID != ""}
	if !out.place(e, r, loc) {
		return CalendarEvent{}, false
	}
	if original := e.OriginalStart.local(loc); original != "" && original != out.Start+out.FirstDay {
		out.MovedFrom = original
	}
	for _, person := range e.Attendees {
		if person.Self {
			out.MyResponse = responseWord(person.Response)
		}
	}
	out.Busy = e.Transparency != "transparent" && out.MyResponse != "declined"
	if e.Visibility == "private" || e.Visibility == "confidential" {
		out.Private = true
		return out, true
	}
	out.Untrusted = e.text()
	return out, true
}

func (out *CalendarEvent) place(e googleEvent, r calendarRange, loc *time.Location) bool {
	if out.AllDay {
		first, errFirst := time.Parse(calendarDate, e.Start.Date)
		after, errAfter := time.Parse(calendarDate, e.End.Date)
		if errFirst != nil || errAfter != nil || !after.After(first) {
			return false
		}
		out.Weekday = first.Weekday().String()
		out.FirstDay, out.LastDay = first.Format(calendarDate), after.AddDate(0, 0, -1).Format(calendarDate)
		return r.holdsDays(out.FirstDay, out.LastDay)
	}
	start, errStart := time.Parse(time.RFC3339, e.Start.DateTime)
	end, errEnd := time.Parse(time.RFC3339, e.End.DateTime)
	if errStart != nil || errEnd != nil || end.Before(start) {
		return false
	}
	start, end = start.In(loc), end.In(loc)
	out.Weekday = start.Weekday().String()
	out.Start, out.End = start.Format(time.RFC3339), end.Format(time.RFC3339)
	return r.holds(start, end)
}

func (t googleTime) local(loc *time.Location) string {
	if day, err := time.Parse(calendarDate, t.Date); err == nil {
		return day.Format(calendarDate)
	}
	at, err := time.Parse(time.RFC3339, t.DateTime)
	if err != nil {
		return ""
	}
	return at.In(loc).Format(time.RFC3339)
}

func responseWord(value string) string {
	switch value {
	case "accepted", "declined", "tentative":
		return value
	case "needsAction":
		return "not answered"
	}
	return ""
}

func (p googlePerson) guest() CalendarGuest {
	return CalendarGuest{Name: untrustedLine(p.Name, 100), Email: untrustedLine(p.Email, 320), Response: responseWord(p.Response)}
}

func (e googleEvent) text() *CalendarText {
	out := &CalendarText{Title: untrustedLine(e.Summary, maxMailLine), Place: untrustedLine(e.Location, maxMailLine), MoreGuests: e.MoreAttendees}
	description, ok := htmlText([]byte(strings.ReplaceAll(e.Description, "\n", "<br>")))
	if ok {
		var long bool
		if out.Description, long = shortened(untrustedText(description), maxCalendarDescription); long {
			out.Description += "…"
		}
	}
	if e.Organizer != nil {
		organizer := e.Organizer.guest()
		out.Organizer = &organizer
	}
	for i, person := range e.Attendees {
		if i == maxCalendarGuests {
			out.MoreGuests = true
			break
		}
		out.Guests = append(out.Guests, person.guest())
	}
	return out
}
