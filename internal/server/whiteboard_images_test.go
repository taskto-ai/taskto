package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/whiteboard"
)

const boardPath = "plan.whiteboard.json"

const maxScans = 32

func newImageStack(t *testing.T, extra ...func(*liveStack, *Options)) *wbStack {
	t.Helper()
	return newWBStack(t, append([]func(*liveStack, *Options){func(_ *liveStack, o *Options) { o.DataDir = o.BackupDataDir }}, extra...)...)
}

func imageOf(n int) string { return fmt.Sprintf("%032x", n) }

func pictureOf(t *testing.T, shade, w, h int) []byte {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = byte((shade + i) & 0xff)
	}
	img.SetGray(0, 0, color.Gray{Y: byte(shade & 0xff)})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (w *wbStack) imageRequest(method, cookie string, space int64, path, id string, data []byte) *httptest.ResponseRecorder {
	w.t.Helper()
	req := httptest.NewRequest(method, w.route(space, path, "/images/"+id), bytes.NewReader(data))
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	sameOrigin(cookie)(req)
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec
}

func (w *wbStack) upload(cookie string, space int64, path, id string, data []byte) (int, string) {
	w.t.Helper()
	rec := w.imageRequest(http.MethodPut, cookie, space, path, id, data)
	return rec.Code, rec.Body.String()
}

func imageOp(element, id, alt string) map[string]any {
	return map[string]any{"op": "add", "element": map[string]any{
		"id": element, "type": "image", "index": "a1", "x": 0, "y": 0, "width": 10, "height": 10,
		"fileId": id, "status": "saved", "scale": []int{1, 1}, "customData": map[string]any{"alt": alt}}}
}

func (w *wbStack) place(cookie string, space int64, path, element, id string, data []byte) {
	w.t.Helper()
	if code, body := w.upload(cookie, space, path, id, data); code != http.StatusOK {
		w.t.Fatalf("upload = %d %s", code, body)
	}
	if code, body := w.ops(cookie, space, path, imageOp(element, id, "")); code != http.StatusOK {
		w.t.Fatalf("add the image = %d %v", code, body)
	}
}

func (w *wbStack) boardWithImage() {
	w.t.Helper()
	w.create(w.bob.cookie, w.team, boardPath)
	w.place(w.bob.cookie, w.team, boardPath, "pic", imageOf(1), pictureOf(w.t, 1, 30, 20))
}

func boardOf(ids ...string) string {
	var elements []string
	for i, id := range ids {
		elements = append(elements, fmt.Sprintf(`{"id":"e%d","type":"image","x":0,"y":0,"width":9,"height":9,"index":"a%d","fileId":%q}`, i, i, id))
	}
	return `{"type":"excalidraw","version":2,"source":"taskto","elements":[` + strings.Join(elements, ",") + `],"appState":{},"files":{}}`
}

func (w *wbStack) imageFile(space int64, id string) string {
	var ws int64
	if err := w.sqlDB.QueryRow(`SELECT workspace_id FROM spaces WHERE id = ?`, space).Scan(&ws); err != nil {
		w.t.Fatal(err)
	}
	return filepath.Join(access.SpaceDir(w.dir, ws, space), ".taskto", "whiteboard-images", id)
}

func (w *wbStack) hasFile(space int64, id string) bool {
	_, err := os.Stat(w.imageFile(space, id))
	return err == nil
}

