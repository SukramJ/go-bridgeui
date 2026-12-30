// SPDX-License-Identifier: MIT
// Copyright (C) 2026 The go-bridgeui Authors.

package diagreport

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// IssueMaxChars caps [Report.Issue], in bytes: below GitHub's limit for an
// issue body (65 536 characters, not verified here), with room for what the user writes around it.
const IssueMaxChars = 60000

// IssueURLMaxChars caps the URL [Report.IssueURL] builds, so that neither
// GitHub nor a browser refuses it for its length. It is a cautious value;
// their exact limits are not verified.
const IssueURLMaxChars = 7000

// The issue forms a bridge's repository carries, and the id of the field
// that takes a report.
const (
	IssueFormBug    = "bug_report.yml"
	IssueFormDevice = "device_support.yml"
	IssueField      = "report"
)

// The ids of the other form fields [Report.IssueURL] prefills: the
// bridge's version in both forms, the installation dropdown in the bug
// report, the model in the device-support form.
const (
	IssueFieldVersion      = "version"
	IssueFieldInstallation = "installation"
	IssueFieldModel        = "model"
)

// JSON renders the variant v of r, indented.
func (r *Report) JSON(v Variant) ([]byte, error) {
	src := r
	if v == Public {
		src = r.Public()
	}
	return json.MarshalIndent(src, "", "  ")
}

// IssueForm is the issue form a report belongs to: device support for the
// onboarding kinds, the bug report otherwise.
func (r *Report) IssueForm() string {
	if r.Kind == KindDevice || r.Kind == KindRecording {
		return IssueFormDevice
	}
	return IssueFormBug
}

// Title is the issue title for r: kind, code and model.
func (r *Report) Title() string {
	t := string(r.Kind) + ": " + string(r.Diagnosis.Code)
	if r.Model != "" {
		t += " (" + inline(r.Model) + ")"
	}
	return "[diag] " + t
}

// Issue is the issue text for r: the public variant's Markdown, then the
// public report as JSON in a collapsed block, together at most
// [IssueMaxChars]. When the JSON does not fit, the log, the messages and
// the recording's changes are cut first (the cut is named in
// "truncated"); when even that does not fit, the text says to attach the
// public report as a file.
func (r *Report) Issue() string {
	pub := r.Public()
	md := pub.markdown()
	if len(md) > IssueMaxChars-200 {
		// Whole lines: a cut inside a code span would open it.
		md = md[:strings.LastIndexByte(md[:IssueMaxChars-400], '\n')] + "\n\n*(Shortened: the report exceeds the issue size. Attach the public report file.)*\n"
		return md
	}
	const open, closing = "\n<details><summary>Diagnostic report (public, JSON)</summary>\n\n```json\n", "\n```\n</details>\n"
	budget := IssueMaxChars - len(md) - len(open) - len(closing)
	capSize(pub, budget)
	b, err := json.Marshal(pub)
	if err != nil || len(b) > budget {
		return md + "\n*(The full public report is too large for the issue text: attach the public report file.)*\n"
	}
	return md + open + string(b) + closing
}

// IssueURL is the URL of a new issue in to.Repository ("owner/name") on
// GitHub, with the form, the title, the version of the bridge that cut the
// report, its installation (through to.InstallOptions, bug report only),
// the model (device support only) and — when it fits within
// [IssueURLMaxChars] — the issue text prefilled. inline reports whether
// the text is in the URL; when not, the user pastes [Report.Issue] into
// the form's field.
func (r *Report) IssueURL(to Bridge) (u string, inline bool) {
	pub := r.Public() // the title and the model go into the issue as well
	base := "https://github.com/" + to.Repository + "/issues/new"
	form := r.IssueForm()
	q := url.Values{}
	q.Set("template", form)
	q.Set("title", pub.Title())
	if v := r.Bridge.Version; v != "" {
		if r.Bridge.Commit != "" {
			v += " (" + r.Bridge.Commit + ")"
		}
		q.Set(IssueFieldVersion, v)
	}
	switch form {
	case IssueFormBug:
		opts := to.InstallOptions
		if opts == nil {
			opts = DefaultInstallOptions
		}
		if o := opts[r.Bridge.Install]; o != "" {
			q.Set(IssueFieldInstallation, o)
		}
	case IssueFormDevice:
		if pub.Model != "" {
			q.Set(IssueFieldModel, pub.Model)
		}
	}
	short := base + "?" + q.Encode()
	q.Set(IssueField, pub.Issue())
	if full := base + "?" + q.Encode(); len(full) <= IssueURLMaxChars {
		return full, true
	}
	return short, false
}

// Markdown renders the variant v of r as Markdown: the head, the
// diagnosis, the steps, the findings, the device's work list or the
// recording, and the sections. Log and messages are in the JSON only.
func (r *Report) Markdown(v Variant) string {
	src := r
	if v == Public && r.Variant != Public {
		src = r.Public()
	}
	return src.markdown()
}

