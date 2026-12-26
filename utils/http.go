package utils

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ErrResponseTooLarge reports an HTTP response body that exceeded ReadBounded's limit.
var ErrResponseTooLarge = errors.New("response body too large")

// ValidateBaseURL validates an absolute http or https base URL with a host and
// no user info, query, or fragment. It returns the normalized URL string with
// lowercased scheme and trailing slashes removed from the path. Returned error
// messages carry no package prefix so callers can prepend their own.
func ValidateBaseURL(rawURL string) (string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse base URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("base URL must use http or https")
	}
	if parsed.Host == "" {
		return "", errors.New("base URL must include a host")
	}
	if parsed.User != nil {
		return "", errors.New("base URL must not include user info")
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", errors.New("base URL must not include a query or fragment")
	}
	escapedPath := strings.TrimRight(parsed.EscapedPath(), "/")
	path, err := url.PathUnescape(escapedPath)
	if err != nil {
		return "", fmt.Errorf("parse base URL path: %w", err)
	}
	parsed.Scheme = scheme
	parsed.Path = path
	parsed.RawPath = escapedPath
	return parsed.String(), nil
}

// ReadBounded reads up to maxBytes from r and fails with an error wrapping
// ErrResponseTooLarge when the body exceeds maxBytes, instead of silently
// truncating the payload. Callers remain responsible for closing r.
func ReadBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: limit %d bytes", ErrResponseTooLarge, maxBytes)
	}
	return body, nil
}

// DrainAndClose discards up to 4 KiB of remaining body and closes r so HTTP
// keep-alive connections can be reused without blocking on large bodies.
func DrainAndClose(r io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r, 4096))
	_ = r.Close()
}

// blockedPublicIPv4Prefixes lists special-use IPv4 ranges that outbound public
// clients must never connect to, including RFC1918, CGNAT, link-local metadata,
// TEST-NET ranges, benchmarking, and multicast/reserved space.
var blockedPublicIPv4Prefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

// blockedPublicIPv6Prefixes lists special-purpose IPv6 ranges to block: NAT64
// translation prefixes (which embed IPv4 space), discard-only space, and
// documentation ranges.
var blockedPublicIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("3fff::/20"),
}

// IsPublicIP reports whether addr is a globally routable public unicast
// address. IPv4-mapped IPv6 addresses are unwrapped before evaluation.
func IsPublicIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	if addr.Is4() || addr.Is4In6() {
		v4 := addr.Unmap()
		if !v4.IsGlobalUnicast() {
			return false
		}
		for _, prefix := range blockedPublicIPv4Prefixes {
			if prefix.Contains(v4) {
				return false
			}
		}
		return true
	}
	for _, prefix := range blockedPublicIPv6Prefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && addr.Zone() == ""
}

// PublicOnlyDialContext resolves the target host, rejects any non-public
// resolved address, and dials a vetted IP directly so DNS rebinding cannot
// redirect the connection to an internal address between check and connect.
func PublicOnlyDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid address %q: %w", addr, err)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve %s: no addresses", host)
	}
	vetted := make([]netip.Addr, 0, len(ips))
	for _, resolved := range ips {
		ip, ok := netip.AddrFromSlice(resolved.IP)
		if !ok {
			return nil, fmt.Errorf("resolve %s: invalid address %s", host, resolved.IP)
		}
		ip = ip.Unmap()
		if !IsPublicIP(ip) {
			return nil, fmt.Errorf("host %s resolves to disallowed address %s", host, resolved.IP)
		}
		vetted = append(vetted, ip)
	}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	var lastErr error
	for _, ip := range vetted {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, fmt.Errorf("dial %s: %w", host, lastErr)
}

// NewPublicOnlyHTTPClient returns an http.Client hardened for fetching untrusted
// URLs (such as client metadata documents or webhooks): bounded timeout, no
// proxy, no automatic redirects, and PublicOnlyDialContext SSRF protection.
func NewPublicOnlyHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           PublicOnlyDialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
