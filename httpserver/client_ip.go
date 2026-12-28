package httpserver

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"

	"github.com/bhmj/goblocks/log"
)

// clientIPResolver finds the real client address of a request. Forwarding headers
// are taken into account only if the request came from a trusted proxy.
type clientIPResolver struct {
	trusted  []netip.Prefix
	logger   log.MetaLogger
	warnOnce sync.Once
}

func newClientIPResolver(trustedProxies []string, logger log.MetaLogger) (*clientIPResolver, error) {
	trusted, err := parseTrustedProxies(trustedProxies)
	if err != nil {
		return nil, err
	}
	return &clientIPResolver{trusted: trusted, logger: logger}, nil
}

// parseTrustedProxies parses a list of IP addresses and CIDR ranges.
func parseTrustedProxies(list []string) ([]netip.Prefix, error) {
	result := make([]netip.Prefix, 0, len(list))
	for _, item := range list {
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap().WithZone("")
			result = append(result, netip.PrefixFrom(addr, addr.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q: must be an IP address or CIDR range", item)
		}
		if prefix.Addr().Is4In6() {
			return nil, fmt.Errorf("trusted proxy %q: use IPv4 notation", item)
		}
		result = append(result, prefix.Masked())
	}
	return result, nil
}

func (c *clientIPResolver) isTrusted(addr netip.Addr) bool {
	for _, prefix := range c.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// resolve returns the client IP address without a port.
func (c *clientIPResolver) resolve(r *http.Request) string {
	peer, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr // not a TCP connection
	}

	forwardedFor := r.Header.Values("X-Forwarded-For") // a header may be repeated
	realIP := r.Header.Get("X-Real-Ip")

	if !c.isTrusted(peer) {
		if len(forwardedFor) > 0 || realIP != "" {
			c.warnOnce.Do(func() {
				c.logger.Warn("forwarding headers ignored: the sender is not in trustedProxies", log.String("peer", peer.String()))
			})
		}
		return peer.String()
	}

	if len(forwardedFor) == 0 {
		if addr, ok := parseAddr(realIP); ok {
			return addr.String()
		}
		return peer.String()
	}

	// Every proxy appends the address it got the request from, so only the rightmost part of the list
	// is reliable: the client is the first address from the right which is not our proxy.
	client := peer
	hops := strings.Split(strings.Join(forwardedFor, ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := parseAddr(hops[i])
		if !ok {
			break
		}
		client = addr
		if !c.isTrusted(addr) {
			break
		}
	}
	return client.String()
}

// parseAddr parses an IP address with an optional port.
func parseAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if addrPort, err := netip.ParseAddrPort(s); err == nil {
		return addrPort.Addr().Unmap().WithZone(""), true
	}
	addr, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap().WithZone(""), true
}
