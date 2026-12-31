package browser

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

const (
	ownHeader  = "X-Taskto-Own-Address"
	maxOwn     = 128
	loopbackV4 = "127.*"
)

var (
	ErrOwnServer = errors.New("this address is the taskto server the agent works for, which its browser can't open")

	errOwnAddress = badf("invalid address of the server")

	ownPattern = regexp.MustCompile(`^(?:\*\.[a-z0-9][a-z0-9._-]{0,252}|127\.\*|[a-z0-9][a-z0-9._-]{0,252}|\[[0-9a-f:.]{2,45}\]):[1-9][0-9]{0,4}$`)
)

type Own []string

func ParseOwn(entries []string) (Own, error) {
	var own Own
	for _, entry := range entries {
		if entry == "" {
			continue
		}
		if len(own) == maxOwn || !ownPattern.MatchString(entry) {
			return nil, errOwnAddress
		}
		own = append(own, entry)
	}
	return own, nil
}

func PublicAddress(publicURL string) Own {
	u, err := url.Parse(publicURL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	host, port := ownHost(u.Hostname()), portOf(u)
	own := Own{net.JoinHostPort(host, port)}
	if port == "443" {
		own = append(own, net.JoinHostPort(host, "80"))
	}
	return own
}

func LocalAddresses(port string) Own {
	hosts := []string{"localhost", "*.localhost", loopbackV4, "::1", "0.0.0.0", "::"}
	if name, err := os.Hostname(); err == nil && name != "" {
		name = ownHost(name)
		hosts = append(hosts, name, strings.TrimSuffix(name, ".local")+".local")
	}
	addrs, _ := net.InterfaceAddrs()
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil && !prefix.Addr().IsLoopback() {
			hosts = append(hosts, ownHost(prefix.Addr().String()))
		}
	}
	var own Own
	for _, host := range hosts {
		if entry := net.JoinHostPort(host, port); len(own) < maxOwn/2 && ownPattern.MatchString(entry) {
			own = append(own, entry)
		}
	}
	return own
}

func ownHost(host string) string {
	host = strings.TrimRight(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().WithZone("").String()
	}
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		return ascii
	}
	return host
}

func mappedPattern(host string) string {
	if host == loopbackV4 {
		return "::ffff:7f*"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() {
		return ""
	}
	b := addr.As4()
	return fmt.Sprintf("::ffff:%x:%x", uint16(b[0])<<8|uint16(b[1]), uint16(b[2])<<8|uint16(b[3]))
}

func plainPort(port string) string {
	if n, err := strconv.Atoi(port); err == nil {
		return strconv.Itoa(n)
	}
	return port
}

func portOf(u *url.URL) string {
	switch {
	case u.Port() != "":
		return plainPort(u.Port())
	case strings.EqualFold(u.Scheme, "https"):
		return "443"
	}
	return "80"
}

func (o Own) Covers(host, port string) bool {
	target := net.JoinHostPort(ownHost(host), plainPort(port))
	for _, entry := range o {
		before, after, wild := strings.Cut(entry, "*")
		if target == entry || (wild && len(target) > len(entry)-1 && strings.HasPrefix(target, before) && strings.HasSuffix(target, after)) {
			return true
		}
	}
	return false
}

func (o Own) CoversURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !webURL(raw) {
		return false
	}
	return o.Covers(u.Hostname(), portOf(u))
}

func (o Own) flags() []string {
	if len(o) == 0 {
		return nil
	}
	rules := make([]string, 0, 3*len(o))
	for _, entry := range o {
		rules = append(rules, "MAP "+entry+" ~NOTFOUND")
		host, port, err := net.SplitHostPort(entry)
		if err != nil || strings.Contains(host, ":") {
			continue
		}
		rules = append(rules, "MAP "+host+".:"+port+" ~NOTFOUND")
		if mapped := mappedPattern(host); mapped != "" {
			rules = append(rules, "MAP ["+mapped+"]:"+port+" ~NOTFOUND")
		}
	}
	return []string{"--host-resolver-rules=" + strings.Join(rules, " , ")}
}

func (m *Manager) SetOwn(own Own) { m.own.Store(&own) }

func (m *Manager) Own() Own {
	if own := m.own.Load(); own != nil {
		return *own
	}
	return nil
}

func setOwnHeader(req *http.Request, own Own) {
	if len(own) == 0 {
		own = Own{""}
	}
	req.Header[ownHeader] = own
}

func takeOwnHeader(r *http.Request, b Browsers) error {
	keeper, ok := b.(interface{ SetOwn(own Own) })
	sent := r.Header.Values(ownHeader)
	if !ok || len(sent) == 0 {
		return nil
	}
	own, err := ParseOwn(sent)
	if err == nil {
		keeper.SetOwn(own)
	}
	return err
}
