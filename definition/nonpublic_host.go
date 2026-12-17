package definition

import (
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// nonPublicHostProblems reports target.base_url, target.url and each
// absolute leaf step URL, in that order, whose literal host is not public
// (isNonPublicHost). A relative step URL takes base_url's host, which is
// reported once, at base_url.
func nonPublicHostProblems(d *Definition) []Problem {
	var ps []Problem
	check := func(path, u string) {
		for _, h := range urlHosts(u) {
			if isNonPublicHost(h) {
				// Never the URL: it can carry userinfo.
				ps = append(ps, Problem{Path: path, Message: cloudNonPublicHostMessage})
				return
			}
		}
	}
	if t := d.Target; t != nil {
		check("target.base_url", t.BaseURL)
		check("target.url", t.URL)
	}
	for i, sc := range d.Scenarios {
		forEachLeaf(sc.Steps, indexPath("scenarios", i), func(sp string, st *Step) {
			check(sp+".request.url", st.Request.URL)
		})
	}
	return ps
}

// urlHosts returns the literal hosts net/http may dial for an absolute
// http(s) URL, percent-decoded and without brackets: none for any other
// URL or for a host that holds a ${...} reference. A port of reference
// text alone gives a second host, read as if it rendered empty, since
// net/http then drops the ':' and reads the host again. Delimiters inside
// references do not count; from a reference ScanTemplate cannot read on,
// the text is literal, since Parse does not check target.url's templates.
func urlHosts(u string) []string {
	if !isAbsoluteHTTP(u) {
		return nil
	}
	// mask is u with every reference zeroed, so searches skip them and a
	// reference after a ':' reads as a port; ref marks the reference bytes.
	mask, ref := []byte(u), make([]bool, len(u))
	_ = scanTemplate(u, func(r TemplateRef) {
		for i := r.Start; i < r.End; i++ {
			mask[i], ref[i] = '0', true
		}
	})
	start := strings.Index(u, "://") + len("://")
	m, h, ref := string(mask[start:]), u[start:], ref[start:]
	if end := strings.IndexAny(m, "/?#"); end >= 0 {
		m, h = m[:end], h[:end]
	}
	// url.Parse takes the userinfo up to the last '@'.
	if at := strings.LastIndexByte(m, '@'); at >= 0 {
		m, h, ref = m[at+1:], h[at+1:], ref[at+1:]
	}
	var hosts []string
	if host, ok := authorityHost(m, h); ok {
		hosts = append(hosts, host)
	}
	if c := strings.LastIndexByte(m, ':'); c >= 0 && c < len(m)-1 && allRef(ref[c+1:len(m)]) {
		if host, ok := authorityHost(m[:c+1], h[:c+1]); ok && (len(hosts) == 0 || hosts[0] != host) {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func allRef(ref []bool) bool {
	for _, r := range ref {
		if !r {
			return false
		}
	}
	return true
}

// authorityHost returns the host of h, a URL's host and port, with m its
// mask; ok is false for a host that holds a reference.
func authorityHost(m, h string) (host string, ok bool) {
	// An IP literal runs from the last '[' to the next ']'. Newer url.Parse
	// drops any text before the '[', so "x[::1]" dials ::1.
	if lb := strings.LastIndexByte(m, '['); lb >= 0 {
		rb := strings.IndexByte(m[lb:], ']')
		if rb < 0 {
			return "", false
		}
		h = h[lb+1 : lb+rb]
	} else if c := strings.LastIndexByte(m, ':'); c >= 0 && c == len(m)-1 {
		// http.NewRequest drops an empty port's ':' and reads the rest
		// again, so "::" dials "" and "10.0.0.1:80:" dials 10.0.0.1.
		m, h = m[:c], h[:c]
		if c = strings.LastIndexByte(m, ':'); c >= 0 && isDigits(m[c+1:]) {
			h = h[:c]
		}
	} else if c >= 0 {
		h = h[:c]
	}
	if strings.Contains(h, "${") {
		return "", false
	}
	if dec, err := url.PathUnescape(h); err == nil {
		h = dec
	}
	return h, true
}

func isDigits(s string) bool {
	return strings.Trim(s, "0123456789") == ""
}

// isNonPublicHost reports whether h names a local or private address: no
// host at all, which net/http dials on the local machine, localhost or a
// name under .localhost, or an IP address (IPv4-mapped IPv6 and the legacy
// IPv4 forms included) that is loopback, unspecified, private (10/8,
// 172.16/12, 192.168/16, fc00::/7) or link-local unicast (169.254/16,
// fe80::/10). Case, trailing dots and a zone are ignored. Names are never
// resolved, and non-ASCII text is not mapped to ASCII as net/http does
// before dialing, so a host such as fullwidth 127.0.0.1 is not caught.
func isNonPublicHost(h string) bool {
	h = strings.ToLower(h)
	h, _, _ = strings.Cut(h, "%")
	h = strings.TrimRight(h, ".")
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		var ok bool
		if a, ok = parseLegacyIPv4(h); !ok {
			return false
		}
	}
	a = a.Unmap()
	return a.IsLoopback() || a.IsUnspecified() || a.IsPrivate() || a.IsLinkLocalUnicast()
}

// parseLegacyIPv4 reads the IPv4 forms inet_aton accepts and netip does
// not: one to four dot-separated parts, each decimal, 0x hex or 0-led
// octal, the last filling the bytes left (127.1, 2130706433, 0x7f.1).
func parseLegacyIPv4(s string) (netip.Addr, bool) {
	parts := strings.Split(s, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	var v uint64
	for i, p := range parts {
		base := 10
		switch {
		case strings.HasPrefix(p, "0x"):
			base, p = 16, p[2:]
		case len(p) > 1 && p[0] == '0':
			base, p = 8, p[1:]
		}
		n, err := strconv.ParseUint(p, base, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		bits := 8
		if i == len(parts)-1 {
			bits = 8 * (4 - i)
		}
		if n >= 1<<bits {
			return netip.Addr{}, false
		}
		v = v<<bits | n
	}
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}), true
}
