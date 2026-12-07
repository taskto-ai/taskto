package apps

import (
	"context"
	"net/http"
	"sync"
	"time"

	"taskto.ai/taskto/internal/auth"
)

const TimeZoneHeader = "X-Time-Zone"

type Calendar struct {
	now time.Time
}

func CalendarIn(loc *time.Location) Calendar {
	if loc == nil {
		loc = time.UTC
	}
	return Calendar{now: seriesNow().In(loc)}
}

func (c Calendar) Day() string { return c.now.Format("2006-01-02") }

func (c Calendar) Month() string { return c.now.Format("2006-01") }

const maxCachedZones = 512

var (
	zonesMu sync.Mutex
	zones   = map[string]*time.Location{}
)

func zoneNamed(name string) *time.Location {
	if name == "" {
		return time.UTC
	}
	zonesMu.Lock()
	known, ok := zones[name]
	zonesMu.Unlock()
	if ok {
		return known
	}
	loc, err := auth.LoadTimeZone(name)
	if err != nil {
		return time.UTC
	}
	zonesMu.Lock()
	if len(zones) < maxCachedZones {
		zones[name] = loc
	}
	zonesMu.Unlock()
	return loc
}

type zoneKey struct{}

func withViewerZone(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		loc := zoneNamed(r.Header.Get(TimeZoneHeader))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), zoneKey{}, loc)))
	})
}

func calendarOf(ctx context.Context) Calendar {
	loc, _ := ctx.Value(zoneKey{}).(*time.Location)
	return CalendarIn(loc)
}
