package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAWebviewThatFailsIsExplainedAndEndsTheWindow(t *testing.T) {
	var steps []string
	failed := webviewFailed(
		func() { steps = append(steps, "hide") },
		func(text string) {
			if !strings.Contains(text, "WebView2") || !strings.Contains(text, "no runtime") {
				t.Errorf("%q", text)
			}
			steps = append(steps, "tell")
		},
		func(code int) {
			if code == 0 {
				t.Error("a failure ended as a success")
			}
			steps = append(steps, "exit")
		},
	)
	failed(errors.New("no runtime"))
	if want := []string{"hide", "tell", "exit"}; !slices.Equal(steps, want) {
		t.Fatalf("%q", steps)
	}
}
