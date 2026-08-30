// Package api — usage.go reads per-model measured consumption from the
// local `opencode stats` CLI (measured-usage-shape spec; design D-A..D-F).
// This file covers pure parsing and UsageIndex derivation only (PR 1a):
// zero I/O, no subprocess. The subprocess seam (UsageReader, TTL,
// single-flight) is added in PR 1b (design's slice 1 split).
package api

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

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

// newUsageIndex builds a UsageIndex from a UsageReader's raw result, keyed
// by each entry's own Ref (design's data flow: usage feeds
// plans.Table.WithMeasuredShapes through the executable ref key space).
func newUsageIndex(usage []ModelUsage) UsageIndex {
	ix := make(UsageIndex, len(usage))
	for _, u := range usage {
		ix[u.Ref] = u
	}
	return ix
}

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

// UsageReader reports per-model measured consumption from the local
// `opencode stats` CLI (design D-A..D-C). Mirrors ProviderDiscoverer
// (discover.go:36) exactly: every error is non-fatal, callers warn and
// continue with the cold-start fallback chain (measured-usage-shape spec,
// Requirement: Non-Fatal Failure Posture).
type UsageReader interface {
	Read(ctx context.Context) ([]ModelUsage, error)
}

// Usage-reader constants (design D-C). Values differ from execDiscoverer's
// (discover.go:171-189) because `opencode stats` is a much slower, much less
// volatile data source: it scans a multi-GB local SQLite activity database,
// and a 30-day aggregate window moves by well under 1% per request.
const (
	// statsTimeout bounds one `opencode stats` invocation. Generous versus
	// discoverTimeout (5s, discover.go:176) because the scan is heavier; it
	// runs concurrently with ListModels (design D-B), so it never serializes
	// with HTTP calls. exec.CommandContext still kills and reaps on deadline
	// (threat matrix: hang/no exit).
	statsTimeout = 60 * time.Second
	// statsSuccessTTL/statsFailureTTL bound the in-process cache (design
	// D-C). A 30-day aggregate moving by <0.2% per request makes a 5-minute
	// TTL (discoverSuccessTTL) pure waste; 6h costs nothing in staleness.
	// Failure TTL is unchanged from discovery's rationale (discover.go:188).
	statsSuccessTTL = 6 * time.Hour
	statsFailureTTL = 60 * time.Second
	// statsMaxStdout caps stdout read from the subprocess. The rendered
	// table is tens of KB even for a large catalog; 1 MiB is a tighter bound
	// than discovery's 8 MiB (discover.go:180) while keeping the same guard
	// shape (threat matrix: unbounded stdout).
	statsMaxStdout = 1 << 20 // 1 MiB
	// statsDisabledEnv is the rollback kill switch (design Migration/
	// Rollout): SOMM_USAGE=off restores curated-shape derivation and never
	// invokes the subprocess.
	statsDisabledEnv = "SOMM_USAGE"
)

// statsQueryModels is the fixed --models argument value for `opencode
// stats` (threat matrix: argument composition — no value is ever
// interpolated, including from env). It is a generous cap comfortably above
// any host's discovered catalog size, so every model this host has run in
// the window is included both for direct lookup and for the
// provider-average fallback (measured-usage-shape spec, Requirement:
// Cold-Start Fallback Chain). Unlike the window (below), the model cap
// bounds a cold-start provider average rather than expressing a preference
// about the user's own history, so it stays a fixed constant (design D-H).
const statsQueryModels = 200

// statsDefaultDays/statsWindowDaysEnv implement design D-H: the measurement
// window is user-configurable, defaulting to 30 days. No single window is
// correct for every user, so somm reads it from the environment rather than
// asserting one — hardcoding it would repeat the same class of error as the
// curated shape table this change exists to remove.
const (
	statsDefaultDays   = 30
	statsWindowDaysEnv = "SOMM_USAGE_DAYS"
)

// statsWindowDays resolves the configured measurement window in days
// (design D-H). An unset, zero, negative, or non-numeric value falls back
// to statsDefaultDays without failing the run — the window governs a
// host-local measurement preference, not something worth crashing over.
func statsWindowDays() int {
	raw := os.Getenv(statsWindowDaysEnv)
	if raw == "" {
		return statsDefaultDays
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return statsDefaultDays
	}
	return n
}

