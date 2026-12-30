// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A write names a string, a number or a boolean; anything else, and no value
// at all, never reaches the bridge.
func TestWriteTakesPlainValuesOnly(t *testing.T) {
	for value, want := range map[string]string{
		`"cool"`: "cool", `""`: "", `3000`: "3000", `0.5`: "0.5", `0`: "0", `true`: "1", `false`: "0",
	} {
		fb := &fakeBackend{}
		rec := postWrite(New(Options{}, fb).Handler(), `{"device":"SN1","key":"x","value":`+value+`}`)
		if rec.Code != http.StatusOK || fb.lastKey != "x" || fb.lastVal != want {
			t.Errorf("value %s: status %d, backend got %q = %q", value, rec.Code, fb.lastKey, fb.lastVal)
		}
	}
	for _, body := range []string{
		`{"device":"SN1","key":"x"}`,
		`{"device":"SN1","key":"x","value":null}`,
		`{"device":"SN1","key":"x","value":{"a":[1]}}`,
		`{"device":"SN1","key":"x","value":{}}`,
		`{"device":"SN1","key":"x","value":[1]}`,
		`{"device":"SN1","key":"x","value":[]}`,
	} {
		fb := &fakeBackend{}
		rec := postWrite(New(Options{}, fb).Handler(), body)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "'value'") {
			t.Errorf("%s: status %d, body %s", body, rec.Code, rec.Body)
		}
		if fb.lastKey != "" {
			t.Errorf("%s: reached the backend as %q", body, fb.lastVal)
		}
	}
}

func postWrite(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/write", strings.NewReader(body))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The number of open event streams is bounded, and a stream that ends makes
// room for the next.
func TestEventStreamsAreBounded(t *testing.T) {
	released := make(chan struct{}, 200)
	ts := newTestServer(Options{}, &fakeBackend{changes: make(chan struct{}), onCancel: func() { released <- struct{}{} }})
	defer ts.Close()

	open := func() (status int, end func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req) //nolint:bodyclose // the returned func closes it
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, func() {
			cancel()
			_ = res.Body.Close()
		}
	}

	const limit = 64
	ends := make([]func(), 0, limit)
	defer func() {
		for _, end := range ends {
			end()
		}
	}()
	for i := range limit {
		status, end := open()
		ends = append(ends, end)
		if status != http.StatusOK {
			t.Fatalf("stream %d: status = %d, want 200", i+1, status)
		}
	}
	status, end := open()
	end()
	if status != http.StatusServiceUnavailable {
		t.Fatalf("stream %d: status = %d, want 503", limit+1, status)
	}

	ends[0]()
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("the closed stream was not released")
	}
	// The slot is free once the handler has returned, just after the release.
	for range 100 {
		status, end = open()
		if status == http.StatusOK {
			ends = append(ends, end)
			return
		}
		end()
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("no room for a new stream after one had ended")
}
