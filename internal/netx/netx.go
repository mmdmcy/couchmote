// Package netx finds the Tailscale addresses CouchMote listens on and
// decides which clients may connect.
package netx

import (
	"net"
	"net/netip"
	"strconv"
)

var (
	tailnetV4 = netip.MustParsePrefix("100.64.0.0/10")
	tailnetV6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
)

// IsTailscale reports whether addr is in Tailscale's address ranges.
func IsTailscale(addr netip.Addr) bool {
	addr = addr.Unmap()
	return tailnetV4.Contains(addr) || tailnetV6.Contains(addr)
}

// Allowed reports whether a client at addr may connect: loopback always,
// Tailscale addresses when tailnet is true, nothing else.
func Allowed(addr netip.Addr, tailnet bool) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || (tailnet && IsTailscale(addr))
}

// TailnetAddrs returns this machine's Tailscale addresses, IPv4 first.
func TailnetAddrs() []netip.Addr {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	return FilterTailnet(addrs)
}

// FilterTailnet keeps the Tailscale addresses of an interface list.
func FilterTailnet(addrs []net.Addr) []netip.Addr {
	var v4, v6 []netip.Addr
	seen := map[netip.Addr]bool{}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		default:
			continue
		}
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			continue
		}
		addr = addr.Unmap()
		if !IsTailscale(addr) || seen[addr] {
			continue
		}
		seen[addr] = true
		if addr.Is4() {
			v4 = append(v4, addr)
		} else {
			v6 = append(v6, addr)
		}
	}
	return append(v4, v6...)
}

// ListenAddrs returns host:port pairs to listen on.
func ListenAddrs(tailnet bool, port int, tailnetAddrs []netip.Addr) []string {
	out := []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	if tailnet {
		for _, a := range tailnetAddrs {
			out = append(out, net.JoinHostPort(a.String(), strconv.Itoa(port)))
		}
	}
	return out
}

// URL is the http URL of addr:port.
func URL(addr netip.Addr, port int) string {
	return "http://" + net.JoinHostPort(addr.String(), strconv.Itoa(port))
}
