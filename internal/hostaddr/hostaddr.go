package hostaddr

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

const (
	Warn   = "warn"
	Refuse = "refuse"

	maxHeader = 300
	maxNames  = 20

	httpPort  = "80"
	httpsPort = "443"
)

var namePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._-]{0,251}[a-z0-9])?$`)

type Address struct{ Host, Port string }

func (a Address) String() string {
	if a.Port == "" || a.Port == httpsPort {
		if strings.Contains(a.Host, ":") {
			return "[" + a.Host + "]"
		}
		return a.Host
	}
	return net.JoinHostPort(a.Host, a.Port)
}

func (a Address) defaultPort() bool {
	return a.Port == "" || a.Port == httpPort || a.Port == httpsPort
}

type List []Address

func (l List) Covers(a Address) bool {
	return slices.ContainsFunc(l, func(own Address) bool {
		return own.Host == a.Host && (own.Port == a.Port || (own.defaultPort() && a.defaultPort()))
	})
}

func Host(host string) string {
	host = strings.TrimRight(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().WithZone("").String()
	}
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		return ascii
	}
	return host
}

func Port(port string) string {
	if n, err := strconv.Atoi(port); err == nil {
		return strconv.Itoa(n)
	}
	return port
}

func PortOf(u *url.URL) string {
	switch {
	case u.Port() != "":
		return Port(u.Port())
	case strings.EqualFold(u.Scheme, "https"):
		return httpsPort
	}
	return httpPort
}

func Loopback(host string) bool {
	host = Host(host)
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

func OfURL(raw string) (Address, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return Address{}, false
	}
	return Address{Host: Host(u.Hostname()), Port: PortOf(u)}, true
}

func Parse(hostport string) (Address, bool) {
	if hostport == "" || len(hostport) > maxHeader || strings.ContainsAny(hostport, "/\\?#@% \t") {
		return Address{}, false
	}
	u, err := url.Parse("//" + hostport)
	if err != nil || u.Hostname() == "" {
		return Address{}, false
	}
	a := Address{Host: Host(u.Hostname()), Port: Port(u.Port())}
	if _, err := netip.ParseAddr(a.Host); err != nil && !namePattern.MatchString(a.Host) {
		return Address{}, false
	}
	if n, err := strconv.Atoi(a.Port); a.Port != "" && (err != nil || n < 1 || n > 65535) {
		return Address{}, false
	}
	return a, true
}

func ParseList(value string) (List, error) {
	var list List
	for item := range strings.SplitSeq(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		a, ok := Parse(item)
		if !ok {
			return nil, fmt.Errorf("%q isn't a host name, such as tasks.example.com or tasks.example.com:8443", item)
		}
		if !list.Covers(a) {
			list = append(list, a)
		}
	}
	if len(list) > maxNames {
		return nil, fmt.Errorf("at most %d host names", maxNames)
	}
	return list, nil
}

func Own(publicURL string, others List) List {
	public, ok := OfURL(publicURL)
	if !ok {
		return nil
	}
	return append(List{public}, others...)
}

func (l List) Accepts(header string) bool {
	a, ok := Parse(header)
	return ok && (Loopback(a.Host) || l.Covers(a))
}
