//go:build !windows

package privcheck

import "testing"

func TestElevatedIDs(t *testing.T) {
	for _, c := range []struct {
		uid, euid int
		want      bool
	}{{1000, 1000, false}, {0, 0, true}, {1000, 0, true}, {0, 1000, true}, {1000, 1001, true}} {
		if elevatedIDs(c.uid, c.euid) != c.want {
			t.Errorf("uid %d, euid %d: want %v", c.uid, c.euid, c.want)
		}
	}
}
