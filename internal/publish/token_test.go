package publish

import (
	"testing"

	"taskto.ai/taskto/internal/serverkey"
)

func TestProtectedTokensUseTheirOwnHashDomain(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{key: key}
	token, hash, _, err := s.newToken("team")
	if err != nil {
		t.Fatal(err)
	}
	if hash != s.protectedHash(token) || hash == s.hash(token) {
		t.Fatal("a protected token must use only the protected hash domain")
	}
}