func (w *wbStack) forward(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

func (w *wbStack) sweep() {
	w.t.Helper()
	if err := w.svc.SweepImages(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *wbStack) readable(cookie string, space int64, path, id string) bool {
	w.t.Helper()
	return w.imageRequest(http.MethodGet, cookie, space, path, id, nil).Code == http.StatusOK
}

func TestEveryImageRouteChecksTheCallersAccess(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	pic := pictureOf(t, 1, 30, 20)
	w.create(w.alice.cookie, w.alice.private, boardPath)
	w.place(w.alice.cookie, w.alice.private, boardPath, "pic", imageOf(1), pic)
	w.addViewer(w.secret, w.bob)
	w.create(w.carol.cookie, w.secret, boardPath)
	w.place(w.carol.cookie, w.secret, boardPath, "pic", imageOf(1), pic)
	for i, c := range []struct {
		who, cookie string
		space       int64
		get, put    int
	}{
		{"no login", "", w.team, 401, 401},
		{"an editor", w.bob.cookie, w.team, 200, 200},
		{"a member of other spaces only", w.carol.cookie, w.team, 404, 404},
		{"a viewer", w.bob.cookie, w.secret, 200, 403},
		{"somebody's private space", w.bob.cookie, w.alice.private, 404, 404},
		{"an admin who is not in the space", w.alice.cookie, w.secret, 404, 404},
	} {
		if got := w.imageRequest(http.MethodGet, c.cookie, c.space, boardPath, imageOf(1), nil).Code; got != c.get {
			t.Errorf("%s: GET = %d, want %d", c.who, got, c.get)
		}
		if got, body := w.upload(c.cookie, c.space, boardPath, imageOf(100+i), pic); got != c.put {
			t.Errorf("%s: PUT = %d %s, want %d", c.who, got, body, c.put)
		}
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_images WHERE space_id IN (?, ?)`, w.secret, w.alice.private); n != 2 {
		t.Errorf("refused uploads left images: %d", n)
	}
	other := strings.Replace(w.route(w.team, boardPath, "/images/"+imageOf(1)), fmt.Sprintf("/workspaces/%d/", w.one), "/workspaces/999/", 1)
	if code, _ := w.browser(w.bob.cookie, http.MethodGet, other, nil); code != http.StatusNotFound {
		t.Errorf("through another workspace = %d", code)
	}
	if code, body := w.browser(w.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/members/%d", w.one, w.team, w.bob.id), nil); code != http.StatusNoContent {
		t.Fatalf("remove bob = %d %v", code, body)
	}
	if w.readable(w.bob.cookie, w.team, boardPath, imageOf(1)) {
		t.Error("a removed member still reads the image")
	}
	if code, _ := w.upload(w.bob.cookie, w.team, boardPath, imageOf(200), pic); code != http.StatusNotFound {
		t.Errorf("a removed member's upload = %d", code)
	}
}

func TestAnArchivedSpacesImagesAreReadAndNotAdded(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	if code, body := w.browser(w.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/spaces/%d", w.one, w.team), map[string]bool{"archived": true}); code != http.StatusOK {
		t.Fatalf("archive = %d %v", code, body)
	}
	if !w.readable(w.bob.cookie, w.team, boardPath, imageOf(1)) {
		t.Error("an archived space's image can't be read")
	}
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(2), pictureOf(t, 2, 9, 9)); code != http.StatusForbidden {
		t.Errorf("upload into an archived space = %d %s", code, body)
	}
}

func TestABoardShowsAndServesOnlyItsOwnImages(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	const other = "other.whiteboard.json"
	w.create(w.bob.cookie, w.team, other)
	w.create(w.bob.cookie, w.bob.private, boardPath)
	for name, at := range map[string]struct {
		space int64
		path  string
	}{"another board of the space": {w.team, other}, "a board of another space": {w.bob.private, boardPath}} {
		if rec := w.imageRequest(http.MethodGet, w.bob.cookie, at.space, at.path, imageOf(1), nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s: GET = %d", name, rec.Code)
		}
		known, unknown := imageOp("pic", imageOf(1), ""), imageOp("pic", imageOf(77), "")
		code, body := w.ops(w.bob.cookie, at.space, at.path, known)
		codeB, bodyB := w.ops(w.bob.cookie, at.space, at.path, unknown)
		if code != http.StatusConflict || body["code"] != "whiteboard_image_missing" || codeB != code || fmt.Sprint(body) != fmt.Sprint(bodyB) {
			t.Errorf("%s: a foreign id = %d %v, one of nothing = %d %v", name, code, body, codeB, bodyB)
		}
		if code, body := w.put(w.bob.cookie, at.space, "new-"+at.path, boardOf(imageOf(1)), ""); code != http.StatusConflict || body["code"] != "whiteboard_image_missing" {
			t.Errorf("%s: a document that names it = %d %v", name, code, body)
		}
		if code, _ := w.put(w.bob.cookie, at.space, "plain.json", boardOf(imageOf(1)), ""); code != http.StatusCreated {
			t.Fatalf("%s: a plain file = %d", name, code)
		}
		if code, body := w.browser(w.bob.cookie, http.MethodPatch, w.doc(at.space, "plain.json"), map[string]any{"to": "sly.whiteboard.json"}); code != http.StatusConflict {
			t.Errorf("%s: a plain file renamed to a whiteboard = %d %v", name, code, body)
		}
	}
	if code, body := w.upload(w.bob.cookie, w.team, other, imageOf(1), pictureOf(t, 1, 30, 20)); code != http.StatusConflict {
		t.Errorf("another board's id uploaded here = %d %s", code, body)
	}
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), pictureOf(t, 9, 30, 20)); code != http.StatusConflict {
		t.Errorf("other bytes under the id of an image = %d %s", code, body)
	}
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), pictureOf(t, 1, 30, 20)); code != http.StatusOK {
		t.Errorf("the same upload again = %d %s", code, body)
	}
	if code, body := w.upload(w.bob.cookie, w.team, "none.whiteboard.json", imageOf(5), pictureOf(t, 1, 30, 20)); code != http.StatusNotFound {
		t.Errorf("an image of a board that isn't there = %d %s", code, body)
	}
}

func TestAnImageOfAnEarlierSpaceWithTheSameIDIsNotServed(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	w.exec(`UPDATE whiteboard_images SET generation = generation + 1000`)
	if w.readable(w.bob.cookie, w.team, boardPath, imageOf(1)) {
		t.Error("an image of another generation of the space is served")
	}
}

func endlessScans(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	at := bytes.Index(data, []byte{0xff, 0xda})
	return slices.Concat(data[:at], bytes.Repeat(data[at:len(data)-2], maxScans+1), data[len(data)-2:])
}

func TestAnImageIsServedAsWhatItsBytesAre(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	rec := w.imageRequest(http.MethodGet, w.bob.cookie, w.team, boardPath, imageOf(1), nil)
	for header, want := range map[string]string{
		"Content-Type": "image/png", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "default-src 'none'; sandbox",
		"Cross-Origin-Resource-Policy": "same-origin", "Cache-Control": "private, no-cache",
		"Content-Disposition": `inline; filename="image-00000000.png"`,
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if _, err := png.Decode(rec.Body); err != nil {
		t.Error(err)
	}
	huge := pictureOf(t, 1, 8, 8)
	binary.BigEndian.PutUint32(huge[16:], 50_000)
	binary.BigEndian.PutUint32(huge[20:], 50_000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	broken := pictureOf(t, 1, 64, 64)
	broken[len(broken)-20] ^= 0xff
	for name, c := range map[string]struct {
		data []byte
		code string
	}{
		"an svg":             {[]byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`), "whiteboard_image_type"},
		"a page":             {[]byte("<!doctype html><script>1</script>"), "whiteboard_image_type"},
		"nothing":            {nil, "whiteboard_image_type"},
		"a broken picture":   {broken, "whiteboard_image_type"},
		"scans without end":  {endlessScans(t), "whiteboard_image_type"},
		"a bomb":             {huge, "whiteboard_image_pixels"},
		"a side too long":    {pictureOf(t, 1, whiteboard.MaxImageSide+1, 1), "whiteboard_image_pixels"},
		"more than 10 MB":    {make([]byte, whiteboard.MaxImageBytes+1), "whiteboard_image_too_large"},
		"a picture of 10 MB": {append(pictureOf(t, 1, 8, 8), make([]byte, whiteboard.MaxImageBytes-200)...), ""},
	} {
		code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(50), c.data)
		if (c.code == "") != (code == http.StatusOK) || !strings.Contains(body, c.code) {
			t.Errorf("%s = %d %s, want %q", name, code, body, c.code)
		}
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_images`); n != 2 {
		t.Errorf("%d images, want the two accepted", n)
	}
}

func TestImagesCountAgainstTheQuota(t *testing.T) {
	limits := quota.Limits{}
	w := newImageStack(t, func(l *liveStack, o *Options) { o.Quota = quota.New(l.sqlDB, limits, l.kb) })
	w.create(w.bob.cookie, w.bob.private, boardPath)
	pic := pictureOf(t, 1, 400, 400)
	w.place(w.bob.cookie, w.bob.private, boardPath, "pic", imageOf(1), pic)
	_, before := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/usage/me", w.one), nil)
	if !strings.Contains(fmt.Sprint(before), "attachments") {
		t.Fatalf("usage = %v", before)
	}
	full := newImageStack(t, func(l *liveStack, o *Options) { o.Quota = quota.New(l.sqlDB, quota.Limits{User: 20 << 10}, l.kb) })
	full.create(full.bob.cookie, full.bob.private, boardPath)
	small := pictureOf(t, 1, 100, 100)
	saved := 0
	for i := range 200 {
		code, body := full.upload(full.bob.cookie, full.bob.private, boardPath, imageOf(i+1), small)
		full.forward(time.Second)
		if code == http.StatusInsufficientStorage && strings.Contains(body, "quota_user") {
			break
		}
		if code != http.StatusOK {
			t.Fatalf("upload = %d %s", code, body)
		}
		saved++
	}
	stored := full.count(`SELECT coalesce(sum(size), 0) FROM whiteboard_images`)
	if saved == 0 || saved == 200 || stored > 20<<10 || full.count(`SELECT count(*) FROM whiteboard_images`) != int64(saved) {
		t.Fatalf("%d images of %d bytes were saved in a quota of 20 KiB", saved, stored)
	}
}

func TestABoardHoldsSoManyImages(t *testing.T) {
	w := newImageStack(t)
	w.create(w.bob.cookie, w.team, boardPath)
	for i := range whiteboard.MaxImages {
		w.forward(time.Second)
		w.place(w.bob.cookie, w.team, boardPath, fmt.Sprintf("e%d", i), imageOf(i+1), pictureOf(t, i, 8, 8))
	}
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(999), pictureOf(t, 3, 9, 9)); code != http.StatusRequestEntityTooLarge || !strings.Contains(body, "whiteboard_images_limit") {
		t.Errorf("one image more = %d %s", code, body)
	}
	if code, body := w.ops(w.bob.cookie, w.team, boardPath, imageOp("again", imageOf(1), "")); code != http.StatusOK {
		t.Errorf("an image already there, shown twice = %d %v", code, body)
	}
	w.exec(`UPDATE whiteboard_images SET width = 16000, height = 10000 WHERE id = ?`, imageOf(1))
	if code, _ := w.ops(w.bob.cookie, w.team, boardPath, map[string]any{"op": "delete", "id": "e1"}); code != http.StatusOK {
		t.Fatal("delete refused")
	}
	w.exec(`UPDATE whiteboard_images SET width = 16000, height = 10000 WHERE id = ?`, imageOf(2))
	if code, body := w.ops(w.bob.cookie, w.team, boardPath, imageOp("back", imageOf(2), "")); code != http.StatusRequestEntityTooLarge || body["code"] != "whiteboard_images_limit" {
		t.Errorf("more pixels than a board holds = %d %v", code, body)
	}
}

func TestAnImageSurvivesMovesAndHistoryAndLeavesOnlyWithItsLastVersion(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	const moved = "folder/renamed.whiteboard.json"
	_, doc := w.browser(w.bob.cookie, http.MethodGet, w.doc(w.team, boardPath), nil)
	if code, body := w.browser(w.bob.cookie, http.MethodPatch, w.doc(w.team, boardPath), map[string]any{"to": moved, "base_version": doc["version"]}); code != http.StatusOK {
		t.Fatalf("move = %d %v", code, body)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, moved); shapeIDs(snap) != "pic" {
		t.Fatalf("an unsaved image was lost by the move: %v", snap)
	}
	if !w.readable(w.bob.cookie, w.team, moved, imageOf(1)) || w.readable(w.bob.cookie, w.team, boardPath, imageOf(1)) {
		t.Error("the image isn't served at the new path only")
	}
	if code, body := w.browser(w.bob.cookie, http.MethodPatch, w.doc(w.team, "folder"), map[string]any{"to": "deep/er"}); code != http.StatusOK {
		t.Fatalf("move the folder = %d %v", code, body)
	}
	const last = "deep/er/renamed.whiteboard.json"
	if _, snap := w.snapshot(w.bob.cookie, w.team, last); shapeIDs(snap) != "pic" || !w.readable(w.bob.cookie, w.team, last, imageOf(1)) {
		t.Error("the image was lost by moving its folder")
	}
	_, history := w.browser(w.bob.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, last), nil)
	with := history["commits"].([]any)[0].(map[string]any)["commit"].(string)
	if code, body := w.ops(w.bob.cookie, w.team, last, map[string]any{"op": "delete", "id": "pic"}); code != http.StatusOK {
		t.Fatalf("delete = %d %v", code, body)
	}
	w.save()
	w.forward(100 * 24 * time.Hour)
	w.sweep()
	if code, body := w.browser(w.bob.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/spaces/%d/restore/%s", w.one, w.team, last), map[string]any{
		"commit": with, "base_version": w.version(last)}); code != http.StatusOK {
		t.Fatalf("restore = %d %v", code, body)
	}
	if _, snap := w.snapshot(w.bob.cookie, w.team, last); shapeIDs(snap) != "pic" || !w.readable(w.bob.cookie, w.team, last, imageOf(1)) {
		t.Fatalf("an older version came back without its image: %v", snap)
	}
	if code, _ := w.ops(w.bob.cookie, w.team, last, map[string]any{"op": "delete", "id": "pic"}); code != http.StatusOK {
		t.Fatal("delete refused")
	}
	w.save()
	for _, path := range []string{last, moved, boardPath} {
		w.sweep()
		if !w.hasFile(w.team, imageOf(1)) {
			t.Fatalf("the image was removed while %s has versions with it", path)
		}
		if code, body := w.browser(w.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, path), map[string]any{}); code != http.StatusOK {
			t.Fatalf("remove the old versions of %s = %d %v", path, code, body)
		}
	}
	w.sweep()
	if w.hasFile(w.team, imageOf(1)) || w.count(`SELECT count(*) FROM whiteboard_images`)+w.count(`SELECT count(*) FROM whiteboard_image_links`) != 0 {
		t.Error("an image no version has is still kept")
	}
}

func TestAMovedBoardNobodyOpenedKeepsItsImagesWithoutTheOldPathsVersions(t *testing.T) {
	w := newImageStack(t)
	const old, moved = "folder/plan.whiteboard.json", "elsewhere/plan.whiteboard.json"
	w.create(w.bob.cookie, w.team, old)
	w.place(w.bob.cookie, w.team, old, "pic", imageOf(1), pictureOf(t, 1, 8, 8))
	w.save()
	if code, body := w.browser(w.bob.cookie, http.MethodPatch, w.doc(w.team, "folder"), map[string]any{"to": "elsewhere"}); code != http.StatusOK {
		t.Fatalf("move the folder = %d %v", code, body)
	}
	if code, body := w.browser(w.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/spaces/%d/history/%s", w.one, w.team, old), map[string]any{}); code != http.StatusOK {
		t.Fatalf("remove the old versions = %d %v", code, body)
	}
	w.forward(100 * 24 * time.Hour)
	w.sweep()
	if _, snap := w.snapshot(w.bob.cookie, w.team, moved); shapeIDs(snap) != "pic" || !w.readable(w.bob.cookie, w.team, moved, imageOf(1)) {
		t.Error("the moved board lost its image")
	}
}

func (w *wbStack) unwatched(space int64, path string) {
	w.t.Helper()
	topic := live.Topic{Kind: whiteboard.Kind, SpaceID: space}
	if err := w.sqlDB.QueryRow(`SELECT id, generation FROM whiteboards WHERE space_id = ? AND path = ?`, space, path).Scan(&topic.ResourceID, &topic.Generation); err != nil {
		w.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for w.hub.Watched(topic) {
		if time.Now().After(deadline) {
			w.t.Fatal("the closed stream is still counted")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (w *wbStack) version(path string) string {
	w.t.Helper()
	_, doc := w.browser(w.alice.cookie, http.MethodGet, w.doc(w.team, path), nil)
	v, _ := doc["version"].(string)
	return v
}

func TestOnlyAnImageNothingNeedsIsRemovedAndNotBeforeAWeek(t *testing.T) {
	w := newImageStack(t)
	w.create(w.bob.cookie, w.team, boardPath)
	up := func(n int) {
		if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(n), pictureOf(t, n, 8, 8)); code != http.StatusOK {
			t.Fatalf("upload = %d %s", code, body)
		}
	}
	up(1)
	w.place(w.bob.cookie, w.team, boardPath, "logged", imageOf(2), pictureOf(t, 2, 8, 8))
	w.sweep()
	w.forward(6 * 24 * time.Hour)
	w.sweep()
	if !w.hasFile(w.team, imageOf(1)) {
		t.Fatal("an image was removed within a week")
	}
	w.forward(2 * 24 * time.Hour)
	stream := w.watch(w.bob.cookie, w.team, boardPath)
	w.sweep()
	if !w.hasFile(w.team, imageOf(1)) {
		t.Fatal("an image was removed while somebody has its board open, and could undo")
	}
	_ = stream.body.Close()
	w.unwatched(w.team, boardPath)
	hold := w.scalar(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by)
		SELECT workspace_id, 'space', id, generation, ? FROM spaces WHERE id = ? RETURNING id`, w.alice.id, w.team)
	w.sweep()
	if !w.hasFile(w.team, imageOf(1)) {
		t.Fatal("an image was removed from a space under a legal hold")
	}
	w.exec(`UPDATE legal_holds SET released_at = strftime('%Y-%m-%dT%H:%M:%fZ', created_at, '+1 second'), released_by = placed_by WHERE id = ?`, hold)
	w.sweep()
	if w.hasFile(w.team, imageOf(1)) {
		t.Error("an unused image stays")
	}
	if !w.hasFile(w.team, imageOf(2)) {
		t.Error("an image of a change not saved yet was removed")
	}
	up(1)
	if code, body := w.ops(w.bob.cookie, w.team, boardPath, imageOp("undone", imageOf(1), "")); code != http.StatusOK {
		t.Errorf("the image uploaded again and placed = %d %v", code, body)
	}
}

