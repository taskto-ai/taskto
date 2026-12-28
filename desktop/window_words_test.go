package main

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func fakeSpeaker(args []string) int {
	if args[0] != "-window" {
		fmt.Println(wordThisComputer)
		return 0
	}
	app, err := takeOutput()
	if err != nil {
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		return 1
	}
	page := exec.Command(self, "page")
	page.Stdout = os.Stdout
	fmt.Println(wordThisComputer)
	if page.Run() != nil {
		return 1
	}
	sayTo(app, wordThisComputer)()
	return 0
}

func TestOnlyTheClosedWordsReachTheApp(t *testing.T) {
	heard := make(chan string, 20)
	listener := &wordListener{words: windowWords{wordThisComputer: func() { heard <- "this computer" }}}
	long := strings.Repeat("x", 5000)
	for _, said := range []string{
		"", " ", "this_computer ", " this_computer", "this_computer\r", "This_Computer", "this_computer https://evil.example",
		"this_computer\x00", "show", "end", "taskto://pair", long + "this_computer", "this_computer" + long, strings.Repeat("this_computer", 9),
	} {
		_, _ = listener.Write([]byte(said + "\n"))
	}
	_, _ = listener.Write([]byte("this_computer"))
	select {
	case word := <-heard:
		t.Fatalf("something else was taken for %q", word)
	case <-time.After(100 * time.Millisecond):
	}
	_, _ = listener.Write([]byte("\nthis_"))
	_, _ = listener.Write([]byte("computer\n"))
	for range 2 {
		select {
		case <-heard:
		case <-time.After(10 * time.Second):
			t.Fatal("the word was not heard")
		}
	}
}

func TestOnlyTheFramesControlCanSpeakToTheApp(t *testing.T) {
	t.Setenv(fakeMode, "speaks")
	heard := make(chan struct{}, 20)
	gone := make(chan bool, 1)
	var printed strings.Builder
	window := &tasktoWindow{program: os.Args[0], output: &printed, words: windowWords{wordThisComputer: func() { heard <- struct{}{} }}, gone: func(failed bool) { gone <- failed }}
	if err := window.open("https://a.example"); err != nil {
		t.Fatal(err)
	}
	if <-gone {
		t.Fatal("the window's process failed")
	}
	eventually(t, "the control was heard", func() bool { return len(heard) > 0 })
	time.Sleep(100 * time.Millisecond)
	if len(heard) != 1 {
		t.Errorf("the app heard %d words, want the control's only", len(heard))
	}
	if got := strings.Count(printed.String(), string(wordThisComputer)); got != 2 {
		t.Errorf("what the window's process and its page printed is not in the log: %q", printed.String())
	}
}

func TestTheAppHearsOfAWindowThatWentByItselfOnly(t *testing.T) {
	for mode, want := range map[string][]bool{"refuses": {true}, "speaks": {false}, "window": nil} {
		t.Setenv(fakeMode, mode)
		gone := make(chan bool, 5)
		window := &tasktoWindow{program: os.Args[0], output: &strings.Builder{}, gone: func(failed bool) { gone <- failed }}
		if err := window.open("https://a.example"); err != nil {
			t.Fatal(err)
		}
		if want == nil {
			if err := window.open("https://b.example"); err != nil {
				t.Fatal(err)
			}
			window.close()
			time.Sleep(100 * time.Millisecond)
		} else {
			eventually(t, mode+" ended", func() bool { return len(gone) > 0 })
		}
		if window.isOpen() {
			t.Errorf("%s: a window that is gone counts as open", mode)
		}
		var got []bool
		for len(gone) > 0 {
			got = append(got, <-gone)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: told %v, want %v", mode, got, want)
		}
	}
}

func TestThePressedWayToTheFoldersShowsThemEachTime(t *testing.T) {
	panel := &Panel{client: newLocalClient(os.Args[0], func() {}), stateDir: t.TempDir(), settings: settingsFile{t.TempDir() + "/settings.json"}}
	listener := &wordListener{words: windowWords{wordFolders: panel.askForFolders}}
	if asked := panel.Overview().Folders; asked != 0 {
		t.Fatalf("asked for %d times before a press", asked)
	}
	_, _ = listener.Write([]byte("folders /home\nfolders \nFolders\n"))
	time.Sleep(50 * time.Millisecond)
	if asked := panel.Overview().Folders; asked != 0 {
		t.Fatalf("something else was taken for the word: %d", asked)
	}
	for want := 1; want <= 2; want++ {
		_, _ = listener.Write([]byte("folders\n"))
		eventually(t, "the folders were asked for", func() bool { return panel.Overview().Folders == want })
	}
}
