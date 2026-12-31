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
	"taskto.ai/taskto/internal/db/dbguard"
)

const (
	brandIconPath  = "/api/branding/icon/"
	brandIconLimit = 1 << 20
	defaultBrand   = "taskto.ai"
	brailleBlank   = '\u2800'
)

type Branding struct {
	Name    string `json:"name"`
	IconURL string `json:"icon_url"`
}

func branding(name, version string) Branding {
	b := Branding{Name: plainBrandName(name)}
	if version != "" {
		b.IconURL = brandIconPath + version
	}
	return b
}

func plainBrandName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		switch {
		case r == '\u2028' || r == '\u2029' || r == '\t' || r == '\n' || r == '\r':
			return ' '
		case unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069':
			return -1
		}
		return r
	}, name))
	if strings.IndexFunc(name, visible) < 0 {
		return defaultBrand
	}
	return name
}

func visible(r rune) bool {
	return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) &&
		!unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) && r != brailleBlank
}

func sendBranding(w http.ResponseWriter, b Branding) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(b)
}

func (s *Service) Branding(ctx context.Context) (Branding, error) {
	dbguard.WillConnect()
	var name, version string
	if err := s.db.QueryRowContext(ctx, "SELECT name, version FROM server_branding WHERE id = 1").Scan(&name, &version); err != nil {
		return Branding{}, err
	}
	return branding(name, version), nil
}

func (s *Service) BrandName(ctx context.Context) (string, error) {
	b, err := s.Branding(ctx)
	return b.Name, err
}

func (s *Service) handleBranding(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	b, err := s.Branding(r.Context())
	if err != nil {
		apierr.Internal(w)
		return
	}
	sendBranding(w, b)
}

func (s *Service) handleBrandIcon(w http.ResponseWriter, r *http.Request) {
	var data []byte
	err := s.db.QueryRowContext(r.Context(), `SELECT COALESCE(CASE ? WHEN '32' THEN favicon WHEN '180' THEN touch WHEN '192' THEN medium WHEN '512' THEN large END, icon)
		FROM server_branding WHERE version = ? AND version <> ''`, r.URL.Query().Get("size"), r.PathValue("version")).Scan(&data)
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

type brandImages struct{ icon, favicon, touch, medium, large []byte }

func (b brandImages) equal(other brandImages) bool {
	return bytes.Equal(b.icon, other.icon) && bytes.Equal(b.favicon, other.favicon) && bytes.Equal(b.touch, other.touch) &&
		bytes.Equal(b.medium, other.medium) && bytes.Equal(b.large, other.large)
}

type brandChange struct {
	name        string
	replaceIcon bool
	images      brandImages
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
			c.name = plainBrandName(*value)
		} else {
			c.replaceIcon = true
			if *value != "" {
				var ok bool
				if c.images, ok = brandIcons(*value); !ok {
					apierr.Write(w, http.StatusBadRequest, apierr.CodeBrandIconInvalid, "expected a square PNG up to 1024 pixels and 1 MiB")
					return brandChange{}, false
				}
			}
		}
	}
	return c, true
}

func brandIcons(encoded string) (brandImages, bool) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) > brandIconLimit {
		return brandImages{}, false
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != cfg.Height || cfg.Width > 1024 {
		return brandImages{}, false
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return brandImages{}, false
	}
	return drawnIcons(img)
}

func drawnIcons(img image.Image) (brandImages, bool) {
	b := brandImages{icon: encodedIcon(resizedIcon(img, 128)), favicon: encodedIcon(resizedIcon(img, 32)),
		touch: encodedIcon(onWhite(resizedIcon(img, 180))), medium: encodedIcon(resizedIcon(img, 192)), large: encodedIcon(resizedIcon(img, 512))}
	return b, b.icon != nil && b.favicon != nil && b.touch != nil && b.medium != nil && b.large != nil
}

func onWhite(img *image.RGBA) *image.RGBA {
	for i := 0; i < len(img.Pix); i += 4 {
		rest := 255 - img.Pix[i+3]
		for c := i; c < i+3; c++ {
			img.Pix[c] += min(rest, 255-img.Pix[c])
		}
		img.Pix[i+3] = 255
	}
	return img
}

func encodedIcon(img image.Image) []byte {
	var buf bytes.Buffer
	if png.Encode(&buf, img) != nil {
		return nil
	}
	return buf.Bytes()
}

func resizedIcon(img image.Image, size int) *image.RGBA {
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
	return dst
}

func (s *Service) DrawMissingBrandIcons(ctx context.Context) error {
	var version string
	var icon []byte
	err := s.db.QueryRowContext(ctx, "SELECT version, icon FROM server_branding WHERE version <> '' AND (touch IS NULL OR medium IS NULL OR large IS NULL)").Scan(&version, &icon)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	img, err := png.Decode(bytes.NewReader(icon))
	if err != nil {
		return err
	}
	drawn, ok := drawnIcons(img)
	if !ok {
		return errors.New("serversettings: the icon can't be drawn at the installed app's sizes")
	}
	_, err = s.db.ExecContext(ctx, "UPDATE server_branding SET version = ?, touch = ?, medium = ?, large = ? WHERE version = ?", rand.Text(), drawn.touch, drawn.medium, drawn.large, version)
	return err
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
	var images brandImages
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT name, version, icon, favicon, touch, medium, large, (SELECT id FROM workspaces WHERE is_setup = 1)
		FROM server_branding WHERE id = 1`).Scan(&name, &version, &images.icon, &images.favicon, &images.touch, &images.medium, &images.large, &setup); err != nil {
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
	if c.replaceIcon && !images.equal(c.images) {
		images, version = c.images, ""
		if images.icon != nil {
			version = rand.Text()
		}
		if err := record("brand_icon"); err != nil {
			return Branding{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE server_branding SET name = ?, version = ?, icon = ?, favicon = ?, touch = ?, medium = ?, large = ? WHERE id = 1",
		name, version, images.icon, images.favicon, images.touch, images.medium, images.large); err != nil {
		return Branding{}, err
	}
	return branding(name, version), tx.Commit()
}
