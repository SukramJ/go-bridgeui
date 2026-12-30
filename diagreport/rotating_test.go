// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"fmt"
	"strings"
	"testing"
)

// TestAddRotatingSecretKeepsTheNewest: values that replace each other are
// removed while they are among the newest; the rest is forgotten, so a bridge
// that gets a new token every few minutes does not grow. A value given to
// AddSecret stays.
func TestAddRotatingSecretKeepsTheNewest(t *testing.T) {
	r := NewRedactor("configured-password")
	token := func(i int) string { return fmt.Sprintf("session-%04d-value", i) }
	const n = 3 * RotatingSecrets
	r.AddRotatingSecret("configured-password")
	r.AddRotatingSecret(token(0))
	for i := 1; i < n; i++ {
		r.AddRotatingSecret(token(i))
		r.AddRotatingSecret(token(0)) // seen again: among the newest
	}
	hidden := func(s string) bool { return !strings.Contains(r.Text("got "+s+" here"), s) }
	for _, s := range []string{token(n - 1), token(n - RotatingSecrets + 1), token(0), "configured-password"} {
		if !hidden(s) {
			t.Errorf("%s is not removed", s)
		}
	}
	if s := token(n - RotatingSecrets); hidden(s) {
		t.Errorf("%s is still kept beyond the newest %d", s, RotatingSecrets)
	}
	r.AddRotatingSecret("", "ab")
	if got := r.Text("ab"); got != "ab" {
		t.Errorf("a trivial value is removed: %q", got)
	}
	var none *Redactor
	none.AddRotatingSecret(token(1))
}
