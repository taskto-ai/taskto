package config

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"strings"
	"testing"
)

func galleryKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pub)
}

func TestTheGalleryIsOffUnlessTheOperatorNamesIt(t *testing.T) {
	cfg, err := Load(nil, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppGalleryURL != "" || len(cfg.AppGalleryKeys()) != 0 || cfg.AppGalleryEgressPolicy().String() != "public" {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestAGalleryNeedsItsURLAndKeyTogether(t *testing.T) {
	key := galleryKey(t)
	userinfo := strings.Join([]string{"someone", "else"}, ":")
	for name, vars := range map[string]map[string]string{
		"a url with no key":       {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/apps"},
		"a key with no url":       {"TASKTO_APP_GALLERY_KEY": key},
		"an egress with no url":   {"TASKTO_APP_GALLERY_EGRESS": "any"},
		"http":                    {"TASKTO_APP_GALLERY_URL": "http://gallery.example.org/apps", "TASKTO_APP_GALLERY_KEY": key},
		"credentials":             {"TASKTO_APP_GALLERY_URL": "https://" + userinfo + "@gallery.example.org/apps", "TASKTO_APP_GALLERY_KEY": key},
		"a query":                 {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/apps?x=1", "TASKTO_APP_GALLERY_KEY": key},
		"an empty query":          {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/apps?", "TASKTO_APP_GALLERY_KEY": key},
		"a fragment":              {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/apps#x", "TASKTO_APP_GALLERY_KEY": key},
		"no host":                 {"TASKTO_APP_GALLERY_URL": "https:///apps", "TASKTO_APP_GALLERY_KEY": key},
		"a key that isn't base64": {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org", "TASKTO_APP_GALLERY_KEY": "%%%"},
		"a key of 31 bytes": {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org",
			"TASKTO_APP_GALLERY_KEY": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 31))},
		"three keys": {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org",
			"TASKTO_APP_GALLERY_KEY": strings.Join([]string{galleryKey(t), galleryKey(t), galleryKey(t)}, ",")},
		"an address longer than the staged one":             {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/" + strings.Repeat("a", MaxAppGalleryURLLength), "TASKTO_APP_GALLERY_KEY": key},
		"an address that grows past the limit once escaped": {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/" + strings.Repeat("a ", MaxAppGalleryURLLength/3), "TASKTO_APP_GALLERY_KEY": key},
		"a bad egress": {"TASKTO_APP_GALLERY_URL": "https://gallery.example.org", "TASKTO_APP_GALLERY_KEY": key, "TASKTO_APP_GALLERY_EGRESS": "nonsense!"},
	} {
		if _, err := Load(nil, env(vars), io.Discard); err == nil {
			t.Errorf("%s: the server would start", name)
		}
	}
}

func TestAGalleryTakesOneOrTwoKeysFromEveryWayOfConfiguring(t *testing.T) {
	one, two := galleryKey(t), galleryKey(t)
	cfg, err := Load(nil, env(map[string]string{"TASKTO_APP_GALLERY_URL": "https://gallery.example.org/apps/", "TASKTO_APP_GALLERY_KEY": one + " , " + two}), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppGalleryURL != "https://gallery.example.org/apps" || len(cfg.AppGalleryKeys()) != 2 || cfg.AppGalleryEgressPolicy().String() != "public" {
		t.Fatalf("config = %+v", cfg)
	}
	file := writeConfig(t, "app_gallery_url = \"https://gallery.example.org\"\napp_gallery_key = \""+one+"\"\napp_gallery_egress = \"any\"\n")
	cfg, err = Load([]string{"-config", file, "-app-gallery-key", two}, env(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got := cfg.AppGalleryKeys()
	if len(got) != 1 || base64.StdEncoding.EncodeToString(got[0]) != two || !cfg.AppGalleryEgressPolicy().IsAny() {
		t.Fatalf("the flag takes precedence over the file: %+v", cfg)
	}
}

func TestAGalleryEgressThatCannotBeReadIsPublic(t *testing.T) {
	for _, v := range []string{"", "  ", "nonsense!", "any, public"} {
		if p := (Config{AppGalleryEgress: v}).AppGalleryEgressPolicy(); p.IsAny() || p.String() != "public" {
			t.Errorf("AppGalleryEgress = %q: policy = %q", v, p.String())
		}
	}
}
