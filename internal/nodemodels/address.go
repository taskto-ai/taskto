package nodemodels

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
)

type Program string

const (
	Ollama   Program = "ollama"
	LMStudio Program = "lmstudio"
	Other    Program = "other"

	minKey = 16
	maxKey = 512
)

var (
	Programs = []Program{Ollama, LMStudio, Other}

	ErrAddress = errors.New("the address is 127.0.0.1 or [::1] and a port in numbers, such as 127.0.0.1:11434")
	ErrKey     = errors.New("the key is 16 to 512 letters, digits and signs, on one line")

	loopbacks = []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}
)

func (p Program) Known() bool { return slices.Contains(Programs, p) }

func (p Program) TakesKey() bool { return p == LMStudio || p == Other }

func (p Program) DefaultAddress() netip.AddrPort {
	switch p {
	case Ollama:
		return netip.AddrPortFrom(loopbacks[0], 11434)
	case LMStudio:
		return netip.AddrPortFrom(loopbacks[0], 1234)
	}
	return netip.AddrPort{}
}

func ParseAddress(text string) (netip.AddrPort, error) {
	address, err := netip.ParseAddrPort(text)
	if err != nil || address.String() != text || !ValidAddress(address) {
		return netip.AddrPort{}, ErrAddress
	}
	return address, nil
}

func ValidAddress(address netip.AddrPort) bool {
	return slices.Contains(loopbacks, address.Addr()) && address.Port() != 0
}

type Key struct{ value string }

func ParseKey(text string) (Key, error) {
	if len(text) < minKey || len(text) > maxKey || strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return Key{}, ErrKey
	}
	return Key{text}, nil
}

func (k Key) Set() bool { return k.value != "" }

func (k Key) Reveal() string { return k.value }

func (k Key) String() string {
	if k.Set() {
		return "[redacted]"
	}
	return ""
}

func (k Key) GoString() string { return k.String() }

func (k Key) in(text string) bool { return k.Set() && strings.Contains(text, k.value) }

type Declared struct {
	Program Program
	Address netip.AddrPort
	Key     Key
	Stated  Stated
}

func (d Declared) valid() bool {
	return d.Program.Known() && ValidAddress(d.Address) && d.Stated.Fits(d.Program)
}
