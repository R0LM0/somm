package api

import (
	"math"
	"os"
	"testing"
)

// TestParseMagnitude covers the abbreviated-magnitude parsing contract
// (measured-usage-shape spec, Requirement: Stats Output Parsing; design D-A):
// K/M/B suffix expansion, a leading "$" cost prefix, thousands separators,
// the "-"/"" zero convention, and a malformed-input error.
func TestParseMagnitude(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    float64
		wantErr bool
	}{
		{name: "megabyte suffix", in: "2.1M", want: 2_100_000},
		{name: "kilobyte suffix", in: "267.0K", want: 267_000},
		{name: "dollar cost prefix", in: "$0.7627", want: 0.7627},
		{name: "zero cost prefix", in: "$0.0000", want: 0},
		{name: "bare zero", in: "0", want: 0},
		{name: "dash placeholder", in: "-", want: 0},
		{name: "empty string", in: "", want: 0},
		{name: "thousands separator", in: "1,641", want: 1641},
		{name: "billion suffix", in: "1.2B", want: 1_200_000_000},
		{name: "malformed input", in: "N/A", wantErr: true},
		{name: "malformed suffix only", in: "M", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMagnitude(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseMagnitude(%q) = %v, nil; want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMagnitude(%q) unexpected error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("parseMagnitude(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

// readFixture loads a testdata capture of `opencode stats --models N --days N`.
// The real CLI is never invoked from tests: measured usage is specific to a
// host and a user, so every seam consumes injected fixtures (design Testing
// Strategy).
func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading fixture %q: %v", name, err)
	}
	return raw
}

// findUsage returns the parsed entry for ref, failing the test when absent.
func findUsage(t *testing.T, got []ModelUsage, ref string) ModelUsage {
	t.Helper()
	for _, u := range got {
		if u.Ref == ref {
			return u
		}
	}
	t.Fatalf("parsed usage for %q not found in %d entries", ref, len(got))
	return ModelUsage{}
}

// closeTo reports whether got is within tol of want. Shape values are
// per-request quotients of display-rounded totals, so exact float equality
// is the wrong assertion (design D-A, bounded approximation).
func closeTo(got, want, tol float64) bool {
	return math.Abs(got-want) <= tol
}

// TestParseStatsOutput covers the four scenarios of the Stats Output Parsing
// requirement (measured-usage-shape spec): a well-formed block reduces to a
// per-request shape; a malformed row drops only its own model; truncated
// stdout fails the whole parse; ANSI colouring and reordered label rows are
// both tolerated. The malformed/truncated split mirrors parseDiscoverOutput
// (internal/api/discover.go:91-128), this project's established contract.
func TestParseStatsOutput(t *testing.T) {
	t.Run("well-formed capture reduces to per-request shape", func(t *testing.T) {
		got, err := parseStatsOutput(readFixture(t, "gentle_ai_mock_stats.txt"))
		if err != nil {
			t.Fatalf("parseStatsOutput unexpected error: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("parsed %d models, want 3", len(got))
		}

		mimo := findUsage(t, got, "opencode-go/mimo-v2.5")
		if mimo.Messages != 896 {
			t.Errorf("Messages = %v, want 896", mimo.Messages)
		}
		if mimo.InputTokens != 2_100_000 {
			t.Errorf("InputTokens = %v, want 2100000", mimo.InputTokens)
		}
		if mimo.CacheRead != 142_300_000 {
			t.Errorf("CacheRead = %v, want 142300000", mimo.CacheRead)
		}
		if !closeTo(mimo.Cost, 0.7627, 1e-9) {
			t.Errorf("Cost = %v, want 0.7627", mimo.Cost)
		}

		// The measurement that motivates this change: the curated table
		// assumed input 830 / cached 71500 / output 295 for this model.
		shape := mimo.Shape()
		if !closeTo(shape.Input, 2344, 1) {
			t.Errorf("Shape.Input = %v, want ~2344", shape.Input)
		}
		if !closeTo(shape.Cached, 158817, 1) {
			t.Errorf("Shape.Cached = %v, want ~158817", shape.Cached)
		}
		if !closeTo(shape.Output, 298, 1) {
			t.Errorf("Shape.Output = %v, want ~298", shape.Output)
		}
	})

	t.Run("malformed row drops only its own model", func(t *testing.T) {
		got, err := parseStatsOutput(readFixture(t, "gentle_ai_mock_stats_malformed.txt"))
		if err != nil {
			t.Fatalf("parseStatsOutput unexpected error: %v", err)
		}
		for _, u := range got {
			if u.Ref == "opencode-go/mimo-v2.5" {
				t.Fatalf("model with an unparseable Messages cell was not dropped")
			}
		}
		if len(got) != 2 {
			t.Fatalf("parsed %d models, want 2 surviving entries", len(got))
		}
		findUsage(t, got, "openai/gpt-5.6-luna")
		findUsage(t, got, "kimi-for-coding/k3-256k")
	})

	t.Run("truncated stdout fails the whole parse", func(t *testing.T) {
		if _, err := parseStatsOutput(readFixture(t, "gentle_ai_mock_stats_truncated.txt")); err == nil {
			t.Fatal("parseStatsOutput(truncated) = nil error; want a whole-parse error")
		}
	})

	t.Run("ANSI colouring is stripped", func(t *testing.T) {
		got, err := parseStatsOutput(readFixture(t, "gentle_ai_mock_stats_ansi.txt"))
		if err != nil {
			t.Fatalf("parseStatsOutput unexpected error: %v", err)
		}
		mimo := findUsage(t, got, "opencode-go/mimo-v2.5")
		if mimo.Messages != 896 {
			t.Errorf("Messages = %v, want 896", mimo.Messages)
		}
		if mimo.CacheRead != 142_300_000 {
			t.Errorf("CacheRead = %v, want 142300000", mimo.CacheRead)
		}
	})

	t.Run("reordered label rows are tolerated", func(t *testing.T) {
		got, err := parseStatsOutput(readFixture(t, "gentle_ai_mock_stats_reordered.txt"))
		if err != nil {
			t.Fatalf("parseStatsOutput unexpected error: %v", err)
		}
		mimo := findUsage(t, got, "opencode-go/mimo-v2.5")
		if mimo.Messages != 896 {
			t.Errorf("Messages = %v, want 896", mimo.Messages)
		}
		if mimo.InputTokens != 2_100_000 {
			t.Errorf("InputTokens = %v, want 2100000", mimo.InputTokens)
		}
		if mimo.OutputTokens != 267_000 {
			t.Errorf("OutputTokens = %v, want 267000", mimo.OutputTokens)
		}
	})

	t.Run("input with no MODEL USAGE section yields no entries", func(t *testing.T) {
		got, err := parseStatsOutput([]byte("no recognizable section here\n"))
		if err != nil {
			t.Fatalf("parseStatsOutput unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("parsed %d models, want 0", len(got))
		}
	})
}

// TestUsageIndex_Shape covers the Cold-Start Fallback Chain requirement
// (measured-usage-shape spec): an exact measured reference wins; a model this
// host has never run borrows its provider's averaged shape; a provider with
// no measurement at all reports no shape rather than fabricating one.
func TestUsageIndex_Shape(t *testing.T) {
	idx := UsageIndex{
		"opencode-go/mimo-v2.5": {
			Ref: "opencode-go/mimo-v2.5", Messages: 896,
			InputTokens: 2_100_000, OutputTokens: 267_000, CacheRead: 142_300_000,
		},
		"opencode-go/kimi-k2.7-code": {
			Ref: "opencode-go/kimi-k2.7-code", Messages: 100,
			InputTokens: 100_000, OutputTokens: 20_000, CacheRead: 1_000_000,
		},
	}

	t.Run("exact measured reference", func(t *testing.T) {
		shape, src, ok := idx.Shape("opencode-go/mimo-v2.5")
		if !ok {
			t.Fatal("Shape(measured ref) ok = false, want true")
		}
		if src != ShapeMeasured {
			t.Errorf("source = %v, want ShapeMeasured", src)
		}
		if !closeTo(shape.Input, 2344, 1) {
			t.Errorf("Shape.Input = %v, want ~2344", shape.Input)
		}
	})

	t.Run("never-run model borrows its provider average", func(t *testing.T) {
		shape, src, ok := idx.Shape("opencode-go/brand-new-model")
		if !ok {
			t.Fatal("Shape(unmeasured ref on a measured provider) ok = false, want true")
		}
		if src != ShapeProviderAverage {
			t.Errorf("source = %v, want ShapeProviderAverage", src)
		}
		// Mean of the two measured per-request input shapes:
		// 2100000/896 = 2343.75 and 100000/100 = 1000 -> 1671.875
		if !closeTo(shape.Input, 1671.875, 0.01) {
			t.Errorf("Shape.Input = %v, want ~1671.875", shape.Input)
		}
	})

	t.Run("provider with no measurement reports no shape", func(t *testing.T) {
		if _, _, ok := idx.Shape("anthropic/some-model"); ok {
			t.Fatal("Shape(unmeasured provider) ok = true, want false")
		}
	})

	t.Run("reference without a provider prefix reports no shape", func(t *testing.T) {
		if _, _, ok := idx.Shape("bare-slug"); ok {
			t.Fatal("Shape(bare slug) ok = true, want false")
		}
	})

	t.Run("a zero-message entry is not usable", func(t *testing.T) {
		empty := UsageIndex{"p/m": {Ref: "p/m", Messages: 0, InputTokens: 5}}
		if _, _, ok := empty.Shape("p/m"); ok {
			t.Fatal("Shape(zero-message entry) ok = true, want false")
		}
	})
}

// TestUsageIndex_BurnPerRequest covers the per-request burn signal used to
// rank flat-rate models, which have no usable per-token price (tasks 1a.9 and
// 1a.10; the denominator class that consumes it lands in PR 3).
//
// NOTE: measured-usage-shape/spec.md carries no requirement for this signal.
// The behaviour is mandated by the task list and the design, not by a spec
// requirement, so the spec has a gap to close before archive — see the
// Phase 1a deviation note in tasks.md.
func TestUsageIndex_BurnPerRequest(t *testing.T) {
	idx := UsageIndex{
		"opencode-go/mimo-v2.5": {
			Ref: "opencode-go/mimo-v2.5", Messages: 896,
			InputTokens: 2_100_000, OutputTokens: 267_000, CacheRead: 142_300_000,
		},
	}

	t.Run("measured reference", func(t *testing.T) {
		got, ok := idx.BurnPerRequest("opencode-go/mimo-v2.5")
		if !ok {
			t.Fatal("BurnPerRequest(measured ref) ok = false, want true")
		}
		// (2100000 + 142300000 + 267000) / 896
		want := 144_667_000.0 / 896.0
		if !closeTo(got, want, 1e-6) {
			t.Errorf("BurnPerRequest = %v, want %v", got, want)
		}
	})

	t.Run("absent reference", func(t *testing.T) {
		if _, ok := idx.BurnPerRequest("opencode-go/never-seen"); ok {
			t.Fatal("BurnPerRequest(absent ref) ok = true, want false")
		}
	})
}
