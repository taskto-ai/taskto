package auth

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"io"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
)

const putPicture = "PUT /api/me/picture"

var RawBodyRoutes = []string{putPicture}

func (s *Service) pictureRoutes(mux *http.ServeMux) {
	own := func(f http.HandlerFunc) http.Handler { return refuseTokens(s.RequireUser(f).ServeHTTP) }
	mux.Handle(putPicture, own(s.handleChangePicture))
	mux.Handle("DELETE /api/me/picture", own(s.handleChangePicture))
	mux.Handle("GET /api/me/picture/{version}", own(s.handlePicture))
}

func (s *Service) handlePicture(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u, _ := UserFrom(r.Context())
	var data []byte
	err := s.db.QueryRowContext(r.Context(), `SELECT png FROM profile_pictures WHERE user_id = ? AND version = ?`, u.ID, r.PathValue("version")).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "picture not found")
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(data)
}

func readPicture(w http.ResponseWriter, r *http.Request) []byte {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 512<<10))
	if err != nil {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 256 || cfg.Height != 256 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	pixels := image.NewNRGBA(img.Bounds())
	draw.Draw(pixels, pixels.Bounds(), img, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, pixels); err != nil {
		return nil
	}
	return buf.Bytes()
}

func (s *Service) handleChangePicture(w http.ResponseWriter, r *http.Request) {
	u, _ := UserFrom(r.Context())
	var data []byte
	if r.Method == http.MethodPut {
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			apierr.Write(w, http.StatusUnsupportedMediaType, apierr.CodeContentType, "send the picture as application/octet-stream")
			return
		}
		data = readPicture(w, r)
		if data == nil {
			apierr.Write(w, http.StatusBadRequest, apierr.CodePictureInvalid, "expected a 256 by 256 PNG up to 512 KiB")
			return
		}
	}
	ctx := r.Context()
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		if data == nil {
			_, err := tx.ExecContext(ctx, `DELETE FROM profile_pictures WHERE user_id = ?`, u.ID)
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO profile_pictures (user_id, version, png) VALUES (?, ?, ?)
			ON CONFLICT(user_id) DO UPDATE SET version = excluded.version, png = excluded.png`, u.ID, rand.Text(), data)
		return err
	})
	if errors.Is(err, errAccountDisabled) {
		accountDisabled(w)
		return
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.writeMe(w, r, http.StatusOK, u)
}