// buildStatsArgv returns the argv for the `opencode stats` invocation
// (threat matrix: argument composition). The model count is a fixed
// literal; only the day count is resolved from configuration, via
// statsWindowDays — never interpolated raw from a hostile environment
// value (statsWindowDays already validates and clamps it to an int).
func buildStatsArgv() []string {
	return []string{"stats", "--models", strconv.Itoa(statsQueryModels), "--days", strconv.Itoa(statsWindowDays())}
}

// runOpencodeStats is the real UsageReader runner: it resolves `opencode`
// via exec.LookPath only (never a shell, never a user-supplied path) and
// runs it with a fixed argv via exec.CommandContext, whose deadline kills
// and reaps the process. Mirrors runOpencodeDiscover exactly
// (discover.go:343-375; threat matrix: binary resolution, hang/no exit).
func runOpencodeStats(ctx context.Context) ([]byte, error) {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, fmt.Errorf("opencode binary not found on PATH: %w", err)
	}

	cmd := exec.CommandContext(ctx, path, buildStatsArgv()...)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("opencode stats: creating stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("opencode stats: starting process: %w", err)
	}

	// Read at most statsMaxStdout+1 bytes: reading one byte past the cap
	// lets the caller detect truncation (len > statsMaxStdout) without ever
	// buffering unbounded subprocess output (threat matrix), mirroring
	// runOpencodeDiscover's identical guard.
	stdout, readErr := io.ReadAll(io.LimitReader(stdoutPipe, statsMaxStdout+1))
	waitErr := cmd.Wait()

	if waitErr != nil {
		return nil, fmt.Errorf("opencode stats: process exited with error: %w (stderr: %s)", waitErr, truncateStderr(stderrBuf.Bytes(), discoverMaxStderr))
	}
	if readErr != nil {
		return nil, fmt.Errorf("opencode stats: reading stdout: %w", readErr)
	}
	return stdout, nil
}

// usageCall represents one in-flight `opencode stats` invocation shared by
// every concurrent Read caller within the same window (threat matrix:
// concurrent tool calls — at most one subprocess). Mirrors discoverCall
// (discover.go:200-207) exactly.
type usageCall struct {
	done  chan struct{}
	usage []ModelUsage
	err   error
}

// execUsageReader is the default UsageReader (design D-A..D-C): it shells
// out to the local `opencode` CLI. Results are cached in-process with a TTL
// and single-flighted, mirroring execDiscoverer (discover.go:209-283)
// exactly, with one addition: a refresh failure that follows a previously
// successful result does not discard that result. It keeps serving the
// last-known-good measurement, marked stale internally (measured-usage-shape
// spec, Requirement: Caching and Staleness).
type execUsageReader struct {
	// runner executes `opencode stats` (or an injected fake in tests) and
	// returns raw stdout bytes, mirroring execDiscoverer.runner.
	runner func(ctx context.Context) ([]byte, error)
	// timeout bounds one invocation; defaults to statsTimeout in
	// newExecUsageReader, overridable in tests.
	timeout time.Duration

	mu       sync.Mutex
	cachedAt time.Time
	// cached is the last-known-good result: it is only ever replaced by a
	// successful invoke, never cleared by a failed one once populated —
	// that is precisely what makes stale-serving possible.
	cached []ModelUsage
	// cachedErr is the outcome of the LAST invoke attempt (nil on success),
	// used to pick the TTL for the next check. It can be non-nil even while
	// cached still holds a prior success, which is the stale-serving state.
	cachedErr error
	// stale is true when cached holds a prior success but the most recent
	// refresh attempt failed — Read keeps returning cached with a nil error,
	// but stale records that it is not this request's live measurement.
	stale    bool
	inFlight *usageCall
}

// newExecUsageReader builds the default UsageReader, wired to the real
// opencode CLI via runOpencodeStats.
func newExecUsageReader() *execUsageReader {
	return &execUsageReader{
		runner:  runOpencodeStats,
		timeout: statsTimeout,
	}
}

