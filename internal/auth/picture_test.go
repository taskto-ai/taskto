package auth

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

const picturePath = "/api/me/picture"

func encodedPicture(t *testing.T, side int, red uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	img.SetNRGBA(0, 0, color.NRGBA{R: red, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pictureRequest(c *client, data []byte) *http.Request {
	r := c.req(http.MethodPut, picturePath, nil)
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Body = io.NopCloser(bytes.NewReader(data))
	r.ContentLength = int64(len(data))
	return r
}

func TestAccountPicture(t *testing.T) {
	tm := newTeam(t, Options{})
	save := func(red uint8) string {
		data := append(encodedPicture(t, 256, red), []byte("untrusted trailer")...)
		res := tm.member.send(pictureRequest(tm.member, data))
		expect(t, res, http.StatusOK)
		version := decode[Me](t, res).User.Picture
		if version == "" || version != decode[Me](t, tm.phone.do("GET", "/api/me", nil)).User.Picture {
			t.Fatal("picture not persisted for the account")
		}
		return picturePath + "/" + version
	}
	path := save(42)
	get := tm.phone.do("GET", path, nil)
	expect(t, get, http.StatusOK)
	if get.Header().Get("Cache-Control") != "no-store" || get.Header().Get("Content-Type") != "image/png" || bytes.Contains(get.Body.Bytes(), []byte("untrusted trailer")) {
		t.Fatal("expected private re-encoded PNG")
	}
	img, err := png.Decode(get.Body)
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r>>8 != 42 {
		t.Fatal("changed picture")
	}
	expect(t, tm.owner.do("GET", path, nil), http.StatusNotFound)
	expect(t, tm.owner.do("DELETE", picturePath, nil), http.StatusOK)
	expect(t, tm.member.do("GET", path, nil), http.StatusOK)
	for _, req := range []*http.Request{tm.member.req("GET", path, nil), pictureRequest(tm.member, encodedPicture(t, 256, 1)), tm.member.req("DELETE", picturePath, nil)} {
		req.Header.Set("Authorization", "Bearer "+tm.token)
		expect(t, tm.member.send(req), http.StatusForbidden)
	}
	expect(t, tm.e.client().do("GET", path, nil), http.StatusUnauthorized)
	next := save(99)
	expect(t, tm.member.do("GET", path, nil), http.StatusNotFound)
	expect(t, tm.member.do("GET", next, nil), http.StatusOK)
	deleted := tm.member.do("DELETE", picturePath, nil)
	expect(t, deleted, http.StatusOK)
	if decode[Me](t, deleted).User.Picture != "" {
		t.Fatal("picture after removal")
	}
	expect(t, tm.phone.do("GET", next, nil), http.StatusNotFound)
}

func TestBadPicturePreservesSavedImage(t *testing.T) {
	tm := newTeam(t, Options{})
	good := encodedPicture(t, 256, 2)
	saved := tm.member.send(pictureRequest(tm.member, good))
	expect(t, saved, http.StatusOK)
	path := picturePath + "/" + decode[Me](t, saved).User.Picture
	oversized := make([]byte, (512<<10)+1)
	copy(oversized, good)
	for _, bad := range [][]byte{[]byte("not an image"), good[:len(good)/2], encodedPicture(t, 257, 1), oversized} {
		expect(t, tm.member.send(pictureRequest(tm.member, bad)), http.StatusBadRequest)
	}
	req := pictureRequest(tm.member, good)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	expect(t, tm.member.send(req), http.StatusForbidden)
	req = pictureRequest(tm.member, good)
	req.Header.Set("Content-Type", "application/json")
	expect(t, tm.member.send(req), http.StatusUnsupportedMediaType)
	expect(t, tm.member.do("GET", path, nil), http.StatusOK)
	tm.disable()
	expect(t, tm.member.do("GET", path, nil), http.StatusUnauthorized)
}

func TestPictureChangeRechecksDisabledAccount(t *testing.T) {
	tm := newTeam(t, Options{})
	good := encodedPicture(t, 256, 42)
	expect(t, tm.member.send(pictureRequest(tm.member, good)), http.StatusOK)
	tm.disable()
	for _, req := range []*http.Request{pictureRequest(tm.member, good), tm.member.req(http.MethodDelete, picturePath, nil)} {
		ctx := audit.WithActor(req.Context(), tm.memberID)
		ctx = context.WithValue(ctx, userKey{}, User{ID: tm.memberID})
		rec := httptest.NewRecorder()
		tm.e.svc.handleChangePicture(rec, req.WithContext(ctx))
		expect(t, rec, http.StatusForbidden)
	}
	if n := tm.e.count(`SELECT count(*) FROM profile_pictures WHERE user_id = ?`, tm.memberID); n != 1 {
		t.Fatalf("pictures after refused writes = %d", n)
	}
}
