package egress

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

const allowEverythingText = "public,10.0.0.0/8,127.0.0.0/8,169.254.0.0/16,168.63.129.16,100.64.0.0/10,224.0.0.0/4,fc00::/7,fd00:ec2::/32,ff00::/8,0.0.0.0/8,::1"

func TestExclusionsRefuseWhatTheAllowlistNamesAndPublicWouldAllow(t *testing.T) {
	open := MustParse(allowEverythingText)
	hard := open.WithExclusions(HardExclusions())
	refused := []string{
		"127.0.0.1", "127.0.0.2", "::1", "::ffff:127.0.0.1",
		"169.254.169.254", "168.63.129.16", "100.64.0.1", "100.127.255.254",
		"fd00:ec2::254", "224.0.0.251", "ff02::1", "0.0.0.1",
		"::ffff:169.254.169.254",
	}
	for _, text := range refused {
		addr := netip.MustParseAddr(text)
		if err := open.CheckAddr(text, addr); err != nil {
			t.Fatalf("%s: the allowlist alone should allow it, got %v", text, err)
		}
		err := hard.CheckAddr(text, addr)
		if Refusal(err) == nil {
			t.Errorf("%s: got %v, want a refusal", text, err)
		}
	}
	for _, text := range []string{"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::", "2002:a9fe:a9fe::"} {
		if Refusal(hard.CheckAddr(text, netip.MustParseAddr(text))) == nil {
			t.Errorf("%s: a wrapped address was not refused", text)
		}
	}
	allowed := []string{"10.1.2.3", "fd12:3456::1", "8.8.8.8", "2606:4700::1111"}
	for _, text := range allowed {
		if err := hard.CheckAddr(text, netip.MustParseAddr(text)); err != nil {
			t.Errorf("%s: got %v, want it allowed", text, err)
		}
	}
}

func TestExclusionsAreCheckedOnTheAddressGoIsAboutToConnectTo(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = c.Close()
		}
	}()
	resolve := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	policy := MustParse("public,127.0.0.0/8")
	open := &Dialer{Policy: policy, Resolve: resolve}
	conn, err := open.DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("the allowlist alone should connect: %v", err)
	}
	_ = conn.Close()
	<-accepted
	hard := &Dialer{Policy: policy.WithExclusions(HardExclusions()), Resolve: resolve}
	for _, address := range []string{listener.Addr().String(), net.JoinHostPort("rebinding.example", "9")} {
		conn, err := hard.DialContext(t.Context(), "tcp", address)
		if conn != nil {
			_ = conn.Close()
		}
		if Refusal(err) == nil {
			t.Fatalf("%s: got %v, want a refusal", address, err)
		}
	}
	select {
	case <-accepted:
		t.Fatal("a refused dial reached the listener")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAnUnrestrictedPolicyWithExclusionsStillRefusesThem(t *testing.T) {
	policy := Any.WithExclusions(HardExclusions())
	if err := policy.CheckAddr("a", netip.MustParseAddr("169.254.169.254")); Refusal(err) == nil {
		t.Fatalf("got %v, want a refusal", err)
	}
	if err := policy.CheckAddr("a", netip.MustParseAddr("192.168.1.1")); err != nil {
		t.Fatalf("an address that is not excluded: %v", err)
	}
	d := &Dialer{Policy: policy}
	if _, err := d.DialContext(t.Context(), "tcp", "169.254.169.254:80"); Refusal(err) == nil {
		t.Fatalf("got %v, want a refusal", err)
	}
	if _, err := d.DialContext(t.Context(), "tcp", "[fd00:ec2::254]:80"); Refusal(err) == nil {
		t.Fatalf("got %v, want a refusal", err)
	}
}

func TestEveryAddressOfThisComputerIsRefusedEvenWhenTheAllowlistNamesIt(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil || len(addrs) == 0 {
		t.Skip("no interface addresses")
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap().WithZone("")
		allow := MustParse("public," + addr.String())
		if err := allow.CheckAddr("self", addr); err != nil {
			t.Fatalf("%s: the allowlist alone should allow it: %v", addr, err)
		}
		hard := allow.WithExclusions(Exclusions{Match: OwnAddress})
		if Refusal(hard.CheckAddr("self", addr)) == nil {
			t.Errorf("%s: an address of this computer was not refused", addr)
		}
	}
	if OwnAddress(netip.MustParseAddr("203.0.113.77")) {
		t.Error("an address that is not this computer's was reported as its own")
	}
}

func TestTheHardExclusionsCarryTheMatcherOfThisComputersAddresses(t *testing.T) {
	addrs, err := net.InterfaceAddrs()
	if err != nil || len(addrs) == 0 {
		t.Skip("no interface addresses")
	}
	hard := HardExclusions()
	if hard.Match == nil {
		t.Fatal("the hard exclusions have no matcher for this computer's own addresses")
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			continue
		}
		addr = addr.Unmap().WithZone("")
		policy := MustParse("public," + addr.String()).WithExclusions(hard)
		if Refusal(policy.CheckAddr("self", addr)) == nil {
			t.Errorf("%s: an address of this computer was not refused by the hard exclusions", addr)
		}
	}
}