// Read reports per-model measured consumption over the queried window.
// SOMM_USAGE=off is the rollback path: it short-circuits to a no-op without
// ever invoking the subprocess (design Migration/Rollout). Every failure —
// binary absent, non-zero exit, malformed/oversize output, timeout —
// collapses to one slog.Warn; the caller degrades via the cold-start
// fallback chain (measured-usage-shape spec, Requirement: Non-Fatal Failure
// Posture). A refresh failure that follows a prior success does not
// propagate as an error at all: it keeps returning the last-known-good
// result (Requirement: Caching and Staleness).
func (r *execUsageReader) Read(ctx context.Context) ([]ModelUsage, error) {
	if os.Getenv(statsDisabledEnv) == "off" {
		return nil, nil
	}

	r.mu.Lock()
	if !r.cachedAt.IsZero() {
		ttl := statsSuccessTTL
		if r.cachedErr != nil {
			ttl = statsFailureTTL
		}
		if time.Since(r.cachedAt) < ttl {
			usage, err, stale := r.cached, r.cachedErr, r.stale
			r.mu.Unlock()
			if stale {
				return usage, nil
			}
			return usage, err
		}
	}
	if call := r.inFlight; call != nil {
		r.mu.Unlock()
		<-call.done
		return call.usage, call.err
	}

	call := &usageCall{done: make(chan struct{})}
	r.inFlight = call
	r.mu.Unlock()

	usage, err := r.invoke(ctx)

	r.mu.Lock()
	if err != nil && len(r.cached) > 0 {
		// A refresh failed but a prior success is cached: keep serving it
		// rather than discarding a known-good measurement for a transient
		// failure. cachedErr still records the failure so the next check
		// uses the shorter failure TTL and retries sooner.
		r.stale = true
		r.cachedErr = err
		r.cachedAt = time.Now()
		result := r.cached
		r.inFlight = nil
		r.mu.Unlock()

		call.usage, call.err = result, nil
		close(call.done)
		return result, nil
	}
	r.cached, r.cachedErr, r.cachedAt = usage, err, time.Now()
	r.stale = false
	r.inFlight = nil
	r.mu.Unlock()

	call.usage, call.err = usage, err
	close(call.done)
	return usage, err
}

// invoke runs the subprocess (real or injected), applies the stdout size
// guard, and parses the result. Every error path warns and returns
// non-fatal (nil, error) — never a panic (design's Non-Fatal Failure
// Posture). Mirrors execDiscoverer.invoke (discover.go:285-313) exactly;
// this single implementation is also what satisfies the "absent binary
// warns once and falls through" posture (tasks.md 1b.14/1b.15) — there is
// no separate wiring step, since resolving `opencode` via runOpencodeStats
// and returning here is already the whole path.
func (r *execUsageReader) invoke(ctx context.Context) ([]ModelUsage, error) {
	timeout := r.timeout
	if timeout <= 0 {
		timeout = statsTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	raw, err := r.runner(runCtx)
	if err != nil {
		slog.Warn("opencode usage read failed, continuing without measured shape", "error", err)
		return nil, err
	}
	if len(raw) > statsMaxStdout {
		err := fmt.Errorf("opencode usage: stdout exceeded %d byte limit, treating as malformed", statsMaxStdout)
		slog.Warn("opencode usage read failed, continuing without measured shape", "error", err)
		return nil, err
	}

	usage, err := parseStatsOutput(raw)
	if err != nil {
		slog.Warn("opencode usage read failed, continuing without measured shape", "error", err)
		return nil, err
	}
	return usage, nil
}

// defaultUsageReader is the package-level execUsageReader singleton used by
// Client.usageReader() when Client.UsageReader is nil. Sharing one instance
// lets the in-process TTL cache and single-flight apply across every
// RecommendConfig call made by this process, mirroring defaultDiscoverer's
// rationale exactly (discover.go:377-382).
var defaultUsageReader UsageReader = newExecUsageReader()

// noopUsageReader reports zero measurements and never errors. It is the
// resolved default under `go test` (see Client.usageReader): mirrors
// noopDiscoverer's rationale exactly (discover.go:384-400) — the ~30
// existing bare Client{} literals across this package's test files must
// stay hermetic, never shelling out to this host's real opencode CLI or
// depending on its stats history.
type noopUsageReader struct{}

func (noopUsageReader) Read(ctx context.Context) ([]ModelUsage, error) {
	return nil, nil
}

// usageReader resolves the UsageReader for a RecommendConfig call: an
// explicitly-set Client.UsageReader always wins; otherwise it is the real
// default execUsageReader in production, or the safe noopUsageReader under
// `go test` (see noopUsageReader's doc comment). Mirrors
// Client.discoverer() exactly (discover.go:402-414).
func (c *Client) usageReader() UsageReader {
	if c.UsageReader != nil {
		return c.UsageReader
	}
	if testing.Testing() {
		return noopUsageReader{}
	}
	return defaultUsageReader
}