func (r *Report) markdown() string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format, a...) }
	w("## Diagnostic report: %s — `%s`\n\n", r.Kind, r.Diagnosis.Code)
	w("| | |\n| --- | --- |\n")
	br := r.Bridge
	ver := br.Version
	if br.Commit != "" {
		ver += " (" + br.Commit + ")"
	}
	w("| Bridge | %s %s |\n", cell(br.Name), cell(ver))
	if br.Build != "" || br.Install != "" {
		w("| Build | %s |\n", cell(strings.Trim(br.Build+" · "+br.Install, " ·")))
	}
	w("| Platform | %s %s/%s |\n", cell(br.GoVersion), cell(br.OS), cell(br.Arch))
	if r.Subject != "" || r.Model != "" {
		w("| Device | %s |\n", cell(strings.Trim(r.Model+" · "+r.Subject, " ·")))
	}
	if r.Trigger != "" {
		w("| Trigger | %s |\n", cell(r.Trigger))
	}
	w("| Outcome | %s after %s |\n", r.Outcome, r.End.Sub(r.Start).Round(time.Millisecond))
	w("| Report | `%s` · %s · %s |\n\n", SchemaID, r.ID, r.Variant)

	d := r.Diagnosis
	w("**Diagnosis:** `%s` (%s) — %s\n", d.Code, d.Responsibility, d.Summary)
	for i, g := range d.Steps {
		w("%d. %s\n", i+1, g.Text)
	}
	if len(d.Evidence) > 0 {
		w("\nEvidence:\n")
		for _, e := range d.Evidence {
			w("- %s\n", code(e))
		}
	}
	if r.Error != "" {
		w("\nError: %s\n", code(r.Error))
	}

	if len(r.Steps) > 0 {
		w("\n### Steps\n\n| # | Step | Result | ms | Error |\n| --- | --- | --- | --- | --- |\n")
		for i, s := range r.Steps {
			e := ""
			if s.Error != nil {
				e = strings.Trim(strings.Join([]string{s.Error.Class, s.Error.Status, s.Error.Code}, " "), " ") + ": " + s.Error.Message
				e = strings.TrimPrefix(e, ": ")
			}
			w("| %d | %s | %s | %d | %s |\n", i+1, cell(s.Name), s.Result, s.DurationMS, cell(e))
		}
	}
	if len(r.Findings) > 0 {
		w("\n### Findings\n\n| Check | Result | Detail |\n| --- | --- | --- |\n")
		for _, f := range r.Findings {
			w("| %s | %s | %s |\n", cell(f.Check), f.Result, cell(f.Detail))
		}
	}
	if r.Device != nil {
		r.deviceMarkdown(w)
	}
	if r.Recording != nil {
		r.recordingMarkdown(w)
	}
	for _, s := range r.Sections {
		w("\n### %s\n\n", code(s.Title))
		for _, a := range s.Attrs {
			w("- %s: %s\n", code(a.Key), code(a.Value))
		}
		if s.Text != "" {
			w("\n```\n%s\n```\n", strings.ReplaceAll(printable(s.Text, true), "```", "'''"))
		}
	}
	if len(r.Truncated) > 0 {
		w("\nShortened:")
		for _, t := range r.Truncated {
			w(" %s (−%d)", t.Part, t.Dropped)
		}
		w("\n")
	}
	if r.Compact {
		w("\nLog and messages are not kept for a successful operation.\n")
	}
	return b.String()
}

func (r *Report) deviceMarkdown(w func(string, ...any)) {
	d := r.Device
	w("\n### Device\n\n")
	for _, a := range d.Identity {
		w("- %s: %s\n", code(a.Key), code(a.Value))
	}
	w("- curated support for the model: %t\n", d.Known)
	w("\nCoverage:")
	for _, c := range Coverages() {
		w(" %s %d ·", c, d.Coverage[c])
	}
	w(" total %d\n", len(d.Capabilities))
	w("\n| Key | Type | Access | Unit | Range / values | Value | Coverage | Mapping / reason | HA |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for i := range d.Capabilities {
		c := &d.Capabilities[i]
		rv := c.Range
		if len(c.Values) > 0 {
			rv = strings.TrimPrefix(rv+" "+strings.Join(c.Values, ", "), " ")
		}
		ents := make([]string, 0, len(c.Entities))
		for _, e := range c.Entities {
			ents = append(ents, strings.TrimSuffix(e.Platform+"/"+e.Category, "/"))
		}
		w("| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", cell(c.Key), cell(c.Type), cell(c.Access), cell(c.Unit),
			cell(rv), cell(c.Value), c.Coverage, cell(strings.TrimPrefix(c.Mapping+" "+c.Reason, " ")), cell(strings.Join(ents, ", ")))
	}
}