func TestExclusionsDoNotShareTheirSlicesWithTheCaller(t *testing.T) {
	e := HardExclusions()
	policy := MustParse("public,fc00::/7,127.0.0.0/8,224.0.0.0/4,192.0.2.0/24,ff00::/8").WithExclusions(e)
	for i := range e.Prefixes {
		e.Prefixes[i] = netip.MustParsePrefix("203.0.113.0/24")
	}
	for i := range e.Kinds {
		e.Kinds[i] = "private"
	}
	for _, text := range []string{"fd00:ec2::254", "127.0.0.1", "224.0.0.251", "192.0.2.1", "ff02::1"} {
		if Refusal(policy.CheckAddr("a", netip.MustParseAddr(text))) == nil {
			t.Fatalf("%s: changing the caller's list changed the policy", text)
		}
	}
}

func TestAMixedAnswerNeverConnectsToTheExcludedAddress(t *testing.T) {
	policy := MustParse(allowEverythingText).WithExclusions(HardExclusions())
	for name, answers := range map[string][]string{
		"public then loopback":   {"8.8.8.8", "127.0.0.1"},
		"loopback then public":   {"127.0.0.1", "8.8.8.8"},
		"public then metadata":   {"8.8.8.8", "169.254.169.254"},
		"public then cgnat":      {"8.8.8.8", "100.64.0.9"},
		"allowed then metadata6": {"10.1.1.1", "fd00:ec2::254"},
	} {
		var dialled []string
		d := &Dialer{
			Policy: policy,
			Resolve: func(context.Context, string, string) ([]netip.Addr, error) {
				var out []netip.Addr
				for _, a := range answers {
					out = append(out, netip.MustParseAddr(a))
				}
				return out, nil
			},
			dial: func(_ context.Context, _, address string) (net.Conn, error) {
				dialled = append(dialled, address)
				return nil, errors.New("unreachable")
			},
		}
		if _, err := d.DialContext(t.Context(), "tcp", "mixed.example:443"); err == nil {
			t.Fatalf("%s: connected", name)
		}
		for _, address := range dialled {
			host, _, _ := net.SplitHostPort(address)
			if host == "127.0.0.1" || host == "169.254.169.254" || host == "100.64.0.9" || host == "fd00:ec2::254" {
				t.Errorf("%s: dialled %s", name, address)
			}
		}
		if len(dialled) != 1 {
			t.Errorf("%s: dialled %v, want exactly the one allowed address", name, dialled)
		}
	}
}

