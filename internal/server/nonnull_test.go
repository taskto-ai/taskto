package server

import (
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/apitypes"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/readiness"
)

func TestHealthListsAreNeverNil(t *testing.T) {
	for name, tracker := range map[string]*readiness.Tracker{
		"warming":    readiness.New(nil, readiness.StartTasks()...),
		"no tracker": nil,
	} {
		h := newHandler(t, openDB(t), Options{Ready: tracker})
		var health apitypes.Health
		if err := json.NewDecoder(get(h, "/healthz").Body).Decode(&health); err != nil {
			t.Fatal(err)
		}
		t.Run(name+"/healthz", func(t *testing.T) { nonnull.Require(t, health) })
		var ready apitypes.Readiness
		if err := json.NewDecoder(get(h, "/healthz/ready").Body).Decode(&ready); err != nil {
			t.Fatal(err)
		}
		t.Run(name+"/ready", func(t *testing.T) { nonnull.Require(t, ready) })
	}
}
