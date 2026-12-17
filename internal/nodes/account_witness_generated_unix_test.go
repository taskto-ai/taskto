//go:build linux || darwin

package nodes

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOnlyAnUppercaseGeneratedUIDOfTheDirectoryIsOne(t *testing.T) {
	for s, want := range map[string]bool{
		"B27234FC-FDE5-4DF2-AAB7-3C93189EEE86":  true,
		"FFFFEEEE-DDDD-CCCC-BBBB-AAAA00000059":  true,
		"b27234fc-fde5-4df2-aab7-3c93189eee86":  false,
		"B27234FC-FDE5-4DF2-AAB7-3C93189EEE8":   false,
		"B27234FC-FDE5-4DF2-AAB7-3C93189EEE86 ": false,
		"B27234FCXFDE5-4DF2-AAB7-3C93189EEE86":  false,
		"G27234FC-FDE5-4DF2-AAB7-3C93189EEE86":  false,
		"":                                      false,
		strings.Repeat("A", 36):                 false,
	} {
		if got := validGeneratedUID(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func TestAWitnessWithTheGeneratedUIDsRoundTripsAndABadOneIsRefused(t *testing.T) {
	w := accountWitness{
		NodeLogin: "person", HomeSubvolume: 1, HomeIno: 2, BirthSec: 3,
		NodeGeneratedUID: "B27234FC-FDE5-4DF2-AAB7-3C93189EEE86",
		GateGeneratedUID: "FFFFEEEE-DDDD-CCCC-BBBB-AAAA00000059",
		NodeUID:          501,
		NodeHome:         "/Users/person",
	}
	data, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeAccountWitness(data)
	if err != nil || got != w {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []func(*accountWitness){
		func(w *accountWitness) { w.NodeGeneratedUID = "x" },
		func(w *accountWitness) { w.GateGeneratedUID = strings.ToLower(w.GateGeneratedUID) },
	} {
		changed := w
		bad(&changed)
		data, err = json.Marshal(changed)
		if err != nil {
			t.Fatal(err)
		}
		if got, err = decodeAccountWitness(data); err == nil {
			t.Errorf("accepted %+v", got)
		}
	}
}

func TestAWitnessWithoutTheGeneratedUIDsKeepsItsFormerBytes(t *testing.T) {
	data, err := json.Marshal(accountWitness{NodeLogin: "person", HomeSubvolume: 1, HomeIno: 2, BirthSec: 3, BirthNsec: 4})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"node_login":"person","home_subvolume":1,"home_ino":2,"birth_sec":3,"birth_nsec":4}`
	if string(data) != want {
		t.Fatalf("%s", data)
	}
	if _, err = decodeAccountWitness(data); err != nil {
		t.Fatal(err)
	}
}