func TestADialEndsWithItsContextWhateverTheNumberOfFailingAddresses(t *testing.T) {
	var answers []netip.Addr
	for i := range 50 {
		answers = append(answers, netip.AddrFrom4([4]byte{8, 8, 8, byte(i + 1)}))
	}
	var attempts atomic.Int32
	d := &Dialer{
		Policy:  MustParse("public").WithExclusions(HardExclusions()),
		Resolve: func(context.Context, string, string) ([]netip.Addr, error) { return answers, nil },
		dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			attempts.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if _, err := d.DialContext(ctx, "tcp", "many.example:443"); err == nil {
		t.Fatal("connected")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("%d attempts after the context ended, want 1", got)
	}
}

func TestAHostNamedOnTheAllowlistStillMeetsTheExclusions(t *testing.T) {
	policy := MustParse("public,named.example").WithExclusions(HardExclusions())
	answer := func(addrs ...string) Resolver {
		return func(context.Context, string, string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, a := range addrs {
				out = append(out, netip.MustParseAddr(a))
			}
			return out, nil
		}
	}
	for _, text := range []string{"127.0.0.1", "169.254.169.254", "100.64.0.1", "fd00:ec2::254", "::ffff:127.0.0.1"} {
		if err := policy.Check(t.Context(), "named.example", answer(text)); Refusal(err) == nil {
			t.Errorf("Check, %s: got %v, want a refusal", text, err)
		}
		var dialled atomic.Int32
		d := &Dialer{Policy: policy, Resolve: answer(text), dial: func(context.Context, string, string) (net.Conn, error) {
			dialled.Add(1)
			return nil, errors.New("unreachable")
		}}
		if _, err := d.DialContext(t.Context(), "tcp", "named.example:443"); Refusal(err) == nil || dialled.Load() != 0 {
			t.Errorf("DialContext, %s: got %v, dialled %d", text, err, dialled.Load())
		}
	}
	if err := policy.Check(t.Context(), "named.example", answer("10.1.2.3")); err != nil {
		t.Errorf("a named host that resolves to an address that is not excluded: %v", err)
	}
	if err := policy.Check(t.Context(), "other.example", answer("10.1.2.3")); Refusal(err) == nil {
		t.Errorf("a host that is not named: got %v, want a refusal", err)
	}
	if err := MustParse("public,named.example").Check(t.Context(), "named.example", answer("127.0.0.1")); err != nil {
		t.Errorf("without exclusions a named host is allowed whatever it resolves to: %v", err)
	}
}

func TestAHostNamedOnTheAllowlistIsCheckedOnTheAddressGoIsAboutToConnectTo(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = c.Close()
		}
	}()
	var calls atomic.Int32
	changing := Exclusions{Match: func(netip.Addr) bool { return calls.Add(1) > 1 }}
	d := &Dialer{
		Policy: MustParse("public,named.example").WithExclusions(changing),
		Resolve: func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	port := listener.Addr().(*net.TCPAddr).Port
	conn, err := d.DialContext(t.Context(), "tcp", net.JoinHostPort("named.example", strconv.Itoa(port)))
	if conn != nil {
		_ = conn.Close()
	}
	if Refusal(err) == nil {
		t.Fatalf("got %v, want the socket's own check to refuse", err)
	}
	select {
	case <-accepted:
		t.Fatal("the listener saw a connection")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestExclusionsAreCheckedOnTheSocketForAnAddressThatChangesAfterTheFirstCheck(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	accepted := make(chan struct{}, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			accepted <- struct{}{}
			_ = c.Close()
		}
	}()
	var calls atomic.Int32
	changing := Exclusions{Match: func(netip.Addr) bool { return calls.Add(1) > 1 }}
	d := &Dialer{Policy: MustParse("public,127.0.0.0/8").WithExclusions(changing)}
	conn, err := d.DialContext(t.Context(), "tcp", listener.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	if Refusal(err) == nil {
		t.Fatalf("got %v, want the socket's own check to refuse", err)
	}
	select {
	case <-accepted:
		t.Fatal("the listener saw a connection")
	case <-time.After(100 * time.Millisecond):
	}
}
