package main

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/idna"
)

type pairLink struct {
	Server string `json:"server"`
	Code   string `json:"code"`
}

var (
	errLink   = errors.New("this is not a valid taskto link")
	errServer = errors.New("the address must be https, or http on this computer")
	codeShape = regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){7}$`)
	nameShape = regexp.MustCompile(`^[a-z0-9._-]+$`)

	browserNames = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.StrictDomainName(false), idna.CheckHyphens(false))
)

func parsePairLink(raw string) (pairLink, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "taskto" || u.Host != "pair" || u.User != nil || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return pairLink{}, errLink
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 2 || len(query["server"]) != 1 || len(query["code"]) != 1 {
		return pairLink{}, errLink
	}
	server, err := serverOrigin(query.Get("server"))
	if err != nil || !codeShape.MatchString(query.Get("code")) {
		return pairLink{}, errLink
	}
	return pairLink{Server: server, Code: query.Get("code")}, nil
}

func serverOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errServer
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !onThisComputer(u.Hostname())) {
		return "", errServer
	}
	origin := originOf(u)
	if origin == "" {
		return "", errServer
	}
	return origin, nil
}

func onThisComputer(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func originOf(u *url.URL) string {
	host := strings.ToLower(u.Host)
	if name := u.Hostname(); !isASCII(name) {
		ascii, err := browserNames.ToASCII(name)
		if err != nil || !nameShape.MatchString(ascii) {
			return ""
		}
		host = ascii + strings.TrimPrefix(u.Host, name)
	}
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	if u.Scheme == "http" {
		host = strings.TrimSuffix(host, ":80")
	}
	return u.Scheme + "://" + host
}

func isASCII(text string) bool {
	return !strings.ContainsFunc(text, func(r rune) bool { return r > unicode.MaxASCII })
}

func sameOrigin(server, raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && server != "" && u.User == nil && originOf(u) == server
}

func opensOutside(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}
