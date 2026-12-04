package egress

import (
	"net"
	"net/netip"
	"slices"
)

type Exclusions struct {
	Prefixes []netip.Prefix
	Kinds    []string
	Match    func(netip.Addr) bool
}

func HardExclusions() Exclusions {
	return Exclusions{
		Prefixes: []netip.Prefix{
			netip.MustParsePrefix("169.254.0.0/16"),
			netip.MustParsePrefix("168.63.129.16/32"),
			netip.MustParsePrefix("100.64.0.0/10"),
			netip.MustParsePrefix("fd00:ec2::/32"),
		},
		Kinds: []string{"invalid", "reserved", "loopback", "link-local", "CGNAT", "cloud metadata", "multicast", "documentation"},
		Match: OwnAddress,
	}
}

func (p Policy) WithExclusions(e Exclusions) Policy {
	p.exclusions = &Exclusions{
		Prefixes: slices.Clone(e.Prefixes),
		Kinds:    slices.Clone(e.Kinds),
		Match:    e.Match,
	}
	return p
}

func (p Policy) excluded(addr netip.Addr) string {
	e := p.exclusions
	if e == nil {
		return ""
	}
	for _, prefix := range e.Prefixes {
		if prefix.Contains(addr) {
			return "an excluded address"
		}
	}
	if kind := Special(addr); kind != "" && slices.Contains(e.Kinds, kind) {
		return "a " + kind + " address"
	}
	if e.Match != nil && e.Match(addr) {
		return "an address of this computer"
	}
	return ""
}

func OwnAddress(addr netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return true
	}
	addr = addr.Unmap().WithZone("")
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if own, ok := netip.AddrFromSlice(ip); ok && own.Unmap().WithZone("") == addr {
			return true
		}
	}
	return false
}
