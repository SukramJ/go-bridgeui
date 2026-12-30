// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Open removes what a write left behind and bounds the files it cannot read.
func TestOpenTidiesTheDirectory(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, age time.Duration) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write(".report-1234567", 0)
	write(".report-notes", 0) // not a name of the store's
	for i := range 5 {
		write(fmt.Sprintf("device-%016x.json", i), time.Duration(i)*time.Hour)
	}
	write("command-0000000000000000.json", 99*time.Hour)
	if _, err := Open(Options{Dir: dir, Keep: 2, Logger: slog.New(slog.DiscardHandler)}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{".report-notes", "command-0000000000000000.json", "device-0000000000000000.json", "device-0000000000000001.json"}
	if !slices.Equal(names, want) {
		t.Errorf("files %v, want %v", names, want)
	}
}
