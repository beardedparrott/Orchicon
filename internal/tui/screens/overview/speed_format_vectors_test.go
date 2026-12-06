package overview

// speed_format_vectors_test.go — the Go half of the formatter parity check.
//
// WHY A VECTOR FILE RATHER THAN LITERALS IN BOTH TESTS. "The TUI and the GUI show the same numbers"
// (AC8) is a claim about two implementations in two languages. Two tests with two lists of literals
// can both pass while disagreeing, so both languages read the SAME file
// (testdata/speed_format_vectors.json) and assert the same expected strings. frontend's
// src/lib/speed-format.test.ts does the same over the same path.
//
// The vectors also pin the two rules that are easy to get subtly wrong: unset is an em dash and never
// `0 tok/s`, and rounding is half-up rather than the half-to-even that Go's %.0f does.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

// vecSummary mirrors the wire message's speed fields; the JSON uses camelCase, which is what the
// generated TS type uses too.
type vecSummary struct {
	Samples         int32    `json:"samples"`
	DurationSamples int32    `json:"durationSamples"`
	DecodeSamples   int32    `json:"decodeSamples"`
	PrefillSamples  int32    `json:"prefillSamples"`
	AvgDurationMs   *float64 `json:"avgDurationMs"`
	AvgDecodeTps    *float64 `json:"avgDecodeTps"`
	AvgPrefillTps   *float64 `json:"avgPrefillTps"`
}

type vec struct {
	Name    string      `json:"name"`
	Summary *vecSummary `json:"summary"`
	Want    string      `json:"want"`
	Thin    bool        `json:"thin"`
}

// build turns a raw vector into the message the formatter consumes (nil for the "no summary" vector).
func (v vec) build() *apiv1.SpeedSummary {
	if v.Summary == nil {
		return nil
	}
	s := v.Summary
	return &apiv1.SpeedSummary{
		Samples: s.Samples, DurationSamples: s.DurationSamples,
		DecodeSamples: s.DecodeSamples, PrefillSamples: s.PrefillSamples,
		AvgDurationMs: s.AvgDurationMs, AvgDecodeTps: s.AvgDecodeTps, AvgPrefillTps: s.AvgPrefillTps,
	}
}

func speedVectors(t *testing.T) []vec {
	t.Helper()
	b, err := os.ReadFile("testdata/speed_format_vectors.json")
	if err != nil {
		t.Fatalf("read speed format vectors: %v", err)
	}
	var vs []vec
	if err := json.Unmarshal(b, &vs); err != nil {
		t.Fatalf("parse speed format vectors: %v", err)
	}
	if len(vs) < 8 {
		t.Fatalf("only %d vectors — the parity file must cover full, partial, thin, unset and the "+
			"duration/rate boundaries", len(vs))
	}
	return vs
}

func TestFormatSpeedMatchesSharedVectors(t *testing.T) {
	for _, v := range speedVectors(t) {
		got := FormatSpeed(v.build())
		if got != v.Want {
			t.Errorf("%s:\n got %q\nwant %q", v.Name, got, v.Want)
		}
		if thin := IsThinSpeed(v.build()); thin != v.Thin {
			t.Errorf("%s: IsThinSpeed = %v, want %v", v.Name, thin, v.Thin)
		}
	}
}

// TestFormatSpeedSegmentsJoinIsFormatSpeed keeps the two entry points honest: a caller that renders
// segments and a caller that renders one line must produce the same text.
func TestFormatSpeedSegmentsJoinIsFormatSpeed(t *testing.T) {
	for _, v := range speedVectors(t) {
		if joined := strings.Join(FormatSpeedSegments(v.build()), " · "); joined != FormatSpeed(v.build()) {
			t.Errorf("%s: segments join %q != FormatSpeed %q", v.Name, joined, FormatSpeed(v.build()))
		}
	}
}

// TestFormatSpeedNeverPrintsZero is the rule the nullable columns exist for, asserted directly rather
// than only through the vectors: no state may render `0 tok/s`, and unset is an em dash.
func TestFormatSpeedNeverPrintsZero(t *testing.T) {
	cases := map[string]*apiv1.SpeedSummary{
		"nil":              nil,
		"all counts zero":  {},
		"zero decode rate": {Samples: 3, DecodeSamples: 1, AvgDecodeTps: f64p(0)},
		"zero duration":    {Samples: 3, DurationSamples: 1, AvgDurationMs: f64p(0)},
	}
	for name, s := range cases {
		got := FormatSpeed(s)
		if strings.Contains(got, "0 tok/s") {
			t.Errorf("%s: rendered %q, must never contain `0 tok/s`", name, got)
		}
	}
	if got := FormatSpeed(nil); got != "speed —" {
		t.Errorf("FormatSpeed(nil) = %q, want %q", got, "speed —")
	}
}

// TestFormatRateAndDurationBoundaries pins the boundaries the shared vectors describe, so a change to
// either formatter that moves a boundary fails here with a name rather than as a diff in a JSON file.
func TestFormatRateAndDurationBoundaries(t *testing.T) {
	rates := map[float64]string{
		0: "0", 0.4: "0", 0.6: "1", 41.5: "42", 42.5: "43", 999.6: "1000",
		1234: "1.2k", 1800: "1.8k", 12345: "12.3k", 99999: "100.0k",
	}
	for in, want := range rates {
		if got := FormatRate(in); got != want {
			t.Errorf("FormatRate(%v) = %q, want %q", in, got, want)
		}
	}
	durations := map[float64]string{
		0: "0ms", 124: "124ms", 850: "850ms", 1200: "1.2s", 6100: "6.1s",
		9999: "10.0s", 42000: "42s", 125000: "2m05s", 3600000: "60m00s",
	}
	for in, want := range durations {
		if got := FormatAvgDuration(in); got != want {
			t.Errorf("FormatAvgDuration(%v) = %q, want %q", in, got, want)
		}
	}
}

func f64p(v float64) *float64 { return &v }
