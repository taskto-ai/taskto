package serversettings

import (
	"net/http"
	"net/netip"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/gallery"
	"taskto.ai/taskto/internal/hostaddr"
)

const (
	EgressPhrase  = "allow private network"
	ProxiesPhrase = "trust these addresses"

	ForwardedIgnored  = "ignored"
	ForwardedRead     = "read"
	ForwardedUnusable = "unusable"
)

type Probed struct {
	Triple   gallery.Triple
	Verified gallery.Verified
}

type Proof struct {
	Confirm        string
	ConfirmAddress string
	Request        *http.Request
	SignIn         auth.SignIn
	Probed         *Probed
	Receipts       []Receipt
	Installs       map[string]Install
}

func (p *Proof) installs() map[string]Install {
	if p == nil {
		return nil
	}
	return p.Installs
}

func (s *Service) confirm(d Descriptor, before, after config.Config, proof *Proof) (bool, error) {
	if proof == nil {
		return false, &Error{Setting: d.Name, Kind: KindProof}
	}
	if d.Name == "trusted_proxies" {
		return s.confirmProxies(d, before, after, proof)
	}
	if d.Name == signInHostCheck {
		return before.SignInHostCheckMode() == hostaddr.Refuse && after.SignInHostCheckMode() != hostaddr.Refuse, nil
	}
	if d.Name == signInHostNames {
		return addsHosts(before.SignInHostList(), after.SignInHostList()), nil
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
	case "provider_egress_workspace", "provider_egress_personal", "integration_egress", "app_gallery_egress":
		return true
	}
	return false
}

func egressOf(d Descriptor, c config.Config) egress.Policy {
	switch d.Name {
	case "integration_egress":
		return c.IntegrationEgressPolicy()
	case "app_gallery_egress":
		return c.AppGalleryEgressPolicy()
	}
	value, _ := c.Value(d.Flag)
	p, _ := egress.Parse(value)
	return p
}

func (s *Service) confirmProxies(d Descriptor, before, after config.Config, proof *Proof) (bool, error) {
	next := after.TrustedProxyPrefixes()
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
		if !covered(p, old) {
			return true
		}
	}
	return false
}

func covered(p netip.Prefix, within []netip.Prefix) bool {
	p = p.Masked()
	overlaps := false
	for _, o := range within {
		o = o.Masked()
		if o.Bits() <= p.Bits() && o.Contains(p.Addr()) {
			return true
		}
		if p.Bits() < o.Bits() && p.Contains(o.Addr()) {
			overlaps = true
		}
	}
	if !overlaps || p.Bits() == p.Addr().BitLen() {
		return false
	}
	upper := p.Addr().AsSlice()
	upper[p.Bits()/8] |= 1 << (7 - p.Bits()%8)
	high, _ := netip.AddrFromSlice(upper)
	return covered(netip.PrefixFrom(p.Addr(), p.Bits()+1), within) && covered(netip.PrefixFrom(high, p.Bits()+1), within)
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
	if err := checkPlainValue("trusted_proxies", value); err != nil {
		return Preview{}, err
	}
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
