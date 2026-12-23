//go:build linux || darwin

package nodeterminals

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/shellterm"
)

const openSignIn = `{"user":7,"kind":"sign_in","folder":"home","cli":"codex","slot":3,"cols":90,"rows":30}`

func (r *rig) signIn() string {
	r.t.Helper()
	got := r.do("POST", "/terminals", openSignIn)
	var opened OpenReply
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &opened) != nil {
		r.t.Fatalf("open: %d %s", got.status, got.body)
	}
	return opened.ID
}

func TestASignInRunsItsOwnCommandInPlaceOfAShellAndEndsWithIt(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	id := r.signIn()
	if seen, _ := r.until(id, "one more question?"); !strings.Contains(seen, `["codex" "--account" "3"] one`) {
		t.Fatalf("it runs %q", seen)
	}
	if list := r.list(); len(list.Terminals) != 1 || list.Terminals[0].Kind != KindSignIn {
		t.Fatalf("%+v", list)
	}
	if got := r.typed(id, 1, "echo left-$((40+2)); exec sh\n"); got.status != http.StatusOK {
		t.Fatalf("typed: %d %s", got.status, got.body)
	}
	seen, after := r.until(id, "answered")
	r.endsFor(id, shellterm.Exited)
	for {
		got := r.output(id, after)
		if got.status != http.StatusOK {
			r.wants("a sign-in that is over", got, http.StatusGone, "ended")
			break
		}
		seen += got.body
		after = got.start + int64(len(got.body))
	}
	if strings.Contains(seen, "left-42") {
		t.Fatalf("a shell read what was typed: %q", seen)
	}
	r.wants("typing after it", r.typed(id, 2, "id\n"), http.StatusGone, "ended")
}

func TestASignInTakesAnAgentAndANumberAndNothingElse(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	with := func(old, new string) string { return strings.Replace(openSignIn, old, new, 1) }
	for name, body := range map[string]string{
		"no agent":          with(`"cli":"codex",`, ``),
		"no number":         with(`"slot":3,`, ``),
		"a null agent":      with(`"codex"`, `null`),
		"a number as text":  with(`:3`, `:"3"`),
		"a broken number":   with(`:3`, `:3.5`),
		"another folder":    with(`"home"`, `"00000000000000a1"`),
		"a command":         with(`{`, `{"command":"sh",`),
		"arguments":         with(`{`, `{"args":["-c"],`),
		"a size of nothing": with(`90`, `0`),
		"another agent":     with(`codex`, `antigravity`),
		"a program":         with(`codex`, `sh`),
		"a path":            with(`codex`, `../codex`),
		"no such number":    with(`:3`, `:0`),
		"a tenth account":   with(`:3`, `:10`),
		"a wrapped number":  with(`:3`, `:4294967299`),
		"a shell's agent":   strings.Replace(with(`"sign_in"`, `"shell"`), `"slot":3,`, ``, 1),
		"a shell's number":  strings.Replace(with(`"sign_in"`, `"shell"`), `"cli":"codex",`, ``, 1),
	} {
		r.wants(name, r.do("POST", "/terminals", body), http.StatusBadRequest, "invalid")
	}
	if n := r.opens.Load(); n != 0 || len(r.list().Terminals) != 0 {
		t.Fatalf("%d folders opened", n)
	}
}

func TestASignInObeysTheSwitchAndTheLeaseOfAShell(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	r.on.Store(false)
	r.wants("with the switch off", r.do("POST", "/terminals", openSignIn), http.StatusForbidden, "terminals_off")
	r.on.Store(true)
	id := r.signIn()
	r.until(id, "one more question?")
	r.clock.add(Lease + time.Second)
	r.endsFor(id, EndedLease)
	id = r.signIn()
	r.on.Store(false)
	r.endsFor(id, EndedOff)
}
