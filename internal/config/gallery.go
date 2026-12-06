package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"taskto.ai/taskto/internal/egress"
)

const maxGalleryKeys = 2

const MaxAppGalleryURLLength = 2048

func setAppGalleryURL(c *Config, v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		c.AppGalleryURL = ""
		return nil
	}
	if len(v) > MaxAppGalleryURLLength {
		return errors.New("want an https URL of at most 2048 characters")
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" {
		return errors.New("want an https URL")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return errors.New("want an https URL with no credentials, query or fragment")
	}
	stored := strings.TrimRight(u.String(), "/")
	if len(stored) > MaxAppGalleryURLLength {
		return errors.New("want an https URL of at most 2048 characters once escaped")
	}
	c.AppGalleryURL = stored
	return nil
}

func setAppGalleryKey(c *Config, v string) error {
	keys, err := parseGalleryKeys(v)
	if err != nil {
		return err
	}
	texts := make([]string, len(keys))
	for i, k := range keys {
		texts[i] = base64.StdEncoding.EncodeToString(k)
	}
	c.AppGalleryKey = strings.Join(texts, ",")
	return nil
}

func setAppGalleryEgress(c *Config, v string) error {
	v = strings.TrimSpace(v)
	if v != "" {
		if _, err := egress.Parse(v); err != nil {
			return fmt.Errorf("egress policy: %w", err)
		}
	}
	c.AppGalleryEgress = v
	return nil
}

func parseGalleryKeys(text string) ([]ed25519.PublicKey, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	var keys []ed25519.PublicKey
	for item := range strings.SplitSeq(text, ",") {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(item))
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, errors.New("want base64 Ed25519 public keys of 32 bytes, separated by commas")
		}
		keys = append(keys, ed25519.PublicKey(raw))
	}
	if len(keys) > maxGalleryKeys {
		return nil, fmt.Errorf("want at most %d keys", maxGalleryKeys)
	}
	return keys, nil
}

func (c Config) AppGalleryKeys() []ed25519.PublicKey {
	keys, _ := parseGalleryKeys(c.AppGalleryKey)
	return keys
}

func (c Config) AppGalleryEgressPolicy() egress.Policy {
	public := egress.MustParse("public")
	if strings.TrimSpace(c.AppGalleryEgress) == "" {
		return public
	}
	p, err := egress.Parse(c.AppGalleryEgress)
	if err != nil {
		return public
	}
	return p
}

func validateAppGallery(cfg Config) error {
	if cfg.AppGalleryURL == "" {
		if cfg.AppGalleryKey != "" || cfg.AppGalleryEgress != "" {
			return errors.New("config: the app gallery settings need -app-gallery-url, the catalog's address")
		}
		return nil
	}
	if cfg.AppGalleryKey == "" {
		return errors.New("config: -app-gallery-url needs -app-gallery-key, the public key the catalog is signed with")
	}
	return nil
}
