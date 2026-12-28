package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const ownServer = "https://a.example"

var ownLink = pairLink{Server: ownServer, Code: testCode}

func TestOnlyAPairingLinkToTheWindowsOwnServerReachesTheApp(t *testing.T) {
	heard := make(chan pairLink, 20)
	listener := &wordListener{words: windowWords{}, server: ownServer, pair: func(link pairLink) { heard <- link }}
	good := wordPair + ownLink.address()
	for _, said := range []string{
		wordPair, strings.TrimSpace(wordPair), ownLink.address(), " " + good, good + " ", good + "\r", good + "\x00", "PAIR" + good[4:], "pair  " + ownLink.address(),
		wordPair + pairLink{Server: "https://b.example", Code: testCode}.address(),
		wordPair + pairLink{Server: "https://a.example:8443", Code: testCode}.address(),
		wordPair + pairLink{Server: "http://a.example", Code: testCode}.address(),
		wordPair + pairLink{Server: ownServer, Code: strings.ToLower(testCode)}.address(),
		wordPair + pairLink{Server: ownServer, Code: testCode + "\n"}.address(),
		wordPair + "taskto://pair?server=https%3A%2F%2Fa.example&code=" + testCode,
		wordPair + "taskto://pair/?code=" + testCode + "&server=https%3A%2F%2Fa.example",
		wordPair + "taskto://pair?code=" + testCode + "&server=https%3A%2F%2Fa.example%2F",
		good + "&code=" + testCode, good + "&more=1", good + "#x", good + strings.Repeat("x", 5000), good + good,
		"open " + ownLink.address(), wordPair + ownServer, wordPair + "javascript:alert(1)",
	} {
		_, _ = listener.Write([]byte(said + "\n"))
	}
	select {
	case link := <-heard:
		t.Fatalf("something else was taken: %+v", link)
	case <-time.After(100 * time.Millisecond):
	}
	_, _ = listener.Write([]byte(good[:20]))
	_, _ = listener.Write([]byte(good[20:] + "\n"))
	select {
	case link := <-heard:
		if link != ownLink {
			t.Fatalf("%+v", link)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the link was not heard")
	}
}

func TestTheLongestServerNameStillFitsTheWord(t *testing.T) {
	host := strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("a", 61)
	link := pairLink{Server: "https://" + host + ":65535", Code: testCode}
	if got, asked := readPairWord(wordPair+link.address(), link.Server); !asked || got != link {
		t.Fatalf("%+v %v", got, asked)
	}
	long := pairLink{Server: "https://" + strings.Repeat("a", longestLink), Code: testCode}
	if _, asked := readPairWord(wordPair+long.address(), long.Server); asked {
		t.Fatal("a link past the limit was taken")
	}
}

func TestTheWindowAsksOnlyForItsOwnServersPageAndLink(t *testing.T) {
	policy, page := windowPolicy{ownServer}, ownServer+"/w/1/settings/computers"
	given := "taskto://pair?server=https%3A%2F%2Fa.example&code=" + testCode
	for name, c := range map[string]struct {
		address, page string
		want          bool
	}{
		"its own page and server": {given, page, true},
		"another server's link":   {strings.Replace(given, "a.example", "b.example", 1), page, false},
		"another origin's page":   {given, "https://b.example/", false},
		"another port's page":     {given, "https://a.example:8443/", false},
		"a blank page":            {given, "about:blank", false},
		"a page made by a script": {given, "blob:" + ownServer + "/1", false},
		"no page":                 {given, "", false},
		"a sign-in link":          {"taskto://signin?code=x", page, false},
		"a web address":           {"https://b.example/", page, false},
		"an extra field":          {given + "&x=1", page, false},
	} {
		var said bytes.Buffer
		policy.pressed(c.address, c.page, sayPair(&said))
		script := policy.pressedScript(c.address, c.page)
		if (script != "") != c.want || (said.Len() > 0) != c.want {
			t.Errorf("%s: %q %q", name, script, said.String())
		}
		if c.want && said.String() != wordPair+ownLink.address()+"\n" {
			t.Errorf("%s: %q", name, said.String())
		}
	}
}

func TestTheScriptHoldsTheAddressAsTextOnly(t *testing.T) {
	script := windowPolicy{ownServer}.pressedScript("taskto://pair?server=https%3A%2F%2Fa.example&code="+testCode, ownServer+"/")
	if strings.Count(script, `"`) != 2 || strings.ContainsAny(script, "\n<") || !strings.Contains(script, testCode) {
		t.Fatalf("%q", script)
	}
}

func TestTheWindowsMarkIsOneThePageKnows(t *testing.T) {
	if mark := windowMark(); mark != "taskto-desktop/"+version || strings.ContainsAny(mark, " \n") {
		t.Fatalf("%q", mark)
	}
}
