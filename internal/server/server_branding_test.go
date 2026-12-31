package server

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func brandPNG(t *testing.T, width, height int, shade uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	img.SetRGBA(0, 0, color.RGBA{R: shade, A: 255})
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	data.WriteString("private trailer")
	return base64.StdEncoding.EncodeToString(data.Bytes())
}

func TestBrandingPublicAnswerIconsAuditAndReset(t *testing.T) {
	s, _ := productionSettingsStack(t, []string{"-kb-max-file-size", "9MiB"})
	path := settingsPath(s.two) + "/branding"
	public := func(name string) string {
		t.Helper()
		rec := s.request(http.MethodGet, "/api/branding", nil)
		body := decode(rec)
		url, ok := body["icon_url"].(string)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || len(body) != 2 || body["name"] != name || !ok || strings.Contains(rec.Body.String(), "<") {
			t.Fatalf("public reply: %d %s", rec.Code, rec.Body)
		}
		return url
	}
	if public("taskto.ai") != "" {
		t.Fatal("unexpected default icon")
	}
	const name = "<em>Oak & Pine</em>"
	save := func(change map[string]string) string {
		t.Helper()
		code, body := s.browser(s.alice.cookie, http.MethodPatch, path, change)
		if code != http.StatusOK || body["name"] != name || body["icon_url"] != public(name) {
			t.Fatalf("save: %d %v", code, body)
		}
		return body["icon_url"].(string)
	}
	change := map[string]string{"name": " " + name + " ", "icon": brandPNG(t, 64, 64, 255)}
	url := save(change)
	if url == "" || save(change) != url || s.settingEvents() != 2 {
		t.Fatal("saving the same branding changed its version or audit history")
	}
	for suffix, size := range map[string]int{"": 128, "?size=32": 32, "?size=180": 180, "?size=192": 192, "?size=512": 512, "?size=9999": 128} {
		rec := s.request(http.MethodGet, url+suffix, nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" || bytes.Contains(rec.Body.Bytes(), []byte("private trailer")) {
			t.Fatalf("icon: %d %v", rec.Code, rec.Header())
		}
		img, err := png.Decode(rec.Body)
		if err != nil || img.Bounds() != image.Rect(0, 0, size, size) {
			t.Fatalf("icon at %d: %v", size, err)
		}
		if red, _, _, _ := img.At(0, 0).RGBA(); red == 0 {
			t.Fatal("missing icon pixels")
		}
		if red, _, _, alpha := img.At(size-1, size-1).RGBA(); size == 180 && (red != 0xffff || alpha != 0xffff) || size != 180 && alpha != 0 {
			t.Fatalf("the transparent corner at %d: red %x, alpha %x", size, red, alpha)
		}
	}
	next := save(map[string]string{"icon": brandPNG(t, 64, 64, 50)})
	if next == url || s.request(http.MethodGet, url, nil).Code != http.StatusNotFound {
		t.Fatal("old version still served")
	}
	code, body := s.browser(s.alice.cookie, http.MethodDelete, path, nil)
	if code != http.StatusOK || body["name"] != "taskto.ai" || body["icon_url"] != "" || public("taskto.ai") != "" || s.request(http.MethodGet, next, nil).Code != http.StatusNotFound {
		t.Fatalf("reset: %d %v", code, body)
	}
	events := s.savedEvents()
	want := []string{"brand_name", "brand_icon", "brand_icon", "brand_name", "brand_icon"}
	if len(events) != len(want) {
		t.Fatalf("unexpected events: %v", events)
	}
	for i, event := range events {
		if event.workspace != s.one || event.actor != s.alice.id || len(event.details) != 2 || event.details["setting"] != want[i] || event.details["sealed"] != false {
			t.Fatalf("event %d: %v", i, event)
		}
	}
}

func oversizedPNG(t *testing.T) string {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(brandPNG(t, 32, 32, 1))
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(append(data, make([]byte, (1<<20)+1-len(data))...))
}

func TestBrandingRejectsNonOperatorsLineBreaksAndInvalidImages(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	path := settingsPath(s.one) + "/branding"
	other := settingsPath(s.createWorkspace(s.bob.cookie, "Other")) + "/branding"
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		body := map[string]string{"name": "Changed"}
		s.refused(s.bob.cookie, method, other, body, http.StatusForbidden, "operator_only")
		if code, reply := s.api(token, method, path, body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("token: %d %v", code, reply)
		}
	}
	for _, name := range []string{"<b>Oak</b>\nPine", "Oak\r", "a\u2028b", strings.Repeat("ä", 65)} {
		s.refused(s.alice.cookie, http.MethodPatch, path, map[string]string{"name": name}, http.StatusBadRequest, "brand_name_invalid")
	}
	for _, icon := range []string{
		"!",
		base64.StdEncoding.EncodeToString([]byte("<svg/>")),
		oversizedPNG(t),
		brandPNG(t, 20, 21, 1),
		brandPNG(t, 1025, 1025, 1),
		brandPNG(t, 128, 128, 1)[:64],
	} {
		s.refused(s.alice.cookie, http.MethodPatch, path, map[string]string{"name": "Changed", "icon": icon}, http.StatusBadRequest, "brand_icon_invalid")
	}
	s.exec(`CREATE TRIGGER branding_audit BEFORE INSERT ON audit_events WHEN NEW.action='server_setting_changed' AND json_extract(NEW.details, '$.setting') = 'brand_icon' BEGIN SELECT RAISE(ABORT,'audit down'); END`)
	s.refused(s.alice.cookie, http.MethodPatch, path, map[string]string{"name": "Changed", "icon": brandPNG(t, 32, 32, 255)}, http.StatusInternalServerError, "internal")
	if s.settingEvents() != 0 || decode(s.request(http.MethodGet, "/api/branding", nil))["name"] != "taskto.ai" {
		t.Fatal("a refusal changed the name or wrote an event")
	}
}

