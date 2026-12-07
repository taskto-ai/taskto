package apps

import (
	"testing"
	"time"
)

func pinClock(t *testing.T, at time.Time) {
	t.Helper()
	was := seriesNow
	seriesNow = func() time.Time { return at }
	t.Cleanup(func() { seriesNow = was })
}

func utcCalendar() Calendar { return CalendarIn(time.UTC) }