func TestManyImagesThatMustStayDontStopTheCleanupOfTheRest(t *testing.T) {
	w := newImageStack(t)
	w.create(w.bob.cookie, w.team, boardPath)
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), pictureOf(t, 1, 8, 8)); code != http.StatusOK {
		t.Fatalf("upload = %d %s", code, body)
	}
	held := w.scalar(`SELECT min(id) FROM spaces WHERE id <> ?`, w.team)
	w.exec(`UPDATE whiteboard_images SET created_at = '2026-01-02T00:00:00.000Z'`)
	w.exec(`WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 1200)
		INSERT INTO whiteboard_images (space_id, generation, id, state, content_type, size, width, height, sha256, created_at)
		SELECT s.id, s.generation, printf('%032x', n.i), 'ready', 'image/png', 1, 1, 1, printf('%064x', n.i), '2026-01-01T00:00:00.000Z'
		FROM n, spaces s WHERE s.id = ?`, held)
	w.exec(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by)
		SELECT workspace_id, 'space', id, generation, ? FROM spaces WHERE id = ?`, w.alice.id, held)
	w.sweep()
	if w.hasFile(w.team, imageOf(1)) {
		t.Error("an unused image waits behind those of a held space")
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_images WHERE space_id = ?`, held); n != 1200 {
		t.Errorf("%d of 1200 images of the held space are left", n)
	}
}

