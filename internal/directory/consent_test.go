package directory

import (
	"testing"
	"time"
)

func TestAConsentAttemptExpiresIsUsedOnceAndBelongsToOneLogin(t *testing.T) {
	var p pendings
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	actor := Actor{Workspace: 1, User: 2, Session: 3}
	if !p.put(now, "state", pending{actor: actor, expires: now.Add(consentTTL)}) {
		t.Fatal("not stored")
	}
	for name, try := range map[string]func() bool{
		"another person":  func() bool { _, ok := p.match(now, "state", 9, 3, false); return ok },
		"another session": func() bool { _, ok := p.match(now, "state", 2, 9, false); return ok },
		"another state":   func() bool { _, ok := p.match(now, "other", 2, 3, false); return ok },
	} {
		if try() {
			t.Errorf("%s matched", name)
		}
	}
	var late pendings
	late.put(now, "state", pending{actor: actor, expires: now.Add(consentTTL)})
	if _, ok := late.match(now.Add(consentTTL), "state", 2, 3, false); ok {
		t.Error("an expired attempt matched")
	}
	if _, ok := p.match(now, "state", 2, 3, true); !ok {
		t.Fatal("the right login didn't match")
	}
	if _, ok := p.match(now, "state", 2, 3, true); ok {
		t.Fatal("an attempt was used twice")
	}
	if p.put(now, "second", pending{actor: actor, expires: now.Add(consentTTL)}) {
		t.Fatal("a second attempt began while an exchange was in progress for the workspace")
	}
	p.finish("state")
	if !p.put(now, "second", pending{actor: actor, expires: now.Add(consentTTL)}) {
		t.Fatal("a finished exchange still blocks")
	}
	if !p.put(now, "third", pending{actor: Actor{Workspace: 1, User: 2, Session: 3}, expires: now.Add(consentTTL)}) {
		t.Fatal("a new attempt didn't replace the old one")
	}
	if _, ok := p.match(now, "second", 2, 3, false); ok {
		t.Fatal("the replaced attempt is still open")
	}
}

func TestOnlyAnHttpsPublicAddressMakesARedirectAddress(t *testing.T) {
	for address, want := range map[string]string{
		"https://taskto.example.test":       "https://taskto.example.test" + CallbackPath,
		"https://taskto.example.test/":      "https://taskto.example.test" + CallbackPath,
		"http://taskto.example.test":        "",
		"https://user@taskto.example.test":  "",
		"https://taskto.example.test?x=1":   "",
		"https://taskto.example.test/#frag": "",
		"":                                  "",
		"taskto.example.test":               "",
	} {
		s := &Service{publicURL: address}
		got, ok := s.redirectURI()
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", address, got, ok)
		}
	}
}
