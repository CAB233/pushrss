package notifier

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	privateIPv4PrefixRe = regexp.MustCompile(`^(?:127\.|0\.|10\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2\d|3[01])\.)`)
	privateIPv6PrefixRe = regexp.MustCompile(`(?i)^(?:::|fc|fd|fe[89ab])`)
)

// PublicURL validates that raw is a public HTTP or HTTPS URL without credentials
// and not targeting loopback, private, link-local, or internal hostnames/IPs.
// It returns the normalized URL string.
func PublicURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("请输入有效的 HTTP 或 HTTPS 地址")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return "", errors.New("请输入有效的 HTTP 或 HTTPS 地址")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("请使用公开的 HTTP 或 HTTPS 地址")
	}
	if u.Opaque != "" || u.Host == "" {
		return "", errors.New("请输入有效的 HTTP 或 HTTPS 地址")
	}
	if u.User != nil {
		return "", errors.New("请使用公开的 HTTP 或 HTTPS 地址")
	}

	port := u.Port()
	if port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", errors.New("请输入有效的 HTTP 或 HTTPS 地址")
		}
	}

	rawHost := u.Hostname()
	if rawHost == "" {
		return "", errors.New("请输入有效的 HTTP 或 HTTPS 地址")
	}
	host := strings.TrimSuffix(strings.ToLower(strings.Trim(rawHost, "[]")), ".")
	if host == "" {
		return "", errors.New("请使用公开的 HTTP 或 HTTPS 地址")
	}

	if isBlockedHost(host) {
		return "", errors.New("请使用公开的 HTTP 或 HTTPS 地址")
	}

	// Normalize URL similar to WHATWG URL.href.
	u.Scheme = scheme
	normHost := strings.ToLower(rawHost)
	if strings.Contains(normHost, ":") && !strings.HasPrefix(normHost, "[") {
		normHost = "[" + normHost + "]"
	}
	isDefaultPort := (scheme == "http" && port == "80") || (scheme == "https" && port == "443")
	if port != "" && !isDefaultPort {
		u.Host = normHost + ":" + port
	} else {
		u.Host = normHost
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

func isBlockedHost(host string) bool {
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") {
		return true
	}

	if privateIPv4PrefixRe.MatchString(host) {
		return true
	}
	if strings.Contains(host, ":") && privateIPv6PrefixRe.MatchString(host) {
		return true
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		return isBlockedAddr(addr)
	}

	// Reject non-canonical numeric IPv4 forms (e.g. 2130706433, 0x7f000001, 0177.0.0.1, 127.1).
	if addr, ok := parseNonCanonicalIPv4(host); ok {
		return isBlockedAddr(addr)
	}

	return false
}

func isBlockedAddr(addr netip.Addr) bool {
	u := addr.Unmap()
	if u.IsLoopback() || u.IsPrivate() || u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() ||
		u.IsUnspecified() || u.IsMulticast() {
		return true
	}
	if u.Is4() {
		b := u.As4()
		// 0.0.0.0/8 ("this host on this network")
		if b[0] == 0 {
			return true
		}
	}
	return false
}

// parseNonCanonicalIPv4 parses shorthand/octal/hex IPv4 forms accepted by some OS resolvers.
func parseNonCanonicalIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var ip uint64
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		ip = vals[0]
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = (vals[0] << 24) | vals[1]
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = (vals[0] << 24) | (vals[1] << 16) | vals[2]
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = (vals[0] << 24) | (vals[1] << 16) | (vals[2] << 8) | vals[3]
	}
	return netip.AddrFrom4([4]byte{
		byte(ip >> 24),
		byte(ip >> 16),
		byte(ip >> 8),
		byte(ip),
	}), true
}
