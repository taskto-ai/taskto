package egress

import (
	"net/netip"
	"slices"
)

func Widens(old, next Policy) bool {
	switch {
	case !old.restricted:
		return false
	case !next.restricted:
		return true
	}
	for _, host := range next.hosts {
		if !slices.Contains(old.hosts, host) {
			return true
		}
	}
	for _, probe := range specialProbes(old, next) {
		if Special(probe) != "" && next.CheckAddr("", probe) == nil && old.CheckAddr("", probe) != nil {
			return true
		}
	}
	return false
}

func specialProbes(old, next Policy) []netip.Addr {
	var edges []netip.Prefix
	edges = append(edges, old.prefixes...)
	edges = append(edges, next.prefixes...)
	for _, r := range specialRanges {
		edges = append(edges, r.prefix)
	}
	var out []netip.Addr
	for _, prefix := range edges {
		first, last := prefix.Masked().Addr(), lastAddr(prefix)
		for _, a := range []netip.Addr{first, last, first.Prev(), last.Next()} {
			if !a.IsValid() {
				continue
			}
			out = append(out, a)
			if a.Is4() {
				out = append(out, embed4(nat64, a, 12), embed4(sixTo4, a, 2))
			}
		}
	}
	return out
}

func embed4(prefix netip.Prefix, v4 netip.Addr, at int) netip.Addr {
	b := prefix.Addr().As16()
	four := v4.As4()
	copy(b[at:at+4], four[:])
	return netip.AddrFrom16(b)
}

func lastAddr(p netip.Prefix) netip.Addr {
	p = p.Masked()
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	a, _ := netip.AddrFromSlice(b)
	return a
}
