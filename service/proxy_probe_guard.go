package service

import (
	"net"
	"net/url"
	"strconv"
	"strings"
)

// ProbeTargetAllowed reports whether a server-injected probe destination is
// acceptable to dial through a managed proxy. Destinations that are loopback,
// link-local, private or otherwise non-public IP literals are rejected so a
// probe can never reach the local console, cloud metadata endpoints or the
// sidecar controller through an upstream exit. Hostnames are allowed only over
// http/https without userinfo; the caller owns the target list.
func ProbeTargetAllowed(target string) bool {
	parsed, err := url.Parse(target)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	if parsed.Fragment != "" || parsed.Opaque != "" {
		return false
	}
	return probeHostIsPublic(parsed.Hostname())
}

// ProbeTargetsAllowed reports whether every server-injected target passes
// ProbeTargetAllowed. A prober with custom targets outside the allow shape is
// rejected as a configuration error rather than dialed.
func ProbeTargetsAllowed(exit []ProxyExitTarget, quality []ProxyQualityTarget) bool {
	for _, target := range exit {
		if !ProbeTargetAllowed(target.URL) {
			return false
		}
	}
	for _, target := range quality {
		if !ProbeTargetAllowed(target.URL) {
			return false
		}
	}
	return true
}

// probeHostIsPublic rejects IP literals that are loopback, private, link-local,
// unspecified or multicast. Hostnames are permitted here because the outbound
// transport resolves them behind its own DNS and SSRF boundary; an IP literal
// is decided statically at configuration time.
func probeHostIsPublic(host string) bool {
	if parsed := net.ParseIP(host); parsed != nil {
		return parsed.IsGlobalUnicast() && !parsed.IsPrivate() && !parsed.IsLoopback() &&
			!parsed.IsLinkLocalUnicast() && !parsed.IsLinkLocalMulticast() && !parsed.IsUnspecified()
	}
	// A non-canonical numeric IPv4 host such as 127.1 or 2130706433 is not an
	// IP literal to net/url but still resolves as one; decide it as an address.
	if canonical, ok := canonicalNumericIPv4(host); ok {
		return canonical
	}
	if probeHostAllNumeric(host) {
		return false
	}
	lower := strings.TrimSuffix(strings.ToLower(host), ".")
	return lower != "" && lower != "localhost" && lower != "localhost.localdomain" &&
		!strings.HasSuffix(lower, ".localhost") && lower != "ip6-localhost" && lower != "ip6-loopback"
}

// probeHostAllNumeric reports whether every non-empty dot-separated label
// consists of numeric forms (decimal, octal or 0x-hex). Such a host is never
// accepted as a hostname, so all-numeric shapes that canonicalNumericIPv4 does
// not read as an address (a trailing dot, five parts) are rejected.
func probeHostAllNumeric(host string) bool {
	labels := 0
	for _, part := range strings.Split(host, ".") {
		digits := part
		if part == "" {
			continue
		}
		labels++
		base := 10
		if part[0] == '0' {
			base, digits = 8, part[1:]
			if len(part) >= 2 && (part[1] == 'x' || part[1] == 'X') {
				base, digits = 16, part[2:]
			}
		}
		if digits == "" && base != 8 {
			return false
		}
		for i := range len(digits) {
			ch := digits[i]
			if ch >= '0' && ch <= '9' {
				continue
			}
			if base == 16 && ((ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
				continue
			}
			return false
		}
		if base == 8 && strings.ContainsAny(digits, "89") {
			return false
		}
	}
	return labels > 0
}

// canonicalNumericIPv4 parses a host in inet_aton syntax and returns its
// public-unicast verdict. A host of 1 to 4 dot-separated parts, each zero or
// more octal, decimal or 0x-hex digits, is one IPv4 address: every part but
// the last names one byte and the last part fills the remaining bytes
// (a.b.c.d, a.b.c, a.b, a).
func canonicalNumericIPv4(host string) (bool, bool) {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false, false
	}
	values := make([]uint64, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return false, false
		}
		base := uint64(10)
		digits := part
		if part[0] == '0' {
			base, digits = 8, part[1:]
			if len(part) >= 2 && (part[1] == 'x' || part[1] == 'X') {
				base, digits = 16, part[2:]
			}
		}
		n, err := strconv.ParseUint(digits, int(base), 32)
		if err != nil {
			return false, false
		}
		values = append(values, n)
	}
	var value uint64
	for i, n := range values {
		bits := uint64(8)
		if i == len(values)-1 {
			bits = 8 * uint64(5-len(values))
		}
		if n >= uint64(1)<<bits {
			return false, false
		}
		value = value<<bits | n
	}
	if value > 0xffffffff {
		return false, false
	}
	ip := net.IPv4(byte(value>>24), byte(value>>16), byte(value>>8), byte(value))
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() &&
		!ip.IsLinkLocalUnicast() && !ip.IsUnspecified(), true
}
