// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

// outsideCode is md without its code blocks, code spans and JSON.
func outsideCode(md string) string {
	var b strings.Builder
	fence := false
	for line := range strings.SplitSeq(md, "\n") {
		if strings.HasPrefix(line, "```") {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		for i, part := range strings.Split(line, "`") {
			if i%2 == 0 {
				b.WriteString(part)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Text of a device or a cloud is in the issue text as code only, so it
// notifies nobody, links nowhere and is no HTML.
func TestIssueShowsForeignTextAsCode(t *testing.T) {
	const text = "@octocat <img src=x> [a](//b) #1 **b** `c` a\\|b \x1b[1m\u202e|\r\nnew"
	r := filledReport(text)
	r.Recording.Changes = append(r.Recording.Changes, Change{Key: "k"}, Change{Key: "k", To: "@octocat"})
	for _, md := range []string{r.Issue(), r.Markdown(Full)} {
		out := outsideCode(md)
		for _, s := range []string{"octocat", "<img", "](", "#1", "**b", "new"} {
			if strings.Contains(out, s) {
				t.Errorf("%q outside of code:\n%s", s, out)
			}
		}
		if !strings.Contains(md, "@octocat <img src=x> [a](//b) #1 **b** 'c'") {
			t.Error("the text is not readable any more")
		}
	}
	if strings.ContainsAny(r.Title()+r.Markdown(Full), "\x1b\r\u202e") {
		t.Errorf("control characters stay: title %q", r.Title())
	}
	// A cut never opens a code span.
	r.Diagnosis.Evidence = slices.Repeat([]string{strings.Repeat("@octocat ", 100)}, 100)
	if out := outsideCode(r.Issue()); strings.Contains(out, "octocat") {
		t.Errorf("cut text outside of code: …%s", out[max(0, len(out)-300):])
	}
}

// The title and the model in the issue link are the public variant's.
func TestIssueURLIsPublic(t *testing.T) {
	const id = "SN-4711-0815-42"
	r := filledReport(id)
	r.Identifiers = []Identifier{{Class: "serial", Value: id}}
	u, _ := r.IssueURL(Bridge{Repository: "SukramJ/go-testbridge"})
	if dec, _ := url.QueryUnescape(u); strings.Contains(dec, id) {
		t.Errorf("the issue URL keeps %s: %s", id, dec)
	}
}
