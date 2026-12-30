// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func shortBodyTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	old := bodyTimeout
	bodyTimeout = d
	t.Cleanup(func() { bodyTimeout = old })
}

// A request that announces a body and does not send it is answered and its
// connection closed within the body timeout, whatever the answer is.
func TestAnnouncedBodyHasADeadline(t *testing.T) {
	shortBodyTimeout(t, 200*time.Millisecond)
	open := Options{}
	auth := Options{User: "admin", Password: "s3cret"}
	for _, tc := range []struct {
		name, head string
		opts       Options
		want       int
	}{
		{"no credentials", "POST /api/write HTTP/1.1\r\nContent-Length: 10\r\n", auth, http.StatusUnauthorized},
		{"no credentials, chunked", "POST /api/write HTTP/1.1\r\nTransfer-Encoding: chunked\r\n", auth, http.StatusUnauthorized},
		{"GET with a body", "GET /api/health HTTP/1.1\r\nContent-Length: 10\r\n", open, http.StatusOK},
		{"unknown path", "GET /nope HTTP/1.1\r\nContent-Length: 10\r\n", open, http.StatusNotFound},
		{"method", "PUT /api/write HTTP/1.1\r\nContent-Length: 10\r\n", open, http.StatusMethodNotAllowed},
		{"content type", "POST /api/write HTTP/1.1\r\nContent-Length: 10\r\n", open, http.StatusUnsupportedMediaType},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newTestServer(tc.opts, &fakeBackend{})
			defer ts.Close()
			conn, err := net.Dial("tcp", ts.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			if _, err := io.WriteString(conn, tc.head+"Host: localhost\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			br := bufio.NewReader(conn)
			res, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatalf("no answer within 3s: %v", err)
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != tc.want {
				t.Errorf("status = %d, want %d", res.StatusCode, tc.want)
			}
			if _, err := io.Copy(io.Discard, res.Body); err != nil {
				t.Fatal(err)
			}
			if _, err := br.ReadByte(); err != io.EOF {
				t.Errorf("connection after the answer: %v, want it closed", err)
			}
		})
	}
}

// slowBackend takes its time for a write, unless the request ends first.
type slowBackend struct {
	fakeBackend
	d time.Duration
}

func (b *slowBackend) Write(ctx context.Context, _, _, _ string) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(b.d):
		return nil
	}
}

// The body timeout is for the body only: a handler that has read it may work
// longer than that, on the server's own routes and on a bridge's.
func TestBodyDeadlineEndsWithTheBody(t *testing.T) {
	shortBodyTimeout(t, 150*time.Millisecond)
	b := &slowBackend{d: 600 * time.Millisecond}
	ts := newTestServer(Options{Routes: func(mux *http.ServeMux) {
		mux.HandleFunc("POST /api/own", func(w http.ResponseWriter, r *http.Request) {
			if _, err := io.ReadAll(r.Body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := b.Write(r.Context(), "", "", ""); err != nil {
				w.WriteHeader(http.StatusGatewayTimeout)
			}
		})
	}}, b)
	defer ts.Close()
	for _, path := range []string{"/api/write", "/api/own"} {
		res, err := http.Post(ts.URL+path, "application/json", strings.NewReader(`{"key":"x","value":1}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", path, res.StatusCode)
		}
	}
}

// The event stream has no body and outlives the body timeout.
func TestBodyDeadlineLeavesTheEventStream(t *testing.T) {
	shortBodyTimeout(t, 100*time.Millisecond)
	fb := &fakeBackend{changes: make(chan struct{})}
	ts := newTestServer(Options{}, fb)
	defer ts.Close()
	res, err := http.Get(ts.URL + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	time.Sleep(400 * time.Millisecond)
	select {
	case fb.changes <- struct{}{}:
	case <-time.After(3 * time.Second):
		t.Fatal("the stream ended with the body timeout")
	}
	sc := bufio.NewScanner(res.Body)
	for n := 0; n < 2; {
		if !sc.Scan() {
			t.Fatalf("stream ended after %d frames: %v", n, sc.Err())
		}
		if sc.Text() == "event: update" {
			n++
		}
	}
}
