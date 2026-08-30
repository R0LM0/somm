// Package api — usage.go reads per-model measured consumption from the
// local `opencode stats` CLI (measured-usage-shape spec; design D-A..D-F).
// This file covers pure parsing and UsageIndex derivation only (PR 1a):
// zero I/O, no subprocess. The subprocess seam (UsageReader, TTL,
// single-flight) is added in PR 1b (design's slice 1 split).
package api

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/R0LM0/somm/v2/internal/profile/plans"
)

// parseMagnitude parses one cell of the `opencode stats` output: an
// optional leading "$" (cost), optional thousands separators, an optional
// K/M/B magnitude suffix, or the "-"/"" zero convention (design D-A, Parse
// strategy). The result is only as precise as the source display: a
// suffixed value like "2.1M" is a bounded approximation
// (measured-usage-shape spec, Requirement: Stats Output Parsing).
func parseMagnitude(s string) (float64, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == "-" {
		return 0, nil
	}

	cleaned := strings.TrimPrefix(trimmed, "$")
	cleaned = strings.ReplaceAll(cleaned, ",", "")
	if cleaned == "" {
		return 0, nil
	}

	multiplier := 1.0
	switch cleaned[len(cleaned)-1] {
	case 'K', 'k':
		multiplier = 1e3
		cleaned = cleaned[:len(cleaned)-1]
	case 'M', 'm':
		multiplier = 1e6
		cleaned = cleaned[:len(cleaned)-1]
	case 'B', 'b':
		multiplier = 1e9
		cleaned = cleaned[:len(cleaned)-1]
	}

	if cleaned == "" {
		return 0, fmt.Errorf("parsing usage magnitude %q: missing numeric value", s)
	}

	v, err := strconv.ParseFloat(cleaned, 64)
	if err != nil {
		return 0, fmt.Errorf("parsing usage magnitude %q: %w", s, err)
	}
	return v * multiplier, nil
}

// ModelUsage is one model's measured consumption over the queried window, as
// reported by `opencode stats --models`. Ref is the executable
// "providerID/modelSlug" reference — the same identity EnrichedModel.ModelRef
// carries — so a measurement joins a catalog entry without slug collisions
// across providers.
type ModelUsage struct {
	Ref          string
	Messages     float64
	InputTokens  float64
	OutputTokens float64
	CacheRead    float64
	CacheWrite   float64
	Cost         float64
}

// Shape reduces a window total to the per-request token pattern
// plans.CostPerRequest consumes. A zero-message entry yields the zero Shape;
// callers gate on usability via UsageIndex.Shape rather than inspecting this
// directly.
func (u ModelUsage) Shape() plans.Shape {
	if u.Messages <= 0 {
		return plans.Shape{}
	}
	return plans.Shape{
		Input:  u.InputTokens / u.Messages,
		Cached: u.CacheRead / u.Messages,
		Output: u.OutputTokens / u.Messages,
	}
}

// ansiPattern matches the SGR escape sequences `opencode stats` emits when
// stdout is a terminal. Stripping them is unconditional: a piped capture has
// none, so the substitution is a no-op there.
var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// labelledCell splits a rendered row into its label and right-aligned value.
// Two or more spaces separate them, which no label or value contains.
var labelledCell = regexp.MustCompile(`^(.*?)\s{2,}(\S+)$`)

// statsSectionTitle is the heading that opens the per-model block. The real
// output also carries OVERVIEW, COST & TOKENS and TOOL USAGE sections, so the
// parser locates its own section rather than assuming a whole-document shape.
const statsSectionTitle = "MODEL USAGE"

