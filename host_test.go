// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

const (
	testProxy = "172.30.32.2:41000"
	testPeer  = "192.0.2.7:41000"
)

// request sends one request to h as the peer from, naming host.
func request(h http.Handler, method, path, host, from string, mod ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, http.NoBody)
	if method == http.MethodPost {
		req = httptest.NewRequest(method, path, strings.NewReader(`{"key":"x","value":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://"+host)
	}
	req.Host, req.RemoteAddr = host, from
	for _, m := range mod {
		m(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Without credentials the page answers requests for its address, localhost
// and the configured names.
func TestHostsThePageAnswersTo(t *testing.T) {
	opts := Options{Bind: "bound.example:8080", AllowedHosts: []string{"bridge", "Page.Example.", "proxy.example:8443", ""}}
	for host, want := range map[string]int{
		"127.0.0.1":          http.StatusOK,
		"127.0.0.1:8080":     http.StatusOK,
		"192.0.2.10:8080":    http.StatusOK,
		"[::1]":              http.StatusOK,
		"[::1]:8080":         http.StatusOK,
		"[2001:db8::1]:8080": http.StatusOK,
		"localhost":          http.StatusOK,
		"LocalHost:8080":     http.StatusOK,
		"localhost.:8080":    http.StatusOK,
		"bridge":             http.StatusOK,
		"bridge:8080":        http.StatusOK,
		"page.example":       http.StatusOK,
		"proxy.example":      http.StatusOK,
		"bound.example:8080": http.StatusOK,

		"":                        http.StatusForbidden,
		":8080":                   http.StatusForbidden,
		"other.example":           http.StatusForbidden,
		"other.example:8080":      http.StatusForbidden,
		"localhost.other.example": http.StatusForbidden,
		"127.0.0.1.other.example": http.StatusForbidden,
		"sub.page.example":        http.StatusForbidden,
	} {
		fb := &fakeBackend{}
		h := New(opts, fb).Handler()
		for _, path := range []string{"/", "/api/status", "/nope"} {
			wantPath := want
			if want == http.StatusOK && path == "/nope" {
				wantPath = http.StatusNotFound
			}
			if got := request(h, http.MethodGet, path, host, testPeer).Code; got != wantPath {
				t.Errorf("GET %s for %q: status = %d, want %d", path, host, got, wantPath)
			}
		}
		if got := request(h, http.MethodPost, "/api/write", host, testPeer).Code; got != want {
			t.Errorf("POST for %q: status = %d, want %d", host, got, want)
		}
		if written := fb.lastKey != ""; written != (want == http.StatusOK) {
			t.Errorf("POST for %q: reached the backend = %v", host, written)
		}
	}
}

// The answer names the option to set, and the hardening headers are on it.
func TestRefusedHostNamesTheOption(t *testing.T) {
	rec := request(New(Options{}, &fakeBackend{}).Handler(), http.MethodGet, "/", "other.example", testPeer)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AllowedHosts") {
		t.Errorf("status %d, body %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("the answer lacks the hardening headers")
	}
}

// With credentials every name is fine: a proxy's name needs no option.
func TestHostIsFreeWithCredentials(t *testing.T) {
	h := New(Options{User: "admin", Password: "s3cret"}, &fakeBackend{}).Handler()
	if got := request(h, http.MethodGet, "/api/status", "other.example", testPeer).Code; got != http.StatusUnauthorized {
		t.Errorf("without credentials: status = %d, want 401", got)
	}
	login := func(r *http.Request) { r.SetBasicAuth("admin", "s3cret") }
	if got := request(h, http.MethodGet, "/api/status", "other.example", testPeer, login).Code; got != http.StatusOK {
		t.Errorf("with credentials: status = %d, want 200", got)
	}
}

// A trusted proxy passes the browser's Host on. The connection decides, not
// a header.
func TestTrustedProxyNamesAnyHost(t *testing.T) {
	forwarded := func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "172.30.32.2")
		r.Header.Set("X-Forwarded-Host", "localhost")
		r.Header.Set("X-Ingress-Path", "/api/hassio_ingress/token")
	}
	h := New(Options{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32")}}, &fakeBackend{}).Handler()
	for _, tc := range []struct {
		from string
		want int
	}{
		{testProxy, http.StatusOK},
		{"[::ffff:172.30.32.2]:41000", http.StatusOK},
		{"172.30.32.3:41000", http.StatusForbidden},
		{testPeer, http.StatusForbidden},
		{"", http.StatusForbidden},
	} {
		if got := request(h, http.MethodGet, "/", "home.example:8123", tc.from, forwarded).Code; got != tc.want {
			t.Errorf("GET from %q: status = %d, want %d", tc.from, got, tc.want)
		}
		if got := request(h, http.MethodPost, "/api/write", "home.example:8123", tc.from, forwarded).Code; got != tc.want {
			t.Errorf("POST from %q: status = %d, want %d", tc.from, got, tc.want)
		}
	}
	without := New(Options{}, &fakeBackend{}).Handler()
	if got := request(without, http.MethodGet, "/", "home.example:8123", testProxy, forwarded).Code; got != http.StatusForbidden {
		t.Errorf("without the option: status = %d, want 403", got)
	}
}

// A server that a bridge mounts on another one's mux takes over what the
// outer one decided about the Host header.
func TestMountedServerTakesOverTheHostCheck(t *testing.T) {
	login := func(r *http.Request) { r.SetBasicAuth("admin", "s3cret") }
	mounted := func(o Options) http.Handler {
		inner := New(Options{}, &fakeBackend{}).Handler()
		o.Routes = func(mux *http.ServeMux) {
			mux.Handle("GET /own/", http.StripPrefix("/own", inner))
		}
		return New(o, &fakeBackend{}).Handler()
	}
	proxy := []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32")}
	for name, o := range map[string]Options{
		"credentials": {User: "admin", Password: "s3cret"},
		"name":        {AllowedHosts: []string{"page.example"}},
		"proxy":       {TrustedProxies: proxy},
	} {
		if got := request(mounted(o), http.MethodGet, "/own/api/health", "page.example", testProxy, login).Code; got != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", name, got)
		}
	}
	if got := request(mounted(Options{}), http.MethodGet, "/own/api/health", "page.example", testProxy).Code; got != http.StatusForbidden {
		t.Errorf("no option: status = %d, want 403", got)
	}
}

// With AllowedPeers set, only the listed addresses are served, on every
// route and before the credentials.
func TestAllowedPeers(t *testing.T) {
	peers := []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32"), netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	login := func(r *http.Request) {
		r.SetBasicAuth("admin", "s3cret")
		r.Header.Set("X-Forwarded-For", "172.30.32.2")
	}
	for name, o := range map[string]Options{
		"open":        {AllowedPeers: peers},
		"credentials": {AllowedPeers: peers, User: "admin", Password: "s3cret"},
		"proxy":       {AllowedPeers: peers, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}},
	} {
		fb := &fakeBackend{}
		h := New(o, fb).Handler()
		for from, want := range map[string]int{
			testProxy:                    http.StatusOK,
			"[::ffff:172.30.32.2]:41000": http.StatusOK,
			"127.0.0.1:41000":            http.StatusOK,
			"[fd00::7]:41000":            http.StatusOK,
			"172.30.33.5:41000":          http.StatusForbidden,
			testPeer:                     http.StatusForbidden,
			"[::1]:41000":                http.StatusForbidden,
			"":                           http.StatusForbidden,
			"[::ffff:172.30.33.5]:41000": http.StatusForbidden,
		} {
			fb.lastKey = ""
			for _, path := range []string{"/", "/api/status"} {
				if got := request(h, http.MethodGet, path, "localhost:8080", from, login).Code; got != want {
					t.Errorf("%s: GET %s from %q: status = %d, want %d", name, path, from, got, want)
				}
			}
			if got := request(h, http.MethodPost, "/api/write", "localhost:8080", from, login).Code; got != want {
				t.Errorf("%s: POST from %q: status = %d, want %d", name, from, got, want)
			}
			if written := fb.lastKey != ""; written != (want == http.StatusOK) {
				t.Errorf("%s: POST from %q: reached the backend = %v", name, from, written)
			}
		}
	}
}
