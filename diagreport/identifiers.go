// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// The forms a free text shows an identifier in. An underscore separates, as
// in "sensor_<mac>_power", so \b is of no use here: eachWord looks at the
// neighbours instead.
var (
	// macPattern finds six pairs with any separator, three groups of four
	// with dots, and twelve digits without one.
	macPattern  = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}[:._-]){5}[0-9A-Fa-f]{2}|(?:[0-9A-Fa-f]{4}\.){2}[0-9A-Fa-f]{4}|[0-9A-Fa-f]{12}`)
	ipv4Pattern = regexp.MustCompile(`(?:\d{1,3}\.){3}\d{1,3}`)
	// ipv6Pattern finds a run of hex groups with at least two colons, which
	// may have an address in it.
	ipv6Pattern = regexp.MustCompile(`[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,}(?:%[A-Za-z0-9_.-]+)?`)
	urlPattern  = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>|]+`)
	// opaquePattern finds a long hex run: a key, a token or a digest.
	opaquePattern = regexp.MustCompile(`[0-9A-Fa-f]{32,}`)
	emailPattern  = regexp.MustCompile(`([\p{L}\p{N}._%+-]+)@([\p{L}\p{N}.-]*[\p{L}\p{N}])`)
	// topLevelPattern is how a domain ends, and a version ("module@v1.2.3")
	// does not start.
	topLevelPattern = regexp.MustCompile(`\.\p{L}{2,}$`)
	versionPattern  = regexp.MustCompile(`^v\d+\.\d`)
	// homePattern finds the user of a home directory on Linux, macOS and
	// Windows, as far as the first space.
	homePattern = regexp.MustCompile(`((?:/(?:var|usr|export))?/home/|/Users/|[A-Za-z]:[\\/]+Users[\\/]+)([^/\\\s"'<>|:;,()\[\]]+)`)
)

const hostName = `["']?([^\s:"'/\\,;()\[\]<>|@]+)["']?`