// parseStatsOutput decodes the MODEL USAGE section of `opencode stats
// --models N --days N` into per-model measurements.
//
// The failure taxonomy deliberately mirrors parseDiscoverOutput
// (internal/api/discover.go:91-128), this project's established contract for
// subprocess stdout: a single unparseable cell drops only its own model,
// while stdout that ends inside the section — the table's closing border
// never arrives — fails the whole parse, because a partial table is
// indistinguishable from a complete one and would silently under-report
// usage. Input carrying no MODEL USAGE section at all yields no entries and
// no error: there is no envelope to validate against.
func parseStatsOutput(raw []byte) ([]ModelUsage, error) {
	scanner := bufio.NewScanner(bytes.NewReader(ansiPattern.ReplaceAll(raw, nil)))
	scanner.Buffer(make([]byte, 0, 64*1024), 8<<20) // 8 MiB guard, mirroring splitDiscoverBlocks

	models := make([]ModelUsage, 0)
	var current ModelUsage
	inSection, closed, dropped := false, false, false

	// flush commits the model under construction unless one of its cells
	// failed to parse (per-entry drop).
	flush := func() {
		if current.Ref != "" && !dropped {
			models = append(models, current)
		}
		current, dropped = ModelUsage{}, false
	}

	for scanner.Scan() {
		line := scanner.Text()

		if !inSection {
			if strings.Contains(line, statsSectionTitle) {
				inSection = true
			}
			continue
		}

		if strings.ContainsRune(line, '└') {
			flush()
			closed = true
			break
		}
		// Row separators between models carry no data.
		if strings.ContainsRune(line, '├') || strings.ContainsRune(line, '┌') {
			continue
		}

		content := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│"))
		if content == "" {
			continue
		}

		match := labelledCell.FindStringSubmatch(content)
		if match == nil {
			// No label/value pair: this opens a new model block.
			flush()
			current.Ref = content
			continue
		}

		value, err := parseMagnitude(match[2])
		if err != nil {
			dropped = true
			continue
		}
		switch strings.TrimSpace(match[1]) {
		case "Messages":
			current.Messages = value
		case "Input Tokens":
			current.InputTokens = value
		case "Output Tokens":
			current.OutputTokens = value
		case "Cache Read":
			current.CacheRead = value
		case "Cache Write":
			current.CacheWrite = value
		case "Cost":
			current.Cost = value
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading stats output: %w", err)
	}
	if inSection && !closed {
		return nil, fmt.Errorf("parsing stats output: truncated MODEL USAGE table (stdout cut off mid-section)")
	}
	return models, nil
}

// ShapeSource records where a resolved Shape came from, so a caller can label
// a derived quota honestly instead of presenting a borrowed shape as measured
// (measured-usage-shape spec, Requirement: Cold-Start Fallback Chain).
type ShapeSource int

const (
	// ShapeUnknown means no usable measurement was found.
	ShapeUnknown ShapeSource = iota
	// ShapeMeasured means this exact model reference was measured.
	ShapeMeasured
	// ShapeProviderAverage means the model was never run here and borrowed
	// the mean shape of its provider's measured models.
	ShapeProviderAverage
)

func (s ShapeSource) String() string {
	switch s {
	case ShapeMeasured:
		return "measured"
	case ShapeProviderAverage:
		return "provider-average"
	default:
		return "unknown"
	}
}

// UsageIndex is measured consumption keyed by executable model reference.
type UsageIndex map[string]ModelUsage

// Shape resolves the per-request token pattern for ref through the cold-start
// fallback chain: an exact measurement first, then the mean shape of that
// provider's other measured models, and finally no shape at all. It never
// fabricates one — a false ok would let a derived quota carry a confidence it
// has not earned, the precise failure the curated table exhibited.
//
// Averaging across a provider is justified by the observed error structure:
// the curated table's per-dimension error was uniform (output matched, input
// and cache ran 2-3x high), which is a property of how a given host works
// rather than of any one model.
func (ix UsageIndex) Shape(ref string) (plans.Shape, ShapeSource, bool) {
	if u, ok := ix[ref]; ok && u.Messages > 0 {
		return u.Shape(), ShapeMeasured, true
	}

	provider, _, found := strings.Cut(ref, "/")
	if !found || provider == "" {
		return plans.Shape{}, ShapeUnknown, false
	}

	var sum plans.Shape
	n := 0
	for key, u := range ix {
		keyProvider, _, ok := strings.Cut(key, "/")
		if !ok || keyProvider != provider || u.Messages <= 0 {
			continue
		}
		s := u.Shape()
		sum.Input += s.Input
		sum.Cached += s.Cached
		sum.Output += s.Output
		n++
	}
	if n == 0 {
		return plans.Shape{}, ShapeUnknown, false
	}

	count := float64(n)
	return plans.Shape{
		Input:  sum.Input / count,
		Cached: sum.Cached / count,
		Output: sum.Output / count,
	}, ShapeProviderAverage, true
}

// BurnPerRequest returns the measured tokens consumed per request for ref.
//
// This is the ranking denominator for a flat-rate subscription, where the
// per-token price is genuinely zero and cannot order candidates. Cached
// tokens are weighted equally with input tokens because no price exists to
// weight them differently — a deliberate simplification, recorded rather than
// hidden. Unlike Shape, this never falls back to a provider average: a burn
// figure is presented as this model's own measurement or not at all.
func (ix UsageIndex) BurnPerRequest(ref string) (float64, bool) {
	u, ok := ix[ref]
	if !ok || u.Messages <= 0 {
		return 0, false
	}
	return (u.InputTokens + u.CacheRead + u.OutputTokens) / u.Messages, true
}