func TestTheInstalledAppsManifestIsPublicAndFollowsTheBranding(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	path := settingsPath(s.one) + "/branding"
	manifest := func() map[string]any {
		t.Helper()
		rec := s.request(http.MethodGet, "/manifest.webmanifest", nil)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
			t.Fatalf("manifest: %d %v", rec.Code, rec.Header())
		}
		return decode(rec)
	}
	built := manifest()
	_, saved := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]string{"name": "Oak & Pine", "icon": brandPNG(t, 64, 64, 255)})
	branded := manifest()
	if branded["name"] != "Oak & Pine" || branded["id"] != built["id"] || branded["scope"] != built["scope"] || branded["start_url"] != built["start_url"] || len(branded) != len(built) {
		t.Fatalf("manifest: %v", branded)
	}
	for _, icon := range branded["icons"].([]any) {
		src := icon.(map[string]any)["src"].(string)
		if !strings.HasPrefix(src, saved["icon_url"].(string)) || s.request(http.MethodGet, src, nil).Code != http.StatusOK {
			t.Fatalf("icon %s isn't public", src)
		}
	}
	s.browser(s.alice.cookie, http.MethodDelete, path, nil)
	if !reflect.DeepEqual(manifest(), built) {
		t.Fatal("a reset didn't restore the manifest")
	}
}

func TestBrandingDropsWhatReordersTextAndNeverLeavesAnInvisibleName(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	path := settingsPath(s.one) + "/branding"
	for given, want := range map[string]string{
		"Oak\u202eeniP\u202c":       "OakeniP",
		"\u2067Oak\u2069":           "Oak",
		"\u200fשלום":                "\u200fשלום",
		"\u200b\u200e":              "taskto.ai",
		"A":                         "A",
		"\u202e \u202c":             "taskto.ai",
		"\u200b \u200b":             "taskto.ai",
		"\ufe0f":                    "taskto.ai",
		"\u034f":                    "taskto.ai",
		"\u3164\u2800":              "taskto.ai",
		"☂":                         "☂",
		"👩\u200d💻 \"Oak\" </title>": "👩\u200d💻 \"Oak\" </title>",
	} {
		if _, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]string{"name": given}); body["name"] != want {
			t.Errorf("%q: %v", given, body["name"])
		}
	}
	s.exec("UPDATE server_branding SET name = 'Oak' || char(13,10) || 'Bcc: x' || char(8238)")
	if name := decode(s.request(http.MethodGet, "/api/branding", nil))["name"]; name != "Oak  Bcc: x" {
		t.Errorf("a stored line break reached the name: %q", name)
	}
}

func TestAnIconFromBeforeTheInstalledAppsSizesIsDrawnAtANewAddress(t *testing.T) {
	s, settings := productionSettingsStack(t, nil)
	s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one)+"/branding", map[string]string{"icon": brandPNG(t, 64, 64, 255)})
	s.exec("UPDATE server_branding SET touch = NULL, medium = NULL, large = NULL")
	icon := func() (string, int) {
		t.Helper()
		url := decode(s.request(http.MethodGet, "/api/branding", nil))["icon_url"].(string)
		img, err := png.Decode(s.request(http.MethodGet, url+"?size=512", nil).Body)
		if err != nil {
			t.Fatal(err)
		}
		return url, img.Bounds().Dx()
	}
	old, width := icon()
	if width != 128 {
		t.Fatal("the row isn't an old one")
	}
	s.exec("CREATE TRIGGER full BEFORE UPDATE ON server_branding BEGIN SELECT RAISE(ABORT, 'full'); END")
	if err := settings.DrawMissingBrandIcons(t.Context()); err == nil {
		t.Fatal("a failed save passed")
	}
	if url, width := icon(); url != old || width != 128 {
		t.Fatalf("after a failed save: %s %d", url, width)
	}
	s.exec("DROP TRIGGER full")
	if err := settings.DrawMissingBrandIcons(t.Context()); err != nil {
		t.Fatal(err)
	}
	drawn, width := icon()
	if drawn == old || width != 512 || s.request(http.MethodGet, old+"?size=512", nil).Code != http.StatusNotFound {
		t.Fatalf("the small picture's address, cached for a year, is still in use: %s %d", drawn, width)
	}
	if err := settings.DrawMissingBrandIcons(t.Context()); err != nil {
		t.Fatal(err)
	}
	if again, _ := icon(); again != drawn {
		t.Fatal("a later start changed the address again")
	}
}
