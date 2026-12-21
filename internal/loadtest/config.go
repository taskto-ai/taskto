package loadtest

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var (
	commitPattern   = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	flagNamePattern = regexp.MustCompile(`^-[a-z][a-z0-9-]{0,63}$`)
	ownedFlags      = map[string]bool{"-addr": true, "-data-dir": true, "-insecure-cookies": true}
)

func ServerFlagNames(flags []string) ([]string, error) {
	names := []string{}
	for _, flag := range flags {
		trimmed := strings.TrimLeft(flag, "-")
		if dashes := len(flag) - len(trimmed); dashes < 1 || dashes > 2 {
			return nil, errors.New("-server-flag: each entry is -name or -name=value")
		}
		name, _, _ := strings.Cut(trimmed, "=")
		name = "-" + name
		if !flagNamePattern.MatchString(name) {
			return nil, errors.New("-server-flag: each entry is -name or -name=value")
		}
		if ownedFlags[name] {
			return nil, fmt.Errorf("-server-flag: %s is set by the tool", name)
		}
		names = append(names, name)
	}
	return names, nil
}

func (c Config) Validate() error {
	if c.Commit != "" && !commitPattern.MatchString(c.Commit) {
		return errors.New("-commit: a lowercase hexadecimal commit id of 7 to 64 digits")
	}
	names, err := ServerFlagNames(c.ServerFlags)
	if err != nil {
		return err
	}
	switch c.Scenario {
	case "", ScenarioDocuments:
		if c.DisposableHost {
			return errors.New("-disposable-host is only for -scenario cli_caps")
		}
	case ScenarioCLICaps:
		if c.InboundMessages > 0 {
			return errors.New("-inbound-messages is not for -scenario cli_caps")
		}
		if len(c.Search.Rungs) > 0 {
			return errors.New("-search is not for -scenario cli_caps")
		}
		if c.Chat.Enabled {
			return errors.New("-chat is not for -scenario cli_caps: it starts a server of its own with its own agent runtime")
		}
		if err := c.validateCLICaps(names); err != nil {
			return err
		}
	default:
		return fmt.Errorf("-scenario: %s or %s", ScenarioDocuments, ScenarioCLICaps)
	}
	if err := c.validateChat(); err != nil {
		return err
	}
	if err := c.Search.Validate(); err != nil {
		return err
	}
	if c.WebhookEvents < 0 || c.WebhookEvents > maxEventsRequest {
		return fmt.Errorf("-webhook-events: from 0 to %d", maxEventsRequest)
	}
	if c.InboundMessages < 0 || c.InboundMessages > maxEventsRequest {
		return fmt.Errorf("-inbound-messages: from 0 to %d", maxEventsRequest)
	}
	if c.WebhookSendTimeout < 0 {
		return errors.New("-webhook-send-timeout: zero for the default, or a positive duration")
	}
	if c.URL == "" {
		if c.CredentialsFile != "" || c.Workspace != 0 || c.AllowSyntheticWrites || c.ConfirmTarget != "" {
			return errors.New("-credentials-file, -workspace, -allow-synthetic-writes and -confirm-target are only for -url")
		}
		return nil
	}
	if len(c.ServerFlags) > 0 {
		return errors.New("-server-flag is only for a server the tool starts")
	}
	if c.CredentialsFile == "" {
		return errors.New("-url needs -credentials-file")
	}
	if c.Workspace <= 0 {
		return errors.New("-url needs -workspace, the id of the workspace to fill")
	}
	if !c.AllowSyntheticWrites {
		return errors.New("-url needs -allow-synthetic-writes: the run creates users, spaces and documents on that server")
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("-url: an http or https URL")
	}
	if !isLoopback(u.Hostname()) && c.ConfirmTarget != u.Host {
		return fmt.Errorf("-url is not on loopback: -confirm-target must be the URL's host and port, %s", u.Host)
	}
	return nil
}
