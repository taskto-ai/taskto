package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/providers"
)

func (w *world) onModel(conv int64, provider, tool string, args any) (int, string) {
	w.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tools/"+tool, bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+w.capability(conv))
	r.Header.Set(ModelProviderHeader, provider)
	rec := httptest.NewRecorder()
	w.tools.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func TestAComputersModelReadsNoSpaceKeptOffDevices(t *testing.T) {
	w := newWorld(t)
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.shared, "path": "kept.md", "content": "kept words"})
	w.ok(w.aliceConv, "write_doc", map[string]any{"space_id": w.alicePrivate, "path": "mine.md", "content": "my words"})
	w.exec(`UPDATE spaces SET offline_downloads = 0 WHERE id = ?`, w.shared)
	kept, mine := map[string]any{"space_id": w.shared, "path": "kept.md"}, map[string]any{"space_id": w.alicePrivate, "path": "mine.md"}
	for provider, want := range map[string]int{providers.ComputerProvider(w.alice, 9): http.StatusForbidden, fmt.Sprintf("u%d-own", w.alice): http.StatusOK, "": http.StatusOK} {
		if code, body := w.onModel(w.aliceConv, provider, "read_doc", kept); code != want {
			t.Errorf("%q reads a kept space: %d %s, want %d", provider, code, body, want)
		}
		if code, body := w.onModel(w.aliceConv, provider, "read_doc", mine); code != http.StatusOK {
			t.Errorf("%q reads the person's own space: %d %s", provider, code, body)
		}
	}
}