// hostPatterns find the host names in the errors of the Go library and of
// what is built on it:
//
//	lookup <name>: no such host
//	lookup <name> on <server>:53: server misbehaving
//	dial tcp <name>: …, dial <name>:<port>, connect to <name>:<port>
//	x509: certificate is valid for <name>, <name>, not <name>
//	x509: certificate is not valid for any names, but wanted to match <name>
//	x509: certificate is valid for <n> names, but none matched <name>
//
// (net.DNSError and net.OpError, x509.HostnameError.)
var hostPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\blookup\s+` + hostName + `(?::|\s+on\s+\S+:\d+:)`),
	regexp.MustCompile(`(?i)\bdial(?:ing)?\s+(?:tcp|udp|tls)[46]?\s+` + hostName + `:`),
	regexp.MustCompile(`(?i)\b(?:dial(?:ing)?|connect(?:ing|ed|ion)?\s+to)\s+` + hostName + `:\d{1,5}`),
	regexp.MustCompile(`certificate is valid for ([^:;\n]+), not ` + hostName),
	regexp.MustCompile(`(?:but wanted to match|but none matched) ` + hostName),
}

// noHosts are the words that follow "lookup" or "dial" in a text about one,
// and the name every host has.
var noHosts = map[string]bool{
	"failed": true, "failure": true, "error": true, "errors": true, "timeout": true, "attempt": true, "result": true,
	"table": true, "address": true, "host": true, "port": true, "server": true, "localhost": true,
}

// hostSpans returns where v names a host in one of [hostPatterns], in order.
func hostSpans(v string) [][2]int {
	var out [][2]int
	add := func(lo, hi int) {
		name := strings.TrimRight(v[lo:hi], ".")
		if name != "" && !noHosts[strings.ToLower(name)] {
			out = append(out, [2]int{lo, lo + len(name)})
		}
	}
	for _, re := range hostPatterns {
		for _, m := range re.FindAllStringSubmatchIndex(v, -1) {
			for g := 2; g < len(m); g += 2 {
				// A certificate names several.
				lo := m[g]
				for name := range strings.SplitSeq(v[lo:m[g+1]], ", ") {
					add(lo, lo+len(name))
					lo += len(name) + len(", ")
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int { return a[0] - b[0] })
	end := 0
	return slices.DeleteFunc(out, func(s [2]int) bool {
		if s[0] < end {
			return true // found by two patterns
		}
		end = s[1]
		return false
	})
}

// hosts hashes the host names of [hostSpans].
func (p *publicizer) hosts(v string) string {
	spans := hostSpans(v)
	if len(spans) == 0 {
		return v
	}
	var b strings.Builder
	at := 0
	for _, s := range spans {
		b.WriteString(v[at:s[0]])
		b.WriteString(p.token("host", v[s[0]:s[1]]))
		at = s[1]
	}
	b.WriteString(v[at:])
	return b.String()
}

// maxLearned bounds the host names learnHosts adds in one report.
const maxLearned = 64

// learnHosts remembers the host names v's errors name, so that they are
// hashed wherever else the report has them. A name of one word is left out:
// "mqtt" is a host in many a container network, and a word in every log.
func (p *publicizer) learnHosts(v string) string {
	for _, s := range hostSpans(v) {
		name := v[s[0]:s[1]]
		if _, err := netip.ParseAddr(name); err == nil || !strings.Contains(name, ".") || len(name) > maxWordBytes {
			continue
		}
		if _, ok := p.known[name]; !ok && p.learned < maxLearned {
			p.learned++
			p.token("host", name)
		}
	}
	return v
}

// emails hashes the e-mail addresses of v, also one whose domain is a hash
// already.
func (p *publicizer) emails(v string) string {
	return replaceSubmatch(emailPattern, v, func(m []string, _ int) string {
		local, domain := m[1], m[2]
		switch {
		case p.tok[domain] && !p.tok[local]:
		case topLevelPattern.MatchString(domain) && !versionPattern.MatchString(domain):
		default:
			return m[0]
		}
		return p.token("name", m[0])
	})
}

// homes hashes the user in the home directories of v.
func (p *publicizer) homes(v string) string {
	return replaceSubmatch(homePattern, v, func(m []string, at int) string {
		if at > 0 && (isAlnum(v[at-1]) || strings.IndexByte("_.-", v[at-1]) >= 0) {
			return m[0] // a longer path or topic: "site/home/kitchen"
		}
		return m[1] + p.token("name", m[2])
	})
}

// macs hashes the MAC addresses of v.
func (p *publicizer) macs(v string) string {
	return eachWord(macPattern, v, func(m string) string {
		// Without a letter it is a number or a version, unless ":" or "-"
		// separates the pairs.
		if !strings.ContainsAny(m, ":-") && !hasHexLetter(m) {
			return m
		}
		return p.token("mac", strings.ToLower(m))
	})
}

// ipv6s hashes the IPv6 addresses of v, whatever colons and hex digits are
// next to them. "::" alone stays: it is every host's.
func (p *publicizer) ipv6s(v string) string {
	return replaceSubmatch(ipv6Pattern, v, func(m []string, at int) string {
		return p.ipv6Run(v, at, at+len(m[0]))
	})
}

// ipv6Run hashes the addresses in v[lo:hi], a match of ipv6Pattern: of the
// parts between two colons that are an address, the first and longest.
func (p *publicizer) ipv6Run(v string, lo, hi int) string {
	// An address with "::" at an end has nine parts at most.
	const maxParts = 9
	zone := hi
	if i := strings.IndexByte(v[lo:hi], '%'); i >= 0 {
		zone = lo + i
	}
	starts, ends := []int{lo}, []int{}
	for i := lo; i < zone; i++ {
		if v[i] == ':' {
			starts, ends = append(starts, i+1), append(ends, i)
		}
	}
	ends = append(ends, hi)
	var b strings.Builder
	at := lo
	for i := 0; i < len(starts); i++ {
		if starts[i] > 0 && isAlnum(v[starts[i]-1]) {
			continue
		}
		for j := min(i+maxParts, len(ends)) - 1; j >= i+2; j-- {
			if ends[j] < len(v) && isAlnum(v[ends[j]]) {
				continue
			}
			m := v[starts[i]:ends[j]]
			a, err := netip.ParseAddr(m)
			if err != nil {
				continue
			}
			if m != "::" {
				b.WriteString(v[at:starts[i]])
				b.WriteString(p.ip(a, m))
				at = ends[j]
			}
			i = j
			break
		}
	}
	b.WriteString(v[at:hi])
	return b.String()
}

// textIP hashes m when it is an IP address, and leaves it otherwise.
func (p *publicizer) textIP(m string) string {
	a, err := netip.ParseAddr(m)
	if err != nil {
		return m
	}
	return p.ip(a, m)
}

// eachWord replaces every match of re in v that no letter or digit is next
// to.
func eachWord(re *regexp.Regexp, v string, fn func(string) string) string {
	var b strings.Builder
	done, pos := 0, 0 // written up to, searched up to
	for pos < len(v) {
		m := re.FindStringIndex(v[pos:])
		if m == nil {
			break
		}
		lo, hi := pos+m[0], pos+m[1]
		if lo > 0 && isAlnum(v[lo-1]) || hi < len(v) && isAlnum(v[hi]) {
			// No other match starts in this run of letters and digits.
			for pos = lo; pos < len(v) && isAlnum(v[pos]); pos++ {
			}
			continue
		}
		b.WriteString(v[done:lo])
		b.WriteString(fn(v[lo:hi]))
		done, pos = hi, hi
	}
	if done == 0 {
		return v
	}
	b.WriteString(v[done:])
	return b.String()
}

// replaceSubmatch replaces every match of re in v by fn's result, which
// gets the match with its groups and where it starts.
func replaceSubmatch(re *regexp.Regexp, v string, fn func(m []string, at int) string) string {
	ms := re.FindAllStringSubmatchIndex(v, -1)
	if ms == nil {
		return v
	}
	var b strings.Builder
	done := 0
	for _, m := range ms {
		groups := make([]string, len(m)/2)
		for g := range groups {
			if m[2*g] >= 0 {
				groups[g] = v[m[2*g]:m[2*g+1]]
			}
		}
		b.WriteString(v[done:m[0]])
		b.WriteString(fn(groups, m[0]))
		done = m[1]
	}
	b.WriteString(v[done:])
	return b.String()
}

func hasHexLetter(s string) bool {
	return strings.ContainsAny(s, "abcdefABCDEF")
}
