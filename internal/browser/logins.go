package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
)

var (
	loginCookies = []string{"taskto_session", "__Host-taskto_session"}
	loginPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type cookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

func LoginOf(name, value string) (string, bool) {
	if value == "" || !slices.Contains(loginCookies, name) {
		return "", false
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:]), true
}

func validLogins(logins []string) bool {
	return !slices.ContainsFunc(logins, func(login string) bool { return !loginPattern.MatchString(login) })
}

func (b *instance) logins(ctx context.Context) ([]string, error) {
	var out struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	found, err := b.loginsIn(ctx, "", "Storage.getCookies")
	if err != nil {
		return nil, err
	}
	if err := b.cdp.Call(ctx, "", "Target.getTargets", nil, &out); err != nil {
		return nil, err
	}
	looked := map[string]bool{}
	for _, t := range out.TargetInfos {
		if t.Type != "page" || looked[t.BrowserContextID] {
			continue
		}
		session, err := b.attach(ctx, t.TargetID, false)
		if err == nil {
			var more []string
			more, err = b.loginsIn(ctx, session, "Network.getAllCookies")
			found = append(found, more...)
		}
		if err = noTab(err); errors.Is(err, ErrNoTab) {
			continue
		}
		if err != nil {
			return nil, err
		}
		looked[t.BrowserContextID] = true
	}
	slices.Sort(found)
	return slices.Compact(found), nil
}

func (b *instance) loginsIn(ctx context.Context, session, method string) ([]string, error) {
	var out struct {
		Cookies []cookie `json:"cookies"`
	}
	if err := b.cdp.Call(ctx, session, method, nil, &out); err != nil {
		return nil, err
	}
	var found []string
	for _, c := range out.Cookies {
		if login, ok := LoginOf(c.Name, c.Value); ok {
			found = append(found, login)
		}
	}
	return found, nil
}
