// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"strings"
	"testing"
)

func publicError(text string) string {
	r := &Report{Schema: SchemaID, Kind: KindStartup, ID: "startup-0123456789abcdef", Variant: Full, Salt: []byte("salt"), Error: text}
	return r.Public().Error
}

// The public variant hashes what has the form of an identifier in a free
// text, without the bridge naming it.
func TestPublicHashesIdentifiersInText(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		gone       []string
		keep       []string
	}{
		{"lookup", "dial tcp: lookup broker.example.org: no such host", []string{"broker", "example"}, []string{"dial tcp: lookup host-", ": no such host"}},
		{"lookup with server", "lookup mybroker on 192.0.2.53:53: server misbehaving", []string{"mybroker", "192.0.2.53"}, []string{"lookup host-", " on ip-", ":53: server misbehaving"}},
		{"lookup, server over IPv6", "lookup mybroker.example.org. on [2001:db8::53]:53: no such host", []string{"mybroker", "2001:db8"}, []string{"lookup host-", "]:53: no such host"}},
		{"dial network and name", "dial tcp broker.example.org:1883: i/o timeout", []string{"broker"}, []string{"dial tcp host-", ":1883: i/o timeout"}},
		{"dial network, no port", "dial tcp mybroker: missing port in address", []string{"mybroker"}, []string{"dial tcp host-", ": missing port"}},
		{"dial name", "modbus: dial mymeter:502: connection refused", []string{"mymeter"}, []string{"modbus: dial host-", ":502: connection refused"}},
		{"connect to", "cannot connect to MyBroker.example.org:8883", []string{"MyBroker"}, []string{"connect to host-", ":8883"}},
		{"certificate", "tls: failed to verify certificate: x509: certificate is valid for nas.example.org, *.example.net, not mybroker", []string{"nas", "example", "mybroker"}, []string{"x509: certificate is valid for host-", ", not host-"}},
		{"certificate without names", "x509: certificate is not valid for any names, but wanted to match mybroker", []string{"mybroker"}, []string{"wanted to match host-"}},
		{"IPv6 before a colon", "connect 2001:db8::17: refused", []string{"2001:db8", "::17"}, []string{"connect ip-", ": refused"}},
		{"IPv6 after a colon", "addr:2001:db8::17", []string{"2001:db8", "::17"}, []string{"addr:ip-"}},
		{"IPv6 between colons", "peer:2001:db8:0:1:2:3:4:5: gone", []string{"2001:db8", ":4:5"}, []string{"peer:ip-", ": gone"}},
		{"IPv6 next to an underscore", "peer_2001:db8::17_up", []string{"2001:db8", "::17"}, []string{"peer_ip-", "_up"}},
		{"IPv6 in brackets", "[2001:db8::17]:1883", []string{"2001:db8"}, []string{"[ip-", "]:1883"}},
		{"IPv4 next to an underscore", "sensor_192.0.2.17_power", []string{"192.0.2.17"}, []string{"sensor_ip-", "_power"}},
		{"MAC next to an underscore", "sensor_02:00:5e:10:00:ab_power", []string{"02:00:5e"}, []string{"sensor_mac-", "_power"}},
		{"bare MAC next to an underscore", "sensor_02005e1000ab_power", []string{"02005e1000ab"}, []string{"sensor_mac-", "_power"}},
		{"MAC with underscores", "sensor_02_00_5e_10_00_ab_power", []string{"02_00_5e"}, []string{"sensor_mac-", "_power"}},
		{"dotted MAC, three groups", "arp 0200.5e10.00ab: stale", []string{"0200.5e10"}, []string{"arp mac-", ": stale"}},
		{"dotted MAC, six groups", "arp 02.00.5E.10.00.AB: stale", []string{"02.00.5E"}, []string{"arp mac-", ": stale"}},
		{"digest next to an underscore", "key_0123456789abcdef0123456789abcdef_x", []string{"0123456789abcdef"}, []string{"key_opaque-", "_x"}},
		{"URL next to an underscore", "url_https://broker.example.org/x", []string{"broker"}, []string{"url_https://url-"}},
		{"e-mail", "account max.muster+home@mail.example.org.", []string{"max", "muster", "example"}, []string{"account name-"}},
		{"Linux home", "open /home/maxm/bridge/config.yaml: permission denied", []string{"maxm"}, []string{"open /home/name-", "/bridge/config.yaml: permission denied"}},
		{"macOS home", "--config=/Users/maxm/config.yaml", []string{"maxm"}, []string{"--config=/Users/name-", "/config.yaml"}},
		{"Windows home", `open C:\Users\maxm\config.yaml: Access is denied.`, []string{"maxm"}, []string{`C:\Users\name-`, `\config.yaml`}},
	} {
		got := publicError(tc.text)
		for _, g := range tc.gone {
			if strings.Contains(got, g) {
				t.Errorf("%s: %q stays in %q", tc.name, g, got)
			}
		}
		for _, k := range tc.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%s: %q lost in %q", tc.name, k, got)
			}
		}
	}
}