func (r *Report) recordingMarkdown(w func(string, ...any)) {
	rc := r.Recording
	at := func(t time.Time) string {
		return "+" + strconv.FormatFloat(t.Sub(r.Start).Seconds(), 'f', 1, 64) + " s"
	}
	w("\n### Recording\n\n")
	w("Limit %s, interval %s, stopped: %s. %d changes, %d events, %d marks.\n",
		time.Duration(rc.LimitMS)*time.Millisecond, intervalText(rc.IntervalMS), cmpOr(code(rc.Stopped), "—"), len(rc.Changes), len(rc.Events), len(rc.Marks))
	type line struct {
		t    time.Time
		text string
	}
	var lines []line //nolint:prealloc // sized by three lists; CodeQL flags the sum
	for _, m := range rc.Marks {
		t := "**▶** " + code(m.Text)
		if m.Note != "" {
			t += " — " + code(m.Note)
		}
		lines = append(lines, line{m.At, t})
	}
	for _, c := range rc.Changes {
		lines = append(lines, line{c.At, code(c.Key) + ": " + cmpOr(code(c.From), "—") + " → " + cmpOr(code(c.To), "—")})
	}
	for _, e := range rc.Events {
		lines = append(lines, line{e.At, "event " + code(e.Key) + " " + code(e.Detail)})
	}
	sortLines := func(a, b line) int { return a.t.Compare(b.t) }
	slices.SortStableFunc(lines, sortLines)
	w("\n")
	for _, l := range lines {
		w("- %s %s\n", at(l.t), l.text)
	}
}

func intervalText(ms int64) string {
	if ms == 0 {
		return "push"
	}
	return (time.Duration(ms) * time.Millisecond).String()
}

// cell is s as code in a Markdown table cell. A backslash before a pipe would
// make the pipe end the cell, so a space goes between them.
func cell(s string) string {
	s = strings.ReplaceAll(code(s), `\|`, `\ |`)
	return strings.ReplaceAll(s, "|", `\|`)
}

// code is s as a Markdown code span, empty for an empty s: the text of a
// device or a cloud then notifies nobody, links nowhere and is no HTML.
func code(s string) string {
	if s = inline(s); s == "" {
		return ""
	}
	return "`" + s + "`"
}

// inline makes s one line without backticks and control characters.
func inline(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(printable(s, false), "`", "'"))
}

// printable is s with a space for every control character, except line feeds
// and tabs when lines is set, and without the characters that change the
// direction of the text around them.
func printable(s string, lines bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case lines && (r == '\n' || r == '\t'):
			return r
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			return ' '
		case unicode.Is(unicode.Bidi_Control, r):
			return -1
		}
		return r
	}, s)
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// capSize shortens r until its compact JSON is at most maxBytes: the
// middle of the log first, then of the messages, then of the recording's
// changes, events and baseline, last the end of the device's capabilities,
// each named in r.Truncated.
func capSize(r *Report, maxBytes int) {
	size := func() int {
		b, _ := json.Marshal(r)
		return len(b)
	}
	if maxBytes <= 0 || size() <= maxBytes {
		return
	}
	cut := func(part string, n int, drop func(lo, hi int)) bool {
		if n == 0 {
			return false
		}
		k := (n + 1) / 2
		lo := (n - k) / 2
		drop(lo, lo+k)
		r.addTruncation(part, k)
		return true
	}
	for size() > maxBytes {
		switch {
		case cut("log", len(r.Log), func(lo, hi int) { r.Log = append(r.Log[:lo:lo], r.Log[hi:]...) }):
		case cut("messages", len(r.Messages), func(lo, hi int) { r.Messages = append(r.Messages[:lo:lo], r.Messages[hi:]...) }):
		case r.Recording != nil && cut("recording.changes", len(r.Recording.Changes), func(lo, hi int) {
			r.Recording.Changes = append(r.Recording.Changes[:lo:lo], r.Recording.Changes[hi:]...)
		}):
		case r.Recording != nil && cut("recording.events", len(r.Recording.Events), func(lo, hi int) {
			r.Recording.Events = append(r.Recording.Events[:lo:lo], r.Recording.Events[hi:]...)
		}):
		case r.Recording != nil && cut("recording.baseline", len(r.Recording.Baseline), func(lo, hi int) {
			r.Recording.Baseline = append(r.Recording.Baseline[:lo:lo], r.Recording.Baseline[hi:]...)
		}):
		case r.Device != nil && cut("device.capabilities", len(r.Device.Capabilities), func(lo, hi int) {
			// The work list is sorted unknown, skipped, generic,
			// curated: cut from the curated end.
			n := len(r.Device.Capabilities)
			r.Device.Capabilities = r.Device.Capabilities[:n-(hi-lo)]
		}):
		default:
			return
		}
	}
}

// addTruncation adds n to part's count.
func (r *Report) addTruncation(part string, n int) {
	for i := range r.Truncated {
		if r.Truncated[i].Part == part {
			r.Truncated[i].Dropped += n
			return
		}
	}
	r.Truncated = append(r.Truncated, Truncation{Part: part, Dropped: n})
}
