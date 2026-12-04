//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/oauthbroker"
)

func issuingBlock(t *testing.T) string {
	t.Helper()
	found := regexp.MustCompile("(?s)\\*\\*Issuing\\*\\*.*?```sh\n(.*?)\n\\s*```").FindStringSubmatch(readRepoFile(t, brokerDocument))
	if found == nil {
		t.Fatalf("%s has no issuing block", brokerDocument)
	}
	lines := strings.Split(found[1], "\n")
	for i, line := range lines {
		lines[i] = strings.TrimLeft(line, " ")
	}
	return strings.Join(lines, "\n")
}

func runIssuing(t *testing.T, dir, id string) string {
	t.Helper()
	cmd := exec.Command("sh", "-eu", "-c", strings.Replace(issuingBlock(t), "id=acme-prod", "id="+id, 1))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the issuing block failed: %v\n%s", err, out)
	}
	return string(out)
}

func fakeHostTools(t *testing.T, dir string) {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	tools := map[string]string{
		"sudo":    "#!/bin/sh\nexec \"$@\"\n",
		"docker":  "#!/bin/sh\nexit 0\n",
		"install": "#!/bin/sh\nfor last; do :; done\ncat > \"$last\"\n",
	}
	for name, body := range tools {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheDocumentedIssuingBlockKeepsEveryEarlierInstanceWhateverTheFileEndsWith(t *testing.T) {
	first := "client-one " + brokercred.DigestHex(strings.Repeat("a", 40))
	for name, start := range map[string]string{
		"no final newline": "# instances\n" + first,
		"a final newline":  "# instances\n" + first + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			fakeHostTools(t, dir)
			if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o755); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "secrets", "instance_tokens")
			if err := os.WriteFile(file, []byte(start), 0o400); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"acme-prod", "acme-test"} {
				out := runIssuing(t, dir, id)
				if !strings.Contains(out, id+".") {
					t.Fatalf("the credential for %s isn't printed: %s", id, out)
				}
			}
			written, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			instances, err := oauthbroker.ParseInstances(written)
			if err != nil {
				t.Fatalf("the broker would not start on the file the block wrote: %v\n%s", err, written)
			}
			if instances.Len() != 3 {
				t.Fatalf("%d instances, want 3:\n%s", instances.Len(), written)
			}
		})
	}
}
