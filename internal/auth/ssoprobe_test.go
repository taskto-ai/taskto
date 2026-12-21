package auth

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/serverkey"
)

func TestTheSSOProbeOpensASealedSecretWithItsKeyOnly(t *testing.T) {
	ctx := context.Background()
	st, e := newStore(t)
	if p, err := SSOSealedProbe(ctx, e.db, st.key); err != nil || p.Found {
		t.Fatalf("probe of no providers = %+v, %v", p, err)
	}
	if _, _, err := put(t, st, input(secretOf(storeSecret))); err != nil {
		t.Fatal(err)
	}
	if p, err := SSOSealedProbe(ctx, e.db, st.key); err != nil || !p.Found || !p.Opened {
		t.Fatalf("probe with the key = %+v, %v", p, err)
	}
	other, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if p, err := SSOSealedProbe(ctx, e.db, other); err != nil || !p.Found || p.Opened {
		t.Fatalf("probe with another key = %+v, %v", p, err)
	}
	if p, err := SSOSealedProbe(ctx, e.db, nil); err != nil || !p.Found || p.Opened {
		t.Fatalf("probe with no key = %+v, %v", p, err)
	}
}
