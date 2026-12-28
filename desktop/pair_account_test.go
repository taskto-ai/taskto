package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const askedCode = "node pair-account --server https://a.example --json\n" + testCode + "\n"

func whoseIs(t *testing.T, panel *Panel, answer string) Overview {
	t.Helper()
	t.Setenv(fakeCode, answer)
	if err := panel.AskWhose(panel.Overview().Offer); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the account was asked for", func() bool { return panel.Overview().Whose != whoseAsking })
	return panel.Overview()
}

func offered(t *testing.T, saved string) (*Panel, func() string) {
	t.Helper()
	panel, seen := says(t, `{"phrase":"one two three"}`)
	t.Setenv(fakeCode, `{"state":"valid","account":"ana@a.example"}`)
	if saved != "" {
		if err := panel.SetServer(saved); err != nil {
			t.Fatal(err)
		}
	}
	panel.offer(pairLink{Server: "https://a.example", Code: testCode})
	return panel, seen
}

func TestALinkToTheSavedServerShowsItsAccountByItself(t *testing.T) {
	panel, seen := offered(t, "https://a.example/")
	eventually(t, "the account was found", func() bool { return panel.Overview().Whose == whoseValid })
	if view := panel.Overview(); view.Account != "ana@a.example" || view.Pending != "https://a.example" || seen() != askedCode {
		t.Fatalf("%+v %q", view.offerAccount, seen())
	}
}

func TestALinkToAnotherServerSendsNothingUntilThePersonAgrees(t *testing.T) {
	for _, saved := range []string{"", "https://b.example", "https://a.example:8443"} {
		panel, seen := offered(t, saved)
		panel.pairingOff = func(server string) bool { t.Errorf("%s was asked", server); return false }
		time.Sleep(100 * time.Millisecond)
		view := panel.Overview()
		if view.Whose != whoseUnasked || seen() != "" {
			t.Fatalf("saved %q: %+v %q", saved, view.offerAccount, seen())
		}
		if _, err := panel.AcceptPairing(view.Offer); !errors.Is(err, errUnchecked) || seen() != "" {
			t.Fatalf("saved %q: accepted unseen: %v %q", saved, err, seen())
		}
		panel.pairingOff = func(string) bool { return false }
		if got := whoseIs(t, panel, `{"state":"valid","account":"ana@a.example"}`); got.Account != "ana@a.example" || seen() != askedCode {
			t.Fatalf("%+v %q", got.offerAccount, seen())
		}
	}
}

func TestDismissingALinkNeverPairs(t *testing.T) {
	for _, saved := range []string{"", "https://a.example"} {
		panel, seen := offered(t, saved)
		offer := panel.Overview().Offer
		panel.DismissPairing(offer)
		if err := panel.AskWhose(offer); !errors.Is(err, errOffer) {
			t.Fatalf("a dismissed link was asked about: %v", err)
		}
		if _, err := panel.AcceptPairing(offer); !errors.Is(err, errOffer) {
			t.Fatalf("a dismissed link was accepted: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
		if view := panel.Overview(); view.Pending != "" || view.offerAccount != (offerAccount{}) || strings.Contains(seen(), "node pair ") {
			t.Fatalf("%+v %q", view, seen())
		}
	}
}

func TestALinkDismissedWhileTheServerIsAskedSendsNoCode(t *testing.T) {
	panel, seen := says(t, "")
	asking, answer := make(chan struct{}), make(chan struct{})
	panel.pairingOff = func(string) bool { close(asking); <-answer; return false }
	if err := panel.SetServer("https://a.example"); err != nil {
		t.Fatal(err)
	}
	panel.offer(pairLink{Server: "https://a.example", Code: testCode})
	<-asking
	panel.DismissPairing(panel.offers)
	close(answer)
	time.Sleep(200 * time.Millisecond)
	if seen() != "" || panel.Overview().offerAccount != (offerAccount{}) {
		t.Fatalf("%q %+v", seen(), panel.Overview().offerAccount)
	}
}

func TestOnlyAKnownAnswerAboutALinkCanBeAccepted(t *testing.T) {
	for name, c := range map[string]struct {
		answer string
		off    bool
		want   offerAccount
		pairs  bool
	}{
		"its account":        {answer: `{"state":"valid","account":"ana@a.example"}`, want: offerAccount{Whose: whoseValid, Account: "ana@a.example"}, pairs: true},
		"an older server":    {answer: `{"state":"unsupported","account":""}`, want: offerAccount{Whose: whoseUnsupported}, pairs: true},
		"a refused code":     {answer: `{"state":"refused","account":""}`, want: offerAccount{Whose: whoseRefused}},
		"no pairing":         {off: true, want: offerAccount{Whose: whosePairingOff}},
		"another word":       {answer: `{"state":"maybe","account":""}`, want: offerAccount{Whose: whoseFailed, Failure: "reply_invalid"}},
		"no account":         {answer: `{"state":"valid","account":""}`, want: offerAccount{Whose: whoseFailed, Failure: "reply_invalid"}},
		"a hidden character": {answer: `{"state":"valid","account":"ana\u202e@a.example"}`, want: offerAccount{Whose: whoseFailed, Failure: "reply_invalid"}},
		"nothing":            {want: offerAccount{Whose: whoseFailed, Failure: "reply_invalid"}},
	} {
		t.Run(name, func(t *testing.T) {
			panel, seen := offered(t, "")
			panel.pairingOff = func(string) bool { return c.off }
			view := whoseIs(t, panel, c.answer)
			if view.offerAccount != c.want {
				t.Fatalf("%+v", view.offerAccount)
			}
			panel.pairingOff = func(string) bool { return false }
			_, err := panel.AcceptPairing(view.Offer)
			if c.pairs != (err == nil) || c.pairs != strings.Contains(seen(), "node pair ") || !c.pairs && !errors.Is(err, errUnchecked) {
				t.Fatalf("%v %q", err, seen())
			}
			if !c.pairs && panel.Overview().Pending == "" {
				t.Fatal("the link was used up")
			}
		})
	}
}

func TestAFailedQuestionAboutALinkCanBeAskedAgain(t *testing.T) {
	panel, _ := offered(t, "")
	t.Setenv(fakeFail, "the server was asked too often")
	if err := os.Unsetenv(fakeCode); err != nil {
		t.Fatal(err)
	}
	offer := panel.Overview().Offer
	if err := panel.AskWhose(offer); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the failure was shown", func() bool { return panel.Overview().Whose == whoseFailed })
	if got := panel.Overview().Failure; got != "the server was asked too often" {
		t.Fatalf("%q", got)
	}
	if view := whoseIs(t, panel, `{"state":"valid","account":"ana@a.example"}`); view.Whose != whoseValid || view.Failure != "" {
		t.Fatalf("%+v", view.offerAccount)
	}
}

func TestAPairedComputerAsksNobodyAboutALink(t *testing.T) {
	panel, seen := says(t, "")
	if err := panel.SetServer("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(panel.stateDir, "credential"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	panel.offer(pairLink{Server: "https://a.example", Code: testCode})
	if err := panel.AskWhose(panel.Overview().Offer); !errors.Is(err, errPaired) {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if seen() != "" {
		t.Fatalf("%q", seen())
	}
}
