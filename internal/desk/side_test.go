package desk

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func sideTab(side string) string {
	return fmt.Sprintf(`{"id":"t1","path":"/w/12/conversations","side":%s}`, side)
}

func sideLayout(side string) []byte {
	return rawLayout("g1", rawGroup("g1", "t1", sideTab(side)))
}

func TestCheckKeepsASideListAtItsEdges(t *testing.T) {
	for name, side := range map[string]string{
		"narrowest":         `{"collapsed":false,"width":200}`,
		"widest":            `{"collapsed":false,"width":600}`,
		"collapsed":         `{"collapsed":true,"width":320}`,
		"collapsed omitted": `{"width":320}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Check(12, sideLayout(side))
			if err != nil {
				t.Fatalf("Check refused a side list at its limit: %v", err)
			}
			again, err := Check(12, got)
			if err != nil || string(again) != string(got) {
				t.Fatalf("stored layout changes when checked again: %s, %v", again, err)
			}
			if !strings.Contains(string(got), `"side":{"collapsed":`) {
				t.Fatalf("side list was not kept: %s", got)
			}
		})
	}
}

func TestCheckRefusesASideListOutsideItsRule(t *testing.T) {
	cases := []struct {
		name   string
		side   string
		reason string
	}{
		{"width below the least", `{"collapsed":false,"width":199}`, "invalid_side"},
		{"width above the most", `{"collapsed":false,"width":601}`, "invalid_side"},
		{"width of zero", `{"collapsed":false,"width":0}`, "invalid_side"},
		{"no width", `{"collapsed":true}`, "invalid_side"},
		{"a negative width", `{"collapsed":false,"width":-300}`, "invalid_side"},
		{"an empty side list", `{}`, "invalid_side"},
		{"width with decimals", `{"collapsed":false,"width":300.5}`, "invalid_json"},
		{"width as text", `{"collapsed":false,"width":"300"}`, "invalid_json"},
		{"collapsed as text", `{"collapsed":"yes","width":300}`, "invalid_json"},
		{"an unknown field", `{"collapsed":false,"width":300,"extra":1}`, "invalid_json"},
		{"an array", `[300]`, "invalid_json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Check(12, sideLayout(tc.side))
			if err == nil {
				t.Fatal("Check accepted the layout")
			}
			if got := reasonOf(t, err); got != tc.reason {
				t.Fatalf("reason = %q, want %q", got, tc.reason)
			}
		})
	}
}

func TestCheckDropsANullSideListAndKeepsALayoutWithoutOneAsItWas(t *testing.T) {
	got, err := Check(12, sideLayout(`null`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "side") {
		t.Fatalf("null side list kept: %s", got)
	}
	plain, err := Check(12, rawLayout("g1", rawGroup("g1", "t1", rawTab("t1", "/w/12/conversations"))))
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != string(got) {
		t.Fatalf("a layout with no side list changed: %s, want %s", plain, got)
	}
}

func TestCheckKeepsSideListsOnSixtyTabsUnderTheCap(t *testing.T) {
	side := `,"side":{"collapsed":true,"width":600}`
	tabs := func(from, count int) []string {
		out := make([]string, 0, count)
		for i := from; i < from+count; i++ {
			out = append(out, fmt.Sprintf(`{"id":"t%d","path":"/w/12/conversations/%d"%s}`, i, i, side))
		}
		return out
	}
	raw := rawLayout("g1", rawSplit("[0.34,0.33,0.33]",
		rawGroup("g1", "t1", tabs(1, 20)...),
		rawGroup("g2", "t21", tabs(21, 20)...),
		rawGroup("g3", "t41", tabs(41, 20)...),
	))
	got, err := Check(12, raw)
	if err != nil {
		t.Fatalf("Check refused sixty tabs with side lists: %v", err)
	}
	if strings.Count(string(got), `"side"`) != 60 {
		t.Fatalf("side lists kept: %d", strings.Count(string(got), `"side"`))
	}
	if len(got) > maxLayoutBytes {
		t.Fatalf("layout is %d bytes", len(got))
	}
}

func TestASavedSideListComesBackAsSavedAndAnInvalidOneWritesNothing(t *testing.T) {
	sqlDB, service := deskService(t)
	ctx := context.Background()
	raw := []byte(`{"v":1,"focus":"g1","root":{"group":"g1","active":"t1","tabs":[{"id":"t1","path":"/w/1/conversations/4","side":{"collapsed":true,"width":320}}]}}`)
	saved, err := service.SaveLayout(ctx, 1, 1, 0, 0, raw)
	if err != nil {
		t.Fatal(err)
	}
	read, err := service.Get(ctx, 1, 1, saved.ID)
	if err != nil || string(read.Layout) != string(raw) {
		t.Fatalf("read %s, err %v, want %s", read.Layout, err, raw)
	}
	bad := []byte(`{"v":1,"focus":"g1","root":{"group":"g1","active":"t1","tabs":[{"id":"t1","path":"/w/1/conversations/4","side":{"collapsed":true,"width":9000}}]}}`)
	if _, err := service.SaveLayout(ctx, 1, 1, saved.ID, saved.Version, bad); reasonOf(t, err) != "invalid_side" {
		t.Fatalf("save of an invalid side list: %v", err)
	}
	var stored string
	var version int64
	if err := sqlDB.QueryRow(`SELECT layout, version FROM desks WHERE id = ?`, saved.ID).Scan(&stored, &version); err != nil {
		t.Fatal(err)
	}
	if stored != string(raw) || version != saved.Version {
		t.Fatalf("stored %s at version %d after a refused save", stored, version)
	}
}
