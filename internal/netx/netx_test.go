package netx

import (
	"net"
	"net/netip"
	"reflect"
	"testing"
)

func TestIsTailscaleAndAllowed(t *testing.T) {
	for _, s := range []string{"100.64.0.1", "100.127.255.254", "fd7a:115c:a1e0::1", "::ffff:100.100.1.1"} {
		if !IsTailscale(netip.MustParseAddr(s)) {
			t.Errorf("%s should be Tailscale", s)
		}
	}
	for _, s := range []string{"100.63.255.255", "100.128.0.0", "192.168.1.10", "10.0.0.1", "fd7a:115c:a1e1::1", "8.8.8.8"} {
		if IsTailscale(netip.MustParseAddr(s)) {
			t.Errorf("%s should not be Tailscale", s)
		}
	}
	cases := []struct {
		addr    string
		tailnet bool
		want    bool
	}{
		{"127.0.0.1", false, true},
		{"::1", false, true},
		{"100.64.0.1", false, false},
		{"100.64.0.1", true, true},
		{"192.168.1.20", true, false},
		{"0.0.0.0", true, false},
	}
	for _, c := range cases {
		if got := Allowed(netip.MustParseAddr(c.addr), c.tailnet); got != c.want {
			t.Errorf("Allowed(%s, %v) = %v", c.addr, c.tailnet, got)
		}
	}
}

func TestFilterTailnetAndListenAddrs(t *testing.T) {
	ipnet := func(s string) net.Addr {
		ip, n, _ := net.ParseCIDR(s)
		n.IP = ip
		return n
	}
	addrs := FilterTailnet([]net.Addr{
		ipnet("fd7a:115c:a1e0::5/128"),
		ipnet("192.168.1.5/24"),
		ipnet("100.100.0.7/32"),
		ipnet("100.100.0.7/32"),
		ipnet("127.0.0.1/8"),
	})
	want := []netip.Addr{netip.MustParseAddr("100.100.0.7"), netip.MustParseAddr("fd7a:115c:a1e0::5")}
	if !reflect.DeepEqual(addrs, want) {
		t.Fatalf("FilterTailnet = %v", addrs)
	}
	got := ListenAddrs(true, 8791, addrs)
	if !reflect.DeepEqual(got, []string{"127.0.0.1:8791", "100.100.0.7:8791", "[fd7a:115c:a1e0::5]:8791"}) {
		t.Fatalf("ListenAddrs = %v", got)
	}
	if got := ListenAddrs(false, 8791, addrs); !reflect.DeepEqual(got, []string{"127.0.0.1:8791"}) {
		t.Fatalf("loopback ListenAddrs = %v", got)
	}
	if u := URL(want[1], 8791); u != "http://[fd7a:115c:a1e0::5]:8791" {
		t.Fatalf("URL = %s", u)
	}
}
