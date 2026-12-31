package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	maxLines  = 200
	maxRaces  = 20
	tailLines = 40
	pipeGrace = 10 * time.Second
)

type part struct {
	name   string
	args   []string
	log    bytes.Buffer
	failed bool
	how    string
}

type findings struct {
	tests    []section
	races    []section
	crash    []string
	finished bool
}

type section struct {
	title string
	lines []string
}

func main() {
	var splits []string
	flag.Func("split", "the tests of one process, less those of the ones before it; may be given again, and a last process runs every other test", func(re string) error {
		splits = append(splits, re)
		return nil
	})
	timeout := flag.String("timeout", "20m", "the time limit of each process")
	flag.Parse()
	if flag.NArg() != 2 || len(splits) == 0 || slices.Contains(splits, "") {
		fmt.Fprintln(os.Stderr, "usage: race-tests -split regexp [-split regexp]... [-timeout duration] package.test directory")
		os.Exit(2)
	}
	program, err := filepath.Abs(flag.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	parts := partsOf(splits, *timeout)
	run(parts, program, flag.Arg(1), os.Stdout)
	if !summarize(parts, os.Stdout) {
		os.Exit(1)
	}
}

func partsOf(splits []string, timeout string) []*part {
	limit := "-test.timeout=" + timeout
	var parts []*part
	for i, split := range splits {
		p := &part{name: "tests matching " + split, args: []string{limit, "-test.run=" + split}}
		if i > 0 {
			p.name = "other " + p.name
			p.args = append(p.args, "-test.skip="+strings.Join(splits[:i], "|"))
		}
		parts = append(parts, p)
	}
	return append(parts, &part{name: "every other test", args: []string{limit, "-test.skip=" + strings.Join(splits, "|")}})
}

func run(parts []*part, program, dir string, live io.Writer) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range parts {
		wg.Go(func() {
			out := &lineWriter{mu: &mu, live: live, log: &p.log}
			cmd := exec.Command(program, p.args...)
			cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = dir, out, out, pipeGrace
			err := cmd.Run()
			out.flush()
			p.failed = err != nil && !errors.Is(err, exec.ErrWaitDelay)
			p.how = "passed"
			if p.failed {
				p.how = err.Error()
			}
		})
	}
	wg.Wait()
}

type lineWriter struct {
	mu   *sync.Mutex
	live io.Writer
	log  *bytes.Buffer
	rest []byte
}

func (w *lineWriter) Write(b []byte) (int, error) {
	w.rest = append(w.rest, b...)
	if end := bytes.LastIndexByte(w.rest, '\n') + 1; end > 0 {
		w.put(w.rest[:end])
		w.rest = append([]byte(nil), w.rest[end:]...)
	}
	return len(b), nil
}

func (w *lineWriter) flush() {
	if len(w.rest) > 0 {
		w.put(append(w.rest, '\n'))
		w.rest = nil
	}
}

func (w *lineWriter) put(lines []byte) {
	w.log.Write(lines)
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = w.live.Write(lines)
}

func summarize(parts []*part, w io.Writer) bool {
	fmt.Fprintln(w, "\n==================== summary (the whole log is above) ====================")
	passed := true
	var names []string
	races := 0
	for _, p := range parts {
		lines := strings.Split(strings.TrimRight(p.log.String(), "\n"), "\n")
		f := read(lines)
		for _, t := range f.tests {
			names = append(names, t.title)
			show(w, "FAIL: "+t.title, t.lines)
		}
		for i, r := range f.races {
			if i == maxRaces {
				fmt.Fprintf(w, "\n%d more data races are in the log above\n", len(f.races)-maxRaces)
				break
			}
			show(w, fmt.Sprintf("data race %d of %d, %s", i+1, len(f.races), p.name), r.lines)
		}
		races += len(f.races)
		switch {
		case p.failed && !f.finished:
			names = append(names, p.name+": stopped before its tests ended"+why(f.crash))
			show(w, p.name+": stopped before its tests ended: "+p.how, orTail(f.crash, lines))
		case p.failed && len(f.tests) == 0 && len(f.races) == 0:
			names = append(names, p.name+": no failed test and no data race")
			show(w, p.name+": no failed test and no data race: "+p.how, orTail(nil, lines))
		}
		passed = passed && !p.failed
	}
	fmt.Fprintln(w)
	for _, p := range parts {
		fmt.Fprintf(w, "%s: %s\n", p.name, p.how)
	}
	for _, name := range names {
		fmt.Fprintf(w, "failed: %s\n", name)
	}
	fmt.Fprintf(w, "data races: %d\n", races)
	return passed
}

func show(w io.Writer, title string, lines []string) {
	fmt.Fprintf(w, "\n===== %s =====\n", title)
	for i, l := range lines {
		if i == maxLines {
			fmt.Fprintf(w, "(%d more lines are in the log above)\n", len(lines)-maxLines)
			return
		}
		fmt.Fprintln(w, l)
	}
}

func orTail(crash, lines []string) []string {
	if len(crash) > 0 {
		return crash
	}
	if len(lines) == 1 && lines[0] == "" {
		return []string{"(it printed nothing)"}
	}
	return lines[max(0, len(lines)-tailLines):]
}

func why(crash []string) string {
	if len(crash) == 0 {
		return ""
	}
	said := ": " + crash[0]
	for _, l := range crash[1:] {
		if l == "" {
			break
		}
		if running, ok := strings.CutPrefix(l, "\t\t"); ok {
			said += ", " + running
		}
	}
	return said
}

func read(lines []string) findings {
	var f findings
	inRace, crashedAt := false, -1
	for i, l := range lines {
		switch {
		case inRace && l == "==================":
			inRace = false
		case l == "WARNING: DATA RACE":
			inRace = true
			f.races = append(f.races, section{lines: []string{l}})
		case inRace:
			race := &f.races[len(f.races)-1]
			race.lines = append(race.lines, l)
		case crashedAt < 0 && startsCrash(l):
			crashedAt = i
		case crashedAt >= 0:
		case l == "PASS" || l == "FAIL":
			f.finished = true
		case strings.HasPrefix(l, "--- FAIL: "):
			f.tests = append(f.tests, section{title: strings.TrimPrefix(l, "--- FAIL: ")})
		case strings.HasPrefix(l, "    ") && len(f.tests) > 0:
			last := &f.tests[len(f.tests)-1]
			last.lines = append(last.lines, l)
		}
	}
	if crashedAt >= 0 && !f.finished {
		f.crash = lines[crashedAt:]
	}
	return f
}

func startsCrash(l string) bool {
	for _, start := range []string{"panic: ", "fatal error: ", "SIGQUIT: ", "SIGSEGV: ", "SIGABRT: "} {
		if strings.HasPrefix(l, start) {
			return true
		}
	}
	return false
}
