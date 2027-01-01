// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package bridgeui

import (
	"os/exec"
	"testing"
)

// The cases are in testdata/page_test.js.
func TestOpenPageOutlivesTheBridge(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("needs node")
	}
	if out, err := exec.CommandContext(t.Context(), node, "testdata/page_test.js").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