func TestAWriterWhoLosesAccessDuringAnUploadLeavesNothing(t *testing.T) {
	w := newImageStack(t, func(l *liveStack, o *Options) {
		o.Whiteboard.AfterImageWrite = func(string) {
			if _, err := l.sqlDB.Exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, l.team, l.bob.id); err != nil {
				t.Error(err)
			}
		}
	})
	w.create(w.bob.cookie, w.team, boardPath)
	if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), pictureOf(t, 1, 8, 8)); code != http.StatusForbidden {
		t.Errorf("upload = %d %s", code, body)
	}
	if w.hasFile(w.team, imageOf(1)) || w.count(`SELECT count(*) FROM whiteboard_images`) != 0 {
		t.Error("the refused upload left an image")
	}
}

func TestAnUploadCutShortIsCleanedUp(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	w.exec(`INSERT INTO whiteboard_images SELECT space_id, generation, ?, 'writing', content_type, size, width, height, sha256, created_at FROM whiteboard_images`, imageOf(2))
	if err := os.WriteFile(w.imageFile(w.team, imageOf(2))+".tmp", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w.readable(w.bob.cookie, w.team, boardPath, imageOf(2)) {
		t.Error("half an image is served")
	}
	w.forward(25 * time.Hour)
	w.sweep()
	if _, err := os.Stat(w.imageFile(w.team, imageOf(2)) + ".tmp"); !errors.Is(err, os.ErrNotExist) || w.count(`SELECT count(*) FROM whiteboard_images`) != 1 {
		t.Errorf("the upload that was cut short is still there: %v", err)
	}
}

func TestAWhiteboardsFileCarriesItsImages(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	w.save()
	rec := w.stack.request(http.MethodGet, w.route(w.team, boardPath, "/file"), nil, sameOrigin(w.bob.cookie))
	var file struct {
		Elements []struct{ FileID string }
		Files    map[string]struct{ MimeType, ID, DataURL string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &file); err != nil || rec.Code != http.StatusOK || len(file.Elements) != 1 {
		t.Fatalf("the file = %d %v %s", rec.Code, err, rec.Body)
	}
	got := file.Files[file.Elements[0].FileID]
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got.DataURL, "data:image/png;base64,"))
	if err != nil || got.MimeType != "image/png" || !bytes.Equal(raw, w.imageRequest(http.MethodGet, w.bob.cookie, w.team, boardPath, imageOf(1), nil).Body.Bytes()) {
		t.Fatalf("the image in the file is %+v, %v", got, err)
	}
	if code, _ := w.browser(w.carol.cookie, http.MethodGet, w.route(w.team, boardPath, "/file"), nil); code != http.StatusNotFound {
		t.Errorf("a stranger's download = %d", code)
	}
	if code, body := w.put(w.bob.cookie, w.team, "back.whiteboard.json", rec.Body.String(), ""); code != http.StatusBadRequest || body["code"] != "whiteboard_files" {
		t.Errorf("a file with images uploaded as a document = %d %v", code, body)
	}
}

