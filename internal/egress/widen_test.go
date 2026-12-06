package egress

import "testing"

func TestWidensMeasuresNewlyReachableDestinations(t *testing.T) {
	tests := []struct {
		name string
		old  string
		next string
		want bool
	}{
		{"any to any", "any", "any", false},
		{"any to public", "any", "public", false},
		{"any to a private list", "any", "10.0.0.0/8", false},
		{"public to any", "public", "any", true},
		{"public to public", "public", "public", false},
		{"public to a private range", "public", "public,10.0.0.0/8", true},
		{"public to loopback", "public", "127.0.0.1", true},
		{"public to the metadata address", "public", "169.254.169.254", true},
		{"public to link-local", "public", "169.254.0.0/16", true},
		{"public to a unique-local range", "public", "fc00::/7", true},
		{"public to the whole internet by prefix", "public", "0.0.0.0/0", true},
		{"public to both families by prefix", "public", "::/0", true},
		{"public to a public address", "public", "public,203.0.114.5", false},
		{"public to a listed name", "public", "public,hooks.example.org", true},
		{"a listed name already allowed", "hooks.example.org", "hooks.example.org", false},
		{"a second listed name", "hooks.example.org", "hooks.example.org,other.example.org", true},
		{"a private range to its two halves", "10.0.0.0/8", "10.0.0.0/9,10.128.0.0/9", false},
		{"a private range to a smaller one", "10.0.0.0/8", "10.1.0.0/16", false},
		{"a private range to a larger one", "10.1.0.0/16", "10.0.0.0/8", true},
		{"a private range to the next one", "10.1.0.0/16", "10.2.0.0/16", true},
		{"one address to its range", "10.1.2.3", "10.1.2.0/24", true},
		{"private to the same plus loopback", "10.0.0.0/8", "10.0.0.0/8,127.0.0.1", true},
		{"public to NAT64 of a private address", "public", "64:ff9b::a00:1", true},
		{"public to 6to4 of a private address", "public", "2002:a00:1::/48", true},
		{"public to a NAT64 of a public address", "public", "64:ff9b::808:808", false},
		{"a private range plus a public address", "10.0.0.0/8", "10.0.0.0/8,8.8.8.8", false},
		{"public to a NAT64 block that holds a private range in its middle", "public", "64:ff9b::800:0/101", true},
		{"public to a 6to4 block that holds a private range in its middle", "public", "2002:800::/21", true},
		{"public to a prefix covering one private address", "public", "10.255.255.255/32", true},
		{"two ends of a private range to the whole range", "10.0.0.0/10,10.192.0.0/10", "10.0.0.0/8", true},
		{"two ends of a private range to the middle only", "10.0.0.0/10,10.192.0.0/10", "10.64.0.0/10", true},
		{"two ends of a unique-local range to the whole range", "fc00::/10,fdc0::/10", "fc00::/7", true},
		{"two ends of a range to both ends again", "10.0.0.0/10,10.192.0.0/10", "10.0.0.0/10,10.192.0.0/10", false},
		{"a gap inside a private range closed from a larger old list", "10.0.0.0/9,10.192.0.0/10", "10.0.0.0/9,10.128.0.0/10,10.192.0.0/10", true},
		{"a gap inside the NAT64 form of a private range", "64:ff9b::a00:0/106,64:ff9b::a00:c000/106", "64:ff9b::a00:0/104", true},
	}
	for _, tt := range tests {
		if got := Widens(MustParse(tt.old), MustParse(tt.next)); got != tt.want {
			t.Errorf("%s: %s -> %s: %v, want %v", tt.name, tt.old, tt.next, got, tt.want)
		}
	}
}

func TestWidensTreatsAnEmptyPolicyAsAny(t *testing.T) {
	empty, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if Widens(empty, MustParse("public")) {
		t.Error("any to public widens")
	}
	if !Widens(MustParse("public"), empty) {
		t.Error("public to the empty policy, which is any, doesn't widen")
	}
}
