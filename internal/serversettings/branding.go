package serversettings

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const (
	brandIconPath  = "/api/branding/icon/"
	brandIconLimit = 1 << 20
	defaultBrand   = "taskto.ai"
)

type Branding struct {
	Name    string `json:"name"`
	IconURL string `json:"icon_url"`
}

func branding(name, version string) Branding {
	b := Branding{Name: name}
	if version != "" {
		b.IconURL = brandIconPath + version
	}
	return b
}

func sendBranding(w http.ResponseWriter, b Branding) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(b)
}

func (s *Service) handleBranding(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var name, version string
	if err := s.db.QueryRowContext(r.Context(), "SELECT name, version FROM server_branding WHERE id = 1").Scan(&name, &version); err != nil {
		apierr.Internal(w)
		return
	}
	sendBranding(w, branding(name, version))
}

func (s *Service) handleBrandIcon(w http.ResponseWriter, r *http.Request) {
	var data []byte
	err := s.db.QueryRowContext(r.Context(), `SELECT CASE WHEN ? THEN favicon ELSE icon END
		FROM server_branding WHERE version = ? AND version <> ''`, r.URL.Query().Get("size") == "32", r.PathValue("version")).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "icon not found")
		return
	}
	if err != nil {
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

type brandChange struct {
	name          string
	replaceIcon   bool
	icon, favicon []byte
}

func decodeBrandChange(w http.ResponseWriter, r *http.Request) (brandChange, bool) {
	if r.Method == http.MethodDelete {
		return brandChange{name: defaultBrand, replaceIcon: true}, true
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(base64.StdEncoding.EncodedLen(brandIconLimit)+4096)))
	if err != nil || !utf8.Valid(data) {
		return brandChange{}, badBody(w)
	}
	fields, err := exactObject(data, "name", "icon")
	if err != nil || len(fields) == 0 {
		return brandChange{}, badBody(w)
	}
	var c brandChange
	for key, raw := range fields {
		var value *string
		if json.Unmarshal(raw, &value) != nil || value == nil {
			return brandChange{}, badBody(w)
		}
		if key == "name" {
			if strings.IndexFunc(*value, func(r rune) bool {
				return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
			}) >= 0 || utf8.RuneCountInString(*value) > 64 {
				apierr.Write(w, http.StatusBadRequest, apierr.CodeBrandNameInvalid, "expected a single line of up to 64 characters")
				return brandChange{}, false
			}
			c.name = strings.TrimSpace(*value)
			if c.name == "" {
				c.name = defaultBrand
			}
		} else {
			c.replaceIcon = true
			if *value != "" {
				c.icon, c.favicon = brandIcons(*value)
				if c.icon == nil || c.favicon == nil {
					apierr.Write(w, http.StatusBadRequest, apierr.CodeBrandIconInvalid, "expected a square PNG up to 1024 pixels and 1 MiB")
					return brandChange{}, false
				}
			}
		}
	}
	return c, true
}

func brandIcons(encoded string) ([]byte, []byte) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) > brandIconLimit {
		return nil, nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != cfg.Height || cfg.Width > 1024 {
		return nil, nil
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, nil
	}
	return resizedIcon(img, 128), resizedIcon(img, 32)
}

func resizedIcon(img image.Image, size int) []byte {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	width := img.Bounds().Dx()
	for y := range size {
		for x := range size {
			x0, y0 := x*width/size, y*width/size
			x1, y1 := max(x0+1, (x+1)*width/size), max(y0+1, (y+1)*width/size)
			var red, green, blue, alpha, samples uint32
			for j := y0; j < y1; j++ {
				for i := x0; i < x1; i++ {
					samples++
					r, g, b, a := img.At(i, j).RGBA()
					red, green, blue, alpha = red+r, green+g, blue+b, alpha+a
				}
			}
			average := func(sum uint32) uint8 { return uint8(min(255, (sum/samples)>>8)) }
			dst.SetRGBA(x, y, color.RGBA{R: average(red), G: average(green), B: average(blue), A: average(alpha)})
		}
	}
	var buf bytes.Buffer
	if png.Encode(&buf, dst) != nil {
		return nil
	}
	return buf.Bytes()
}

func (s *Service) handleBrandingChange(w http.ResponseWriter, r *http.Request) {
	c, ok := decodeBrandChange(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	b, err := s.changeBranding(r.Context(), u.ID, c)
	if err != nil {
		writeFailure(w, r, err)
		return
	}
	sendBranding(w, b)
}

func (s *Service) changeBranding(ctx context.Context, actor int64, c brandChange) (Branding, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Branding{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.requireOperator(ctx, tx, actor); err != nil {
		return Branding{}, err
	}
	var name, version string
	var icon, favicon []byte
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT name, version, icon, favicon, (SELECT id FROM workspaces WHERE is_setup = 1)
		FROM server_branding WHERE id = 1`).Scan(&name, &version, &icon, &favicon, &setup); err != nil {
		return Branding{}, err
	}
	record := func(setting string) error {
		return audit.Record(ctx, tx, audit.Event{Workspace: setup, Actor: actor, Action: audit.ServerSettingChanged,
			TargetType: audit.TargetWorkspace, Target: setup, Details: audit.Details{"setting": setting, "sealed": false}})
	}
	if c.name != "" && name != c.name {
		name = c.name
		if err := record("brand_name"); err != nil {
			return Branding{}, err
		}
	}
	if c.replaceIcon && (!bytes.Equal(icon, c.icon) || !bytes.Equal(favicon, c.favicon)) {
		icon, favicon, version = c.icon, c.favicon, ""
		if icon != nil {
			version = rand.Text()
		}
		if err := record("brand_icon"); err != nil {
			return Branding{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE server_branding SET name = ?, version = ?, icon = ?, favicon = ? WHERE id = 1", name, version, icon, favicon); err != nil {
		return Branding{}, err
	}
	return branding(name, version), tx.Commit()
}
