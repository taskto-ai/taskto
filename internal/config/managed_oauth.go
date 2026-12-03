package config

import (
	"errors"
	"net/url"
	"strconv"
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
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return errors.New("want a TCP port from 1 to 65535")
		}
	}
	c.ManagedOAuthURL = "https://" + strings.ToLower(u.Host)
	return nil
}
