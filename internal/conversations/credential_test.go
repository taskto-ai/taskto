package conversations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func syntheticKey() string {
	return strings.Join([]string{"sk", "-proj-", "Ab3dE5gH7jK9mN1pQ3sT5vW7yZ9bC1dE3fG5hJ7k"}, "")
}

func TestAMessageOrANoteWithACredentialIsRefusedBeforeItReachesTheAgent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	agent := c.agentIDForTest(t, e)
	messages := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	notes := notesPath(ws, c.ID)

	secrets := []string{
		"use " + syntheticKey() + " for the call",
		"Authorization: Bearer " + "a1b2c3d4e5f6g7h8i9j0k1l2m3n4",
		"-----BEGIN RSA PRIVATE" + " KEY-----\nMIIEow",
	}
	for _, text := range secrets {
		for name, url := range map[string]string{"message": messages, "note": notes} {
			rec := owner.expect(http.StatusBadRequest, http.MethodPost, url, map[string]any{"content": text})
			if code := decode[map[string]any](t, rec)["code"]; code != string(apierr.CodeCredentialInMessage) {
				t.Errorf("%s %q: code = %v", name, text, code)
			}
			if strings.Contains(rec.Body.String(), text) {
				t.Errorf("%s: the refusal repeats the credential", name)
			}
		}
	}

	e.rt.mu.Lock()
	sent, noted := len(e.rt.inputs[agent]), len(e.rt.notes[agent])
	e.rt.mu.Unlock()
	if sent != 0 || noted != 0 {
		t.Fatalf("the agent runtime got %d messages and %d notes of credentials", sent, noted)
	}

	owner.expect(http.StatusAccepted, http.MethodPost, messages, map[string]any{"content": "fixed in commit 3f786850e387550fdab836ed7e6dc881de23001b, password: required"})
	owner.expect(http.StatusAccepted, http.MethodPost, notes, map[string]any{"content": "ask for the token: expired, sign in again"})
}