func TestARefusedPictureSaysHowManyPixelsAreAllowed(t *testing.T) {
	w := newImageStack(t)
	w.create(w.bob.cookie, w.team, boardPath)
	huge := pictureOf(t, 1, 8, 8)
	binary.BigEndian.PutUint32(huge[16:], 50_000)
	binary.BigEndian.PutUint32(huge[20:], 50_000)
	binary.BigEndian.PutUint32(huge[29:], crc32.ChecksumIEEE(huge[12:29]))
	for name, data := range map[string][]byte{"too many": huge, "too long": pictureOf(t, 1, whiteboard.MaxImageSide+1, 1)} {
		_, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), data)
		var reply struct{ Params map[string]int }
		if err := json.Unmarshal([]byte(body), &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Params["max_megapixels"] != 24 || reply.Params["max_side"] != whiteboard.MaxImageSide {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestSendingAnImageAgainRepairsItsLostFile(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	for name, spoil := range map[string]func(string) error{
		"lost":      os.Remove,
		"cut short": func(p string) error { return os.Truncate(p, 10) },
	} {
		if err := spoil(w.imageFile(w.team, imageOf(1))); err != nil {
			t.Fatal(err)
		}
		if code, body := w.upload(w.bob.cookie, w.team, boardPath, imageOf(1), pictureOf(t, 1, 30, 20)); code != http.StatusOK {
			t.Fatalf("%s: sent again = %d %s", name, code, body)
		}
		rec := w.imageRequest(http.MethodGet, w.bob.cookie, w.team, boardPath, imageOf(1), nil)
		if _, err := png.Decode(rec.Body); rec.Code != http.StatusOK || err != nil {
			t.Errorf("%s: the image is still %d, %v", name, rec.Code, err)
		}
	}
}

func (w *wbStack) stray(id string, data []byte, age time.Duration) {
	w.t.Helper()
	p := w.imageFile(w.team, id)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	w.mu.Lock()
	at := w.now.Add(-age)
	w.mu.Unlock()
	if err := os.Chtimes(p, at, at); err != nil {
		w.t.Fatal(err)
	}
}

func TestAFileWithNoRowIsCountedAndLeavesLikeAnyOther(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	w.save()
	const day = 24 * time.Hour
	w.stray(imageOf(2), pictureOf(t, 2, 30, 20), 30*day)
	w.stray(imageOf(3), []byte("not an image"), 2*day)
	w.stray(imageOf(4), []byte("not an image"), time.Hour)
	w.stray(imageOf(5)+".tmp", []byte("half"), 2*day)
	w.stray(imageOf(6)+".tmp", []byte("half"), time.Hour)
	w.stray("notes.txt", []byte("somebody's"), 100*day)
	w.sweep()
	for name, want := range map[string]bool{imageOf(1): true, imageOf(2): true, imageOf(3): false, imageOf(4): true, imageOf(5) + ".tmp": false, imageOf(6) + ".tmp": true, "notes.txt": true} {
		if w.hasFile(w.team, name) != want {
			t.Errorf("%s: there = %v", name, !want)
		}
	}
	if n := w.count(`SELECT count(*) FROM whiteboard_images WHERE id = ? AND state = 'ready' AND size > 0`, imageOf(2)); n != 1 {
		t.Error("a file with no row isn't counted")
	}
	w.forward(whiteboard.UnusedImageAge + time.Hour)
	w.sweep()
	if w.hasFile(w.team, imageOf(2)) || !w.hasFile(w.team, imageOf(1)) {
		t.Error("a file no board needs stays, or one that a board needs is gone")
	}
}

func TestAFileWithNoRowStaysWhileSomethingNeedsIt(t *testing.T) {
	const day = 24 * time.Hour
	gone := func(w *wbStack) {
		w.t.Helper()
		if code, body := w.ops(w.bob.cookie, w.team, boardPath, map[string]any{"op": "delete", "id": "pic"}); code != http.StatusOK {
			w.t.Fatalf("delete = %d %v", code, body)
		}
		w.save()
		w.unwatched(w.team, boardPath)
	}
	for name, c := range map[string]struct {
		need  func(w *wbStack)
		stays bool
	}{
		"nothing": {func(w *wbStack) { gone(w); w.exec(`DELETE FROM whiteboard_images`) }, false},
		"an old version": {func(w *wbStack) {
			w.save()
			gone(w)
			w.exec(`DELETE FROM whiteboard_images`)
		}, true},
		"a change not saved yet": {func(w *wbStack) { w.exec(`DELETE FROM whiteboard_images`) }, true},
		"a legal hold": {func(w *wbStack) {
			gone(w)
			w.exec(`DELETE FROM whiteboard_images`)
			w.exec(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation, placed_by)
				SELECT workspace_id, 'space', id, generation, ? FROM spaces WHERE id = ?`, w.alice.id, w.team)
		}, true},
		"an archived space": {func(w *wbStack) {
			gone(w)
			w.exec(`DELETE FROM whiteboard_images`)
			w.exec(`UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`, w.team)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newImageStack(t)
			w.boardWithImage()
			c.need(w)
			for range 3 {
				w.sweep()
				w.forward(30 * day)
			}
			if w.hasFile(w.team, imageOf(1)) != c.stays {
				t.Errorf("there = %v", !c.stays)
			}
		})
	}
}

func TestNoFileIsRemovedFromAHeldOrArchivedSpace(t *testing.T) {
	for name, q := range map[string]string{
		"held":     `INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation) SELECT workspace_id, 'space', id, generation FROM spaces WHERE id = ?`,
		"archived": `UPDATE spaces SET archived_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`,
	} {
		w := newImageStack(t)
		w.boardWithImage()
		w.stray(imageOf(3), []byte("not an image"), 48*time.Hour)
		w.stray(imageOf(5)+".tmp", []byte("half"), 48*time.Hour)
		w.exec(q, w.team)
		w.sweep()
		if !w.hasFile(w.team, imageOf(3)) || !w.hasFile(w.team, imageOf(5)+".tmp") {
			t.Errorf("a file of a space that is %s was removed", name)
		}
	}
}

func TestAnUploadInProgressIsNotAStrayFile(t *testing.T) {
	var w *wbStack
	w = newImageStack(t, func(_ *liveStack, o *Options) {
		o.Whiteboard.AfterImageWrite = func(string) {
			w.forward(23 * time.Hour)
			if err := w.svc.SweepImages(context.Background()); err != nil {
				t.Error(err)
			}
		}
	})
	w.boardWithImage()
	if !w.readable(w.bob.cookie, w.team, boardPath, imageOf(1)) {
		t.Error("the cleanup took an image that was being saved")
	}
}

func TestABackupTakenDuringAnUploadOrARemovalLosesNoImage(t *testing.T) {
	for _, state := range []string{"writing", "removing"} {
		t.Run(state, func(t *testing.T) {
			w := newImageStack(t)
			w.boardWithImage()
			w.save()
			if state == "writing" {
				w.exec(`DELETE FROM whiteboard_image_links`)
			}
			w.exec(`UPDATE whiteboard_images SET state = ?`, state)
			ctx := context.Background()
			var archive bytes.Buffer
			if _, err := backup.Create(ctx, w.dir, "test", &archive, backup.Options{}); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "restored")
			if _, err := backup.Restore(ctx, bytes.NewReader(archive.Bytes()), target); err != nil {
				t.Fatal(err)
			}
			restored, err := db.Open(ctx, filepath.Join(target, db.FileName))
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			later := time.Now().Add(30 * 24 * time.Hour)
			checker := access.New(restored, nil)
			svc := whiteboard.New(restored, knowledge.New(target, knowledge.Options{}), w.hub, checker,
				whiteboard.Options{DataDir: target, Now: func() time.Time { return later }})
			for range 2 {
				if err := svc.SweepImages(ctx); err != nil {
					t.Fatal(err)
				}
				later = later.Add(30 * 24 * time.Hour)
			}
			sp, err := checker.Check(ctx, w.bob.id, w.team)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Snapshot(ctx, sp, boardPath); err != nil {
				t.Fatal(err)
			}
			f, err := svc.OpenImage(ctx, sp, boardPath, imageOf(1))
			if err != nil {
				t.Fatalf("the restored board's image: %v", err)
			}
			_ = f.Close()
		})
	}
}

func TestABackupHoldsEveryImageItsBoardsNeed(t *testing.T) {
	w := newImageStack(t)
	w.boardWithImage()
	w.save()
	w.exec(`UPDATE whiteboard_image_links SET kept = 0`)
	ctx := context.Background()
	var archive bytes.Buffer
	if _, err := backup.Create(ctx, w.dir, "test", &archive, backup.Options{}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	if _, err := backup.Restore(ctx, bytes.NewReader(archive.Bytes()), target); err != nil {
		t.Fatal(err)
	}
	restored, err := db.Open(ctx, filepath.Join(target, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	forget := func(q string) {
		if _, err := restored.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() (n int) {
		if err := restored.QueryRow(`SELECT count(*) FROM whiteboard_image_links WHERE kept = 1`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if kept() != 1 {
		t.Error("a restore doesn't keep an image whose version may have been saved after the database's copy")
	}
	sp, err := access.New(restored, nil).Check(ctx, w.bob.id, w.team)
	if err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{
		"as it was": `SELECT 1`, "a row the backup's database didn't have yet": `DELETE FROM whiteboard_images`, "a link it didn't have yet": `DELETE FROM whiteboard_image_links`,
	} {
		forget(q)
		svc := whiteboard.New(restored, knowledge.New(target, knowledge.Options{}), w.hub, access.New(restored, nil), whiteboard.Options{DataDir: target})
		snap, err := svc.Snapshot(ctx, sp, boardPath)
		if err != nil || rawIDs(snap.Elements) != "pic" {
			t.Fatalf("%s: %v, %v", name, snap, err)
		}
		f, err := svc.OpenImage(ctx, sp, boardPath, imageOf(1))
		if err != nil {
			t.Errorf("%s: the restored board has no image: %v", name, err)
			continue
		}
		_ = f.Close()
	}
	if kept() != 1 {
		t.Error("the image's link isn't kept again")
	}
}
