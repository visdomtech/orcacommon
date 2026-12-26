package utils

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientIPResolver derives the caller IP for rate limiting and auditing while
// preventing clients from spoofing X-Forwarded-For.
//
// Forwarding headers are honored only when the direct peer (RemoteAddr) is a
// configured trusted proxy. The X-Forwarded-For chain is then walked from the
// closest hop (right) toward the client (left), skipping trusted proxies; the
// first untrusted address wins. A client-supplied prefix therefore cannot
// override the address appended by the trusted proxy.
type ClientIPResolver struct {
	trusted []netip.Prefix
}

// NewClientIPResolver parses trusted proxy CIDRs or bare IP addresses. An
// invalid entry is a configuration error rather than a silently ignored value.
func NewClientIPResolver(cidrs []string) (*ClientIPResolver, error) {
	resolver := &ClientIPResolver{trusted: make([]netip.Prefix, 0, len(cidrs))}
	for _, raw := range cidrs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(raw); err == nil {
			addrPrefix := prefix.Masked()
			resolver.trusted = append(resolver.trusted, addrPrefix)
			continue
		}
		addr, err := netip.ParseAddr(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy %q: %w", raw, err)
		}
		addr = normalizeClientIPAddr(addr)
		resolver.trusted = append(resolver.trusted, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return resolver, nil
}

// ClientIP returns the client IP for req. When the direct peer is untrusted the
// forwarding headers are ignored entirely and RemoteAddr is returned. When
// X-Forwarded-For is present from a trusted proxy, X-Real-IP is never consulted,
// so a malformed client-supplied XFF chain cannot fall back to a spoofed
// X-Real-IP.
func (r *ClientIPResolver) ClientIP(req *http.Request) string {
	if req == nil {
		return ""
	}
	remote, remoteRaw := splitRemoteClientAddr(req.RemoteAddr)
	if !r.isTrustedClientIP(remote) {
		return remoteRaw
	}

	xff := req.Header.Get("X-Forwarded-For")
	if xff != "" {
		if forwarded := r.forwardedClientIP(xff); forwarded.IsValid() {
			return forwarded.String()
		}
		return remoteRaw
	}
	if realIP, ok := parseClientIPAddr(req.Header.Get("X-Real-IP")); ok {
		return realIP.String()
	}
	return remoteRaw
}

func (r *ClientIPResolver) forwardedClientIP(header string) netip.Addr {
	parts := strings.Split(header, ",")
	var leftmost netip.Addr
	// Walk from the closest hop toward the original client, skipping trusted
	// proxies. Any unparsable hop aborts resolution so a malformed proxy hop
	// cannot promote an attacker-supplied left entry to the rightmost hop.
	for i := len(parts) - 1; i >= 0; i-- {
		addr, ok := parseClientIPAddr(parts[i])
		if !ok {
			return netip.Addr{}
		}
		leftmost = addr
		if !r.isTrustedClientIP(addr) {
			return addr
		}
	}
	// If every hop is trusted, keep the leftmost (the client itself lives on a
	// trusted network).
	return leftmost
}

func (r *ClientIPResolver) isTrustedClientIP(addr netip.Addr) bool {
	if r == nil || !addr.IsValid() {
		return false
	}
	for _, prefix := range r.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func splitRemoteClientAddr(raw string) (netip.Addr, string) {
	host := raw
	if splitHost, _, err := net.SplitHostPort(raw); err == nil {
		host = splitHost
	}
	if addr, ok := parseClientIPAddr(host); ok {
		return addr, addr.String()
	}
	if host == "" {
		return netip.Addr{}, raw
	}
	return netip.Addr{}, host
}

func parseClientIPAddr(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return netip.Addr{}, false
	}
	return normalizeClientIPAddr(addr), true
}

func normalizeClientIPAddr(addr netip.Addr) netip.Addr {
	if addr.Zone() != "" {
		addr = addr.WithZone("")
	}
	return addr.Unmap()
}
