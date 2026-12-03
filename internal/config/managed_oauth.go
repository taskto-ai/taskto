package config

import (
	"errors"
	"net/url"
	"strings"
)

func setManagedOAuthURL(c *Config, v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		c.ManagedOAuthURL = ""
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return errors.New("want an https address")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || strings.Contains(v, "#") || (u.Path != "" && u.Path != "/") {
		return errors.New("want an https address with no credentials, path, query or fragment")
	}
	c.ManagedOAuthURL = "https://" + strings.ToLower(u.Host)
	return nil
}
