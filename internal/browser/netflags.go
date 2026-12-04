package browser

func (f *Filter) ChromeFlags() []string {
	return []string{
		"--proxy-server=http://" + f.Addr(),
		"--proxy-bypass-list=<-loopback>",
		"--webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
	}
}
