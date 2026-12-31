package serversettings

import (
	"context"
	"slices"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/hostaddr"
)

const (
	signInHostCheck = "sign_in_host_check"
	signInHostNames = "sign_in_hosts"
)

func (s *Service) RefuseOtherHosts(ctx context.Context) error {
	if s.host.PublicURL == "" || s.host.PinnedBy("sign-in-host-check") != "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO server_settings (name, value, sealed, updated_by, updated_at) VALUES (?, ?, NULL, NULL, ?)
		ON CONFLICT (name) DO NOTHING`, signInHostCheck, hostaddr.Refuse, s.now().UTC().Format("2006-01-02T15:04:05Z"))
	return err
}

func (s *Service) addOtherHosts(list List) {
	if s.accounts == nil {
		return
	}
	for i := range list.Settings {
		if list.Settings[i].Name == signInHostCheck {
			list.Settings[i].OtherHosts = s.accounts.OtherSignInHosts()
		}
	}
}

func addsHosts(before, after hostaddr.List) bool {
	return slices.ContainsFunc(after, func(a hostaddr.Address) bool { return !before.Covers(a) })
}

func (s *Service) keepsThisHost(ctx context.Context, p plan) error {
	host := auth.RequestHost(ctx)
	if host == "" || p.after.cfg.SignInHostCheckMode() != hostaddr.Refuse {
		return nil
	}
	for _, w := range p.writes {
		switch w.d.Name {
		case signInHostCheck:
			s.mu.RLock()
			running := s.running.Clone()
			s.mu.RUnlock()
			if !signsInAt(running, host) || !signsInAt(p.after.cfg, host) {
				return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: ReasonThisAddress}
			}
		case signInHostNames, "public_url":
			if !signsInAt(p.after.cfg, host) {
				return &Error{Setting: w.d.Name, Kind: KindInvalid, Reason: ReasonThisAddress}
			}
		}
	}
	return nil
}

func signsInAt(cfg config.Config, host string) bool {
	return cfg.PublicURL == "" || hostaddr.Own(cfg.PublicURL, cfg.SignInHostList()).Accepts(host)
}
