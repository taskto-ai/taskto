package agenttools

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var tinyPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

func (w *world) image(conv int64, args any) (*httptest.ResponseRecorder, ImageReply) {
	w.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tools/read_doc", bytes.NewReader(raw))
	r.Header.Set("Authorization", "Bearer "+w.capability(conv))
	rec := httptest.NewRecorder()
	w.tools.ServeHTTP(rec, r)
	var reply ImageReply
	if rec.Header().Get("Content-Type") == ImageReplyType {
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			w.t.Fatal(err)
		}
	}
	return rec, reply
}

func TestReadDocReturnsAnImage(t *testing.T) {
	w := newWorld(t)
	sp := w.alicePrivate
	w.seed(sp, w.one, "shots/Pixel.PNG", tinyPNG)

	rec, reply := w.image(w.aliceConv, map[string]any{"space_id": sp, "path": "shots/Pixel.PNG"})
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != ImageReplyType {
		t.Fatalf("reply = %d %s %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if reply.Image.MIME != "image/png" || !bytes.Equal(reply.Image.Data, tinyPNG) {
		t.Fatalf("image = %s, %d bytes", reply.Image.MIME, len(reply.Image.Data))
	}
	var meta map[string]any
	if err := json.Unmarshal(reply.Meta, &meta); err != nil || meta["path"] != "shots/Pixel.PNG" || meta["mime"] != "image/png" || meta["size"] != float64(len(tinyPNG)) || meta["version"] == "" {
		t.Fatalf("meta = %s, %v", reply.Meta, err)
	}

	content, err := w.tools.CallContent(t.Context(), Caller{Workspace: w.one, User: w.alice, Conversation: w.aliceConv}, "read_doc", json.RawMessage(`{"space_id":`+itoa(sp)+`,"path":"shots/Pixel.PNG"}`))
	if err != nil || content.Image == nil || content.Image.MIME != "image/png" || !bytes.Equal(content.Image.Data, tinyPNG) {
		t.Fatalf("CallContent = %+v, %v", content, err)
	}
}

func TestReadDocImageRefusals(t *testing.T) {
	w := newWorld(t)
	sp := w.alicePrivate
	w.seed(sp, w.one, "fake.png", []byte("not an image at all"))
	w.seed(sp, w.one, "huge.png", append(append([]byte(nil), tinyPNG...), bytes.Repeat([]byte{0}, 5<<20)...))
	w.seed(sp, w.one, "edge.webp", append([]byte("RIFF\x00\x00\x00\x00WEBP"), bytes.Repeat([]byte{0}, 64)...))

	for _, name := range []string{"fake.png", "huge.png"} {
		rec, _ := w.image(w.aliceConv, map[string]any{"space_id": sp, "path": name})
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Header().Get("Content-Type"), "taskto.image") {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec, reply := w.image(w.aliceConv, map[string]any{"space_id": sp, "path": "edge.webp"})
	if rec.Code != http.StatusOK || reply.Image.MIME != "image/webp" {
		t.Errorf("edge.webp: %d %s", rec.Code, rec.Body.String())
	}
}

func TestReadDocImageIsolation(t *testing.T) {
	w := newWorld(t)
	first := w.seed(w.bobPrivate, w.one, "bob.png", tinyPNG)
	w.seed(w.alicePrivate2, w.two, "elsewhere.png", tinyPNG)
	w.seed(w.alicePrivate, w.one, "mine.png", tinyPNG)

	for _, args := range []map[string]any{
		{"space_id": w.bobPrivate, "path": "bob.png"},
		{"space_id": w.bobPrivate, "path": "bob.png", "at": first.Commit},
		{"space_id": w.alicePrivate2, "path": "elsewhere.png"},
	} {
		rec, _ := w.image(w.aliceConv, args)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "iVBOR") {
			t.Errorf("%v: %d %s", args, rec.Code, rec.Body.String())
		}
	}
	if rec, _ := w.image(w.bobConv, map[string]any{"space_id": w.alicePrivate, "path": "mine.png"}); rec.Code != http.StatusNotFound {
		t.Errorf("bob reading alice's image: %d %s", rec.Code, rec.Body.String())
	}
	if rec, _ := w.image(w.bobConv, map[string]any{"space_id": w.bobPrivate, "path": "bob.png"}); rec.Code != http.StatusOK {
		t.Errorf("bob reading his own image: %d %s", rec.Code, rec.Body.String())
	}
}
