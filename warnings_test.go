// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

// runLog is what a run that ends at once logs, and its error.
func runLog(o Options) (string, error) {
	var buf bytes.Buffer
	o.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := New(o, &fakeBackend{}).Run(ctx)
	return buf.String(), err
}

// Without an address there is nothing to listen on: Go would take a random
// port on every interface.
func TestRunNeedsAnAddress(t *testing.T) {
	out, err := runLog(Options{})
	if err == nil || !strings.Contains(err.Error(), "Bind") {
		t.Errorf("err = %v, want one that names Bind", err)
	}
	if strings.Contains(out, "web.listening") {
		t.Errorf("listened: %s", out)
	}
}

// A user without a password lets in whoever knows the name, and the log says
// so.
func TestRunWarnsOfMissingPassword(t *testing.T) {
	for _, tc := range []struct {
		user, password string
		want           bool
	}{
		{"admin", "", true},
		{"admin", "s3cret", false},
		{"", "s3cret", false},
		{"", "", false},
	} {
		out, err := runLog(Options{Bind: "127.0.0.1:0", User: tc.user, Password: tc.password})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out, "web.no_password"); got != tc.want {
			t.Errorf("user=%q password=%q: warned = %v, want %v: %s", tc.user, tc.password, got, tc.want, out)
		}
		if strings.Contains(out, "web.open") {
			t.Errorf("user=%q password=%q: loopback counts as open: %s", tc.user, tc.password, out)
		}
	}
}

// An address other machines reach, without credentials and without a list of
// peers, is worth a warning.
func TestOpenToTheNetwork(t *testing.T) {
	addr := func(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 8080} }
	for _, tc := range []struct {
		name string
		opts Options
		addr net.Addr
		want bool
	}{
		{"every interface", Options{}, addr("0.0.0.0"), true},
		{"every interface, IPv6", Options{}, addr("::"), true},
		{"one interface", Options{}, addr("192.0.2.10"), true},
		{"loopback", Options{}, addr("127.0.0.1"), false},
		{"loopback, IPv6", Options{}, addr("::1"), false},
		{"credentials", Options{User: "u", Password: "p"}, addr("0.0.0.0"), false},
		{"peers", Options{AllowedPeers: []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32")}}, addr("0.0.0.0"), false},
	} {
		if got := New(tc.opts, &fakeBackend{}).openToNetwork(tc.addr); got != tc.want {
			t.Errorf("%s: open = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A failed login is logged with the address it came from and without what was
// typed; many of them make one line, not one each.
func TestFailedLoginIsLogged(t *testing.T) {
	var buf bytes.Buffer
	h := New(Options{User: "admin", Password: "s3cret", Logger: slog.New(slog.NewTextHandler(&buf, nil))}, &fakeBackend{}).Handler()

	request(h, http.MethodGet, "/", "localhost", testPeer) // the browser's first request, before it asks
	request(h, http.MethodGet, "/", "localhost", testPeer, func(r *http.Request) { r.SetBasicAuth("admin", "s3cret") })
	if buf.Len() != 0 {
		t.Errorf("logged without a failed login: %s", buf.String())
	}
	for range 50 {
		rec := request(h, http.MethodGet, "/", "localhost", testPeer, func(r *http.Request) { r.SetBasicAuth("typed-user", "typed-password") })
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	}
	out := buf.String()
	if strings.Count(out, "web.login_failed") != 1 || !strings.Contains(out, "level=WARN") || !strings.Contains(out, "peer=192.0.2.7") {
		t.Errorf("want one warning with the peer, got: %s", out)
	}
	if strings.Contains(out, "typed") {
		t.Errorf("the line holds what was typed: %s", out)
	}
}

// The line after a pause carries how many failed logins had none.
func TestFailedLoginsBetweenLinesAreCounted(t *testing.T) {
	var buf bytes.Buffer
	var l refusalLog
	log := slog.New(slog.NewTextHandler(&buf, nil))
	start := time.Now()
	for i := range 5 {
		l.add(log, "web.login_failed", testPeer, start.Add(time.Duration(i)*time.Second))
	}
	l.add(log, "web.login_failed", testPeer, start.Add(refusalLogInterval))
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "unlogged=0") || !strings.Contains(lines[1], "unlogged=4") {
		t.Errorf("lines = %q", lines)
	}
}
