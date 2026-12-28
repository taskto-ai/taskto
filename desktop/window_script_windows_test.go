package main

import "testing"

func TestTheAppsScriptGivesThePageNoGesture(t *testing.T) {
	call, err := evaluated(`a("b")`)
	if want := `{"expression":"a(\"b\")","userGesture":false,"returnByValue":true}`; err != nil || call != want {
		t.Fatalf("the window evaluates %s (%v), want %s", call, err, want)
	}
}

func TestOnlyAYesAnswersThePairingQuestion(t *testing.T) {
	for reply, want := range map[string]bool{
		`{"result":{"type":"boolean","value":true}}`:   true,
		`{"result":{"type":"boolean","value":false}}`:  false,
		`{"result":{"type":"string","value":"true"}}`:  false,
		`{"result":{"type":"number","value":1}}`:       false,
		`{"result":{"type":"object"}}`:                 false,
		`{"result":{"type":"undefined","value":true}}`: false,
		`{"code":-32000,"message":"no page"}`:          false,
		`true`:                                         false,
		``:                                             false,
	} {
		if got := answeredYes(reply); got != want {
			t.Errorf("%s answers %v, want %v", reply, got, want)
		}
	}
}
