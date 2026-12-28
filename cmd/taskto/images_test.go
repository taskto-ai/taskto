//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fakeRegistryDocker = `#!/bin/sh
case "$1 $2" in
"manifest inspect")
	[ -e "$FAKE/$(basename "$3")" ] && exit 0
	echo "manifest unknown" >&2
	exit 1
	;;
"push "*)
	echo "$(basename "$2")" >>"$FAKE/pushes"
	if [ -e "$FAKE/lands-but-fails" ]; then
		: >"$FAKE/$(basename "$2")"
		echo "unknown blob" >&2
		exit 1
	fi
	if [ "$(grep -c "^$(basename "$2")$" "$FAKE/pushes")" -le "$FAIL_FIRST" ]; then
		echo "unknown blob" >&2
		exit 1
	fi
	: >"$FAKE/$(basename "$2")"
	;;
esac
`

func runImagePush(t *testing.T, failFirst string, present ...string) (string, []string, error) {
	t.Helper()
	bin, fake := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeRegistryDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(present, "pushes") {
		if err := os.WriteFile(filepath.Join(fake, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", filepath.Join("..", "..", ".github", "scripts", "images.sh"))
	cmd.Env = []string{
		"PATH=" + bin + ":/usr/bin:/bin", "TMPDIR=" + t.TempDir(), "FAKE=" + fake, "FAIL_FIRST=" + failFirst, "PUSH_RETRY_SECONDS=0",
		"REGISTRY=registry.example", "REGISTRY_TOKEN=test", "DOCKER_HOST=unix:///nowhere",
		"GITHUB_REPOSITORY_OWNER=owner", "GITHUB_REPOSITORY=owner/taskto", "GITHUB_SERVER_URL=https://forge.example",
		"GITHUB_SHA=abc", "GITHUB_REF=refs/heads/main", "GITHUB_EVENT_NAME=push",
	}
	out, err := cmd.CombinedOutput()
	pushes, readErr := os.ReadFile(filepath.Join(fake, "pushes"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(out), strings.Fields(string(pushes)), err
}

func TestAnImagePushThatFailsOnceIsTriedAgain(t *testing.T) {
	out, pushes, err := runImagePush(t, "1")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "taskto:abc taskto:abc taskto-cli-worker:abc taskto-cli-worker:abc taskto-backup:abc taskto-backup:abc taskto-oauth-broker:abc taskto-oauth-broker:abc taskto-terminal:abc taskto-terminal:abc"
	if got := strings.Join(pushes, " "); got != want {
		t.Errorf("pushed %q, want %q", got, want)
	}
}

func TestAnImagePushThatKeepsFailingEndsInAnError(t *testing.T) {
	out, pushes, err := runImagePush(t, "9")
	if err == nil {
		t.Fatalf("the script passed\n%s", out)
	}
	if got := strings.Join(pushes, " "); got != "taskto:abc taskto:abc taskto:abc" {
		t.Errorf("pushed %q, want three attempts of the first image", got)
	}
}

func TestAnImageTagInTheRegistryIsNeverPushedAgain(t *testing.T) {
	out, pushes, err := runImagePush(t, "0", "taskto-backup:abc")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := strings.Join(pushes, " "); got != "taskto:abc taskto-cli-worker:abc taskto-oauth-broker:abc taskto-terminal:abc" {
		t.Errorf("pushed %q, want the four images that weren't there", got)
	}
}

func TestAnImageTagThatLandedInAFailedPushIsNotPushedAgain(t *testing.T) {
	out, pushes, err := runImagePush(t, "0", "lands-but-fails")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := strings.Join(pushes, " "); got != "taskto:abc taskto-cli-worker:abc taskto-backup:abc taskto-oauth-broker:abc taskto-terminal:abc" {
		t.Errorf("pushed %q, want each image once", got)
	}
}
