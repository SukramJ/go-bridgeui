// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

var errReadOnly = errors.New("set WEB_USER and WEB_PASSWORD to write")

// jsonError is the message of a JSON error answer.
func jsonError(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Errorf("answer is no JSON: %v: %s", err, rec.Body)
	}
	return v.Error
}

// AuthorizeWrite decides by the request who may write: a refusal is a 403 with
// its text, and the backend is not asked. Reading stays open.
func TestAuthorizeWrite(t *testing.T) {
	fb := &fakeBackend{}
	h := New(Options{AuthorizeWrite: func(r *http.Request) error {
		if r.RemoteAddr == testPeer || r.Header.Get("X-Forwarded-For") != "" || r.Host != "localhost" {
			return errReadOnly
		}
		return nil
	}}, fb).Handler()

	const local = "127.0.0.1:41000"
	forwarded := func(r *http.Request) { r.Header.Set("X-Forwarded-For", "192.0.2.7") }
	noJSON := func(r *http.Request) { r.Body = http.NoBody }
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"peer":            request(h, http.MethodPost, "/api/write", "localhost", testPeer),
		"escaped path":    request(h, http.MethodPost, "/api/%77rite", "localhost", testPeer),
		"query":           request(h, http.MethodPost, "/api/write?x=1", "localhost", testPeer),
		"header":          request(h, http.MethodPost, "/api/write", "localhost", local, forwarded),
		"host":            request(h, http.MethodPost, "/api/write", "192.0.2.10", local),
		"before the body": request(h, http.MethodPost, "/api/write", "localhost", testPeer, noJSON),
	} {
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403", name, rec.Code)
		} else if got := jsonError(t, rec); got != errReadOnly.Error() {
			t.Errorf("%s: error = %q, want the hook's text", name, got)
		}
	}
	if fb.lastKey != "" {
		t.Errorf("a refused write reached the backend: %q", fb.lastKey)
	}
	if got := request(h, http.MethodGet, "/api/items", "localhost", testPeer).Code; got != http.StatusOK {
		t.Errorf("reading: status = %d, want 200", got)
	}
	if rec := request(h, http.MethodPost, "/api/write", "localhost", local); rec.Code != http.StatusOK || fb.lastKey != "x" {
		t.Errorf("allowed: status = %d, key = %q, want 200 and x", rec.Code, fb.lastKey)
	}
}

// AuthorizeWrite comes after the server's own checks: what they refuse it is
// not asked about, so it cannot allow it.
func TestAuthorizeWriteComesLast(t *testing.T) {
	asked := 0
	allow := func(*http.Request) error { asked++; return nil }
	set := func(key, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(key, value) }
	}
	for _, tc := range []struct {
		name string
		opts Options
		host string
		mod  func(*http.Request)
		want int
	}{
		{"no credentials", Options{User: "admin", Password: "s3cret"}, "localhost", nil, http.StatusUnauthorized},
		{"unknown host", Options{}, "other.example", nil, http.StatusForbidden},
		{"unknown peer", Options{AllowedPeers: []netip.Prefix{netip.MustParsePrefix("172.30.32.2/32")}}, "localhost", nil, http.StatusForbidden},
		{"no JSON", Options{}, "localhost", set("Content-Type", "text/plain"), http.StatusUnsupportedMediaType},
		{"cross-site", Options{}, "localhost", set("Sec-Fetch-Site", "cross-site"), http.StatusForbidden},
		{"foreign origin", Options{}, "localhost", set("Origin", "http://other.example"), http.StatusForbidden},
	} {
		fb := &fakeBackend{}
		tc.opts.AuthorizeWrite = allow
		var mods []func(*http.Request)
		if tc.mod != nil {
			mods = append(mods, tc.mod)
		}
		rec := request(New(tc.opts, fb).Handler(), http.MethodPost, "/api/write", tc.host, testPeer, mods...)
		if rec.Code != tc.want || asked != 0 || fb.lastKey != "" {
			t.Errorf("%s: status = %d, want %d; asked %d times, key %q", tc.name, rec.Code, tc.want, asked, fb.lastKey)
		}
	}
	rec := request(New(Options{AuthorizeWrite: allow}, &fakeBackend{}).Handler(), http.MethodPost, "/api/write", "localhost", testPeer)
	if rec.Code != http.StatusOK || asked != 1 {
		t.Errorf("a request the server accepts: status = %d, asked %d times, want 200 and once", rec.Code, asked)
	}
}

// A refused write is logged like a failed login: with the address it came
// from, and many of them make one line.
func TestRefusedWriteIsLogged(t *testing.T) {
	var buf bytes.Buffer
	h := New(Options{
		Logger:         slog.New(slog.NewTextHandler(&buf, nil)),
		AuthorizeWrite: func(*http.Request) error { return errReadOnly },
	}, &fakeBackend{}).Handler()
	for range 50 {
		request(h, http.MethodPost, "/api/write", "localhost", testPeer)
	}
	out := buf.String()
	if strings.Count(out, "web.write_refused") != 1 || !strings.Contains(out, "level=WARN") ||
		!strings.Contains(out, "peer=192.0.2.7") || !strings.Contains(out, errReadOnly.Error()) {
		t.Errorf("want one warning with the peer and the reason, got: %s", out)
	}
}

// The warning of a page open to the network says that whoever reaches it can
// write only where nothing else decides that.
func TestOpenHintNamesWritingWithoutAuthorizeWrite(t *testing.T) {
	addr := &net.TCPAddr{IP: net.ParseIP("0.0.0.0"), Port: 8080}
	for _, tc := range []struct {
		name string
		opts Options
		want bool
	}{
		{"without", Options{}, true},
		{"with", Options{AuthorizeWrite: func(*http.Request) error { return nil }}, false},
	} {
		var buf bytes.Buffer
		tc.opts.Logger = slog.New(slog.NewTextHandler(&buf, nil))
		New(tc.opts, &fakeBackend{}).warnOpen(addr)
		out := buf.String()
		if !strings.Contains(out, "web.open") || strings.Contains(out, "write through it") != tc.want {
			t.Errorf("%s AuthorizeWrite: %s", tc.name, out)
		}
	}
}
