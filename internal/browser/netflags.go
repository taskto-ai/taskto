package browser

import "strings"

const (
	netFlagProxy           = "--proxy-server=http://127.0.0.1:"
	netFlagLoopbackProxied = "--proxy-bypass-list=<-loopback>"
	netFlagWebRTC          = "--webrtc-ip-handling-policy=disable_non_proxied_udp"
	netFlagResolver        = "--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1"
)

func (f *Filter) ChromeFlags() []string {
	return []string{
		"--proxy-server=http://" + f.Addr(),
		netFlagLoopbackProxied,
		netFlagWebRTC,
		netFlagResolver,
	}
}

func ClosedNetFlags(flags []string) bool {
	if len(flags) != 4 {
		return false
	}
	port, ok := strings.CutPrefix(flags[0], netFlagProxy)
	if !ok || port == "" || len(port) > 5 || strings.Trim(port, "0123456789") != "" {
		return false
	}
	return flags[1] == netFlagLoopbackProxied && flags[2] == netFlagWebRTC && flags[3] == netFlagResolver
}
