package main

import (
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

type guideBlock struct {
	line int
	text string
}

var (
	guideFence   = regexp.MustCompile("^( *)```(\\w*)\\s*$")
	guideHeredoc = regexp.MustCompile(`(?:^|[^<])<<-?\s*['"]?(\w+)`)
	guideComment = regexp.MustCompile(`(?:^|[\s;(])#`)
)

func guideBlocks(text string) []guideBlock {
	var out []guideBlock
	var lines []string
	start, indent, language := 0, "", ""
	for i, line := range strings.Split(text, "\n") {
		fence := guideFence.FindStringSubmatch(line)
		switch {
		case start == 0 && fence != nil:
			start, indent, language, lines = i+1, fence[1], fence[2], nil
		case start != 0 && fence != nil && fence[2] == "":
			if language == "sh" {
				out = append(out, guideBlock{start, strings.Join(lines, "\n") + "\n"})
			}
			start = 0
		case start != 0:
			lines = append(lines, strings.TrimPrefix(line, indent))
		}
	}
	return out
}

func guideCommentLines(b guideBlock) []int {
	var found []int
	var ends []string
	for i, line := range strings.Split(b.text, "\n") {
		if len(ends) > 0 {
			if line == ends[0] {
				ends = ends[1:]
			}
			continue
		}
		if guideComment.MatchString(line) {
			found = append(found, b.line+1+i)
		}
		for _, m := range guideHeredoc.FindAllStringSubmatch(line, -1) {
			ends = append(ends, m[1])
		}
	}
	return found
}

func TestGuideCommandsPasteIntoBashAndZsh(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"deploy/INSTALL.md", "deploy/same-host.md", "docs/install.md", "docs/recovery.md"} {
		blocks := guideBlocks(strings.ReplaceAll(readRepoFile(t, name), "\r\n", "\n"))
		if len(blocks) == 0 {
			t.Errorf("%s has no command blocks", name)
		}
		for _, b := range blocks {
			for _, line := range guideCommentLines(b) {
				t.Errorf("%s:%d: a comment in a command block: zsh runs it as a command when it is pasted, so say it in the text above", name, line)
			}
			for _, shell := range []string{"bash", "zsh"} {
				path, err := exec.LookPath(shell)
				if err != nil || runtime.GOOS == "windows" {
					continue
				}
				cmd := exec.Command(path, "-n")
				cmd.Stdin = strings.NewReader(b.text)
				if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
					t.Errorf("%s:%d: %s doesn't accept the block: %v %s", name, b.line, shell, err, out)
				}
			}
		}
	}
}

func TestGuideCommentsAreFoundOutsideHeredocsOnly(t *testing.T) {
	t.Parallel()
	text := "```sh\nvm <<'EOF'\n# the VM's\nEOF\n# it's here\necho ok # and here\n[ \"$x\" ] <<<\"$y\"\n```\n"
	blocks := guideBlocks(text)
	if len(blocks) != 1 {
		t.Fatalf("blocks = %+v", blocks)
	}
	if got := guideCommentLines(blocks[0]); len(got) != 2 || got[0] != 5 || got[1] != 6 {
		t.Fatalf("comment lines = %v, want 5 and 6", got)
	}
}