// Ordinary text stays readable.
func TestPublicKeepsOrdinaryText(t *testing.T) {
	for _, text := range []string{
		"at 10:15:30, 2026-12-30T10:15:30.123+01:00, 00:00:59:12",
		"v1.2.3, 1.27.5, go1.27.5, 0.10.0-rc.1, github.com/SukramJ/go-mqtt@v0.9.1, x@v1.2.3-beta.dev",
		"after 1m30s, 250ms, 1h2m3.5s",
		"diagreport.Capture.Handle, *net.OpError, net/http.(*Server).Serve, foo::bar, std::vector, a :: b",
		"/usr/lib/bridge, /data/diagreports, homeassistant/sensor/home/kitchen, capture.go:178",
		"lookup failed: no such host; DNS lookup error: timeout; lookup table: 3 entries",
		"dial tcp: i/o timeout; dial tcp failed: later; dial timeout: 5s; connect: connection refused",
		"lookup localhost: no such host, connected to localhost:1883",
		"registers 40001:40010:2, ratio 3:4:5, 1/2/3, 12.5 %, 123456789012",
		"face, dead_beef, add_cafe, 0x1234abcd, [a:b:c], {x:1 y:2}",
		"set daikin2mqtt/living_room/set/power on, retained=true",
	} {
		if got := publicError(text); got != text {
			t.Errorf("changed:\n%q\n%q", text, got)
		}
	}
}

// A host name an error names is hashed in the other texts as well, to the same
// hash; a name of one word is not, because it may be an ordinary word.
func TestPublicHashesALearnedHostEverywhere(t *testing.T) {
	r := &Report{
		Schema: SchemaID, Kind: KindStartup, ID: "startup-0123456789abcdef", Variant: Full, Salt: []byte("salt"),
		Error: "lookup Broker.example.org: no such host; lookup mqtt: no such host",
		Log:   []LogRecord{{Message: "mqtt waits for broker.example.org"}},
	}
	p := r.Public()
	host, _, _ := strings.Cut(strings.TrimPrefix(p.Error, "lookup "), ":")
	if want := "mqtt waits for " + host; !strings.HasPrefix(host, "host-") || p.Log[0].Message != want {
		t.Errorf("message %q, want %q", p.Log[0].Message, want)
	}
	if strings.Contains(p.Error, "lookup mqtt") {
		t.Errorf("error %q", p.Error)
	}
}

// The parts of an address the bridge named only in part go as well.
func TestPublicHashesEMailWithKnownDomain(t *testing.T) {
	r := &Report{
		Schema: SchemaID, Kind: KindStartup, ID: "startup-0123456789abcdef", Variant: Full, Salt: []byte("salt"),
		Identifiers: []Identifier{{Class: "host", Value: "example.org"}}, Error: "login max.muster@example.org refused",
	}
	if got := r.Public().Error; strings.Contains(got, "muster") || !strings.HasPrefix(got, "login name-") {
		t.Errorf("error %q", got)
	}
}
