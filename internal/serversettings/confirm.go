package serversettings

import (
	"net/http"
	"net/netip"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
)

const (
	EgressPhrase  = "allow private network"
	ProxiesPhrase = "trust these addresses"

	ForwardedIgnored  = "ignored"
	ForwardedRead     = "read"
	ForwardedUnusable = "unusable"
)

type Proof struct {
	Confirm        string
	ConfirmAddress string
	Request        *http.Request
}

func (s *Service) confirm(d Descriptor, before, after config.Config, proof *Proof) (bool, error) {
	if proof == nil {
		return false, &Error{Setting: d.Name, Kind: KindProof}
	}
	if d.Name == "trusted_proxies" {
		return s.confirmProxies(d, before, after, proof)
	}
	if !isEgress(d) {
		return false, nil
	}
	if !egress.Widens(egressOf(d, before), egressOf(d, after)) {
		return false, nil
	}
	if proof.Confirm != EgressPhrase {
		return true, &Error{Setting: d.Name, Kind: KindConfirm, Reason: ReasonPhrase}
	}
	return true, nil
}

func isEgress(d Descriptor) bool {
	switch d.Name {
	case "provider_egress_workspace", "provider_egress_personal", "integration_egress":
		return true
	}
	return false
}

func egressOf(d Descriptor, c config.Config) egress.Policy {
	switch d.Name {
	case "integration_egress":
		return c.IntegrationEgressPolicy()
	}
	value, _ := c.Value(d.Flag)
	p, _ := egress.Parse(value)
	return p
}

func (s *Service) confirmProxies(d Descriptor, before, after config.Config, proof *Proof) (bool, error) {
	next := after.TrustedProxyPrefixes()
	if len(next) == 0 {
		return false, nil
	}
	if proof.Request == nil {
		return false, &Error{Setting: d.Name, Kind: KindConfirm, Reason: ReasonAddress}
	}
	read := auth.ReadClient(proof.Request, next)
	if read.PeerTrusted && (!read.ChainRead || !read.ChainClean) {
		return false, &Error{Setting: d.Name, Kind: KindConfirm, Reason: ReasonChain}
	}
	if proof.ConfirmAddress != read.Address {
		return false, &Error{Setting: d.Name, Kind: KindConfirm, Reason: ReasonAddress}
	}
	wide := trustWidens(before.TrustedProxyPrefixes(), next)
	if wide && proof.Confirm != ProxiesPhrase {
		return true, &Error{Setting: d.Name, Kind: KindConfirm, Reason: ReasonPhrase}
	}
	return wide, nil
}

func trustWidens(old, next []netip.Prefix) bool {
	for _, p := range next {
		covered := false
		for _, o := range old {
			if o.Bits() <= p.Bits() && o.Contains(p.Addr()) {
				covered = true
				break
			}
		}
		if !covered {
			return true
		}
	}
	return false
}

type Preview struct {
	Peer      string `json:"peer"`
	Address   string `json:"address"`
	LimitKey  string `json:"limit_key"`
	Forwarded string `json:"forwarded"`
	Current   string `json:"current_address"`
	Widens    bool   `json:"widens"`
	Phrase    string `json:"phrase"`
}

func (s *Service) PreviewProxies(r *http.Request, value string, saved config.Config) (Preview, error) {
	prefixes, err := config.ParseTrustedProxies(value)
	if err != nil {
		return Preview{}, &Error{Setting: "trusted_proxies", Kind: KindInvalid, Reason: ReasonRejected}
	}
	read := auth.ReadClient(r, prefixes)
	s.mu.RLock()
	running := s.running.TrustedProxyPrefixes()
	s.mu.RUnlock()
	now := auth.ReadClient(r, running)
	out := Preview{Peer: read.Peer, Address: read.Address, LimitKey: read.LimitKey, Current: now.Address,
		Widens: trustWidens(saved.TrustedProxyPrefixes(), prefixes), Phrase: ProxiesPhrase, Forwarded: ForwardedIgnored}
	if read.PeerTrusted {
		out.Forwarded = ForwardedUnusable
		if read.ChainRead && read.ChainClean {
			out.Forwarded = ForwardedRead
		}
	}
	return out, nil
}
