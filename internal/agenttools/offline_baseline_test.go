package agenttools

import (
	"bytes"
	"testing"
)

func TestOffTheNodeEveryToolReadsASpaceWithOfflineDownloadsOnOrOff(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	caller := w.caller(w.alice, w.aliceConv)

	onReplies := map[string][]byte{}
	for _, c := range w.sharedReads(seed) {
		out, err := w.callAs(caller, c.tool, c.args)
		requireNoError(t, c.tool+" with offline downloads on", err)
		if len(out) == 0 {
			t.Fatalf("%s: an empty reply", c.tool)
		}
		onReplies[c.tool] = out
	}
	spaces, err := w.callAs(caller, "list_spaces", map[string]any{})
	requireNoError(t, "list_spaces", err)
	if !bytes.Contains(spaces, []byte(`"Team"`)) {
		t.Fatalf("list_spaces = %s", spaces)
	}

	w.setOffline(w.shared, false)
	for _, c := range w.sharedReads(seed) {
		out, err := w.callAs(caller, c.tool, c.args)
		requireNoError(t, c.tool+" with offline downloads off", err)
		if !bytes.Equal(out, onReplies[c.tool]) {
			t.Fatalf("%s changed with the setting off:\n on: %s\noff: %s", c.tool, onReplies[c.tool], out)
		}
	}
	spaces, err = w.callAs(caller, "list_spaces", map[string]any{})
	requireNoError(t, "list_spaces with the setting off", err)
	if !bytes.Contains(spaces, []byte(`"Team"`)) {
		t.Fatalf("list_spaces with the setting off = %s", spaces)
	}
}

func TestOffTheNodeEveryToolWritesASpaceWithOfflineDownloadsOff(t *testing.T) {
	w := newWorld(t)
	seed := w.seedShared()
	w.setOffline(w.shared, false)
	caller := w.caller(w.alice, w.aliceConv)
	for _, c := range w.sharedWrites(seed) {
		_, err := w.callAs(caller, c.tool, c.args)
		requireNoError(t, c.tool, err)
	}
}

func TestOffTheNodeAnotherUsersSpaceIsStillNotFound(t *testing.T) {
	w := newWorld(t)
	w.setOffline(w.bobPrivate, false)
	caller := w.caller(w.alice, w.aliceConv)
	_, err := w.callAs(caller, "list_docs", map[string]any{"space_id": w.bobPrivate})
	if err == nil || err.Error() != "not found" {
		t.Fatalf("err = %v, want not found", err)
	}
}
