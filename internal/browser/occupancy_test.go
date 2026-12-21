package browser

import "testing"

func TestOccupancyReportsTheSessionsAndTheCap(t *testing.T) {
	m := NewManager(Config{Host: &LocalHost{}, Max: 3})
	t.Cleanup(m.Close)
	if running, limit := m.Occupancy(); running != 0 || limit != 3 {
		t.Fatalf("running %d, limit %d", running, limit)
	}
	d := NewManager(Config{Host: &LocalHost{}})
	t.Cleanup(d.Close)
	if _, limit := d.Occupancy(); limit != 4 {
		t.Fatalf("the default cap is %d", limit)
	}
}
