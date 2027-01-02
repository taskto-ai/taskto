package main

import (
	"errors"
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

func guideShells() map[string]string {
	shells := map[string]string{}
	if runtime.GOOS == "windows" {
		return shells
	}
	for _, name := range []string{"bash", "zsh"} {
		if path, err := exec.LookPath(name); err == nil {
			shells[name] = path
		}
	}
	return shells
}

func guideParseError(path, text string) string {
	cmd := exec.Command(path, "-n")
	cmd.Stdin = strings.NewReader(text)
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		return string(out)
	}
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || !exit.Exited()) {
		return err.Error()
	}
	return ""
}

func TestGuideCommandsPasteIntoBashAndZsh(t *testing.T) {
	t.Parallel()
	shells := guideShells()
	for _, name := range []string{"deploy/INSTALL.md", "deploy/same-host.md", "docs/install.md", "docs/recovery.md"} {
		blocks := guideBlocks(strings.ReplaceAll(readRepoFile(t, name), "\r\n", "\n"))
		if len(blocks) == 0 {
			t.Errorf("%s has no command blocks", name)
		}
		for _, b := range blocks {
			for _, line := range guideCommentLines(b) {
				t.Errorf("%s:%d: a comment in a command block: zsh runs it as a command when it is pasted, so say it in the text above", name, line)
			}
			for shell, path := range shells {
				if problem := guideParseError(path, b.text); problem != "" {
					t.Errorf("%s:%d: %s doesn't accept the block: %s", name, b.line, shell, problem)
				}
			}
		}
	}
}

func TestGuideParseErrorsAreToldFromANegatedStatus(t *testing.T) {
	t.Parallel()
	for shell, path := range guideShells() {
		for _, text := range []string{
			"! false\n",
			"true \\\n  && ! grep -q x file \\\n  && echo OK\n",
			"exit 3\n",
		} {
			if problem := guideParseError(path, text); problem != "" {
				t.Errorf("%s refuses %q: %s", shell, text, problem)
			}
		}
		for _, text := range []string{
			"echo it's here\n",
			"echo \"open\n",
			"echo a )\n",
			"if true; then echo a\n",
			"! false\necho it's here\n",
			"true && ! false && echo OK\necho a )\n",
		} {
			if guideParseError(path, text) == "" {
				t.Errorf("%s accepts %q", shell, text)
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
