// Package api — usage_reader_test.go covers the subprocess-boundary seam
// added in PR 1b: execUsageReader's TTL, single-flight, timeout, and
// argument-composition hardening (design D-C, Threat Matrix). It mirrors
// discover_test.go's execDiscoverer coverage section by section; every test
// injects a fake `runner func(ctx) ([]byte, error)` and never spawns a real
// `opencode` process (design Testing Strategy: Unit(subprocess)).
package api

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestExecUsageReader_ArgvBuilder is the threat-matrix "argument composition"
// case (tasks.md 1b.2): buildStatsArgv must return fixed literal tokens, with
// no value ever interpolated from the environment.
func TestExecUsageReader_ArgvBuilder(t *testing.T) {
	t.Setenv("SOMM_USAGE", "some-hostile-value; rm -rf /")
	t.Setenv("PATH", "/usr/bin:$(rm -rf /)")

	got := buildStatsArgv()
	want := []string{"stats", "--models", "200", "--days", "30"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildStatsArgv() = %v, want %v", got, want)
	}
}

// TestStatsWindowDays covers design D-H: the measurement window is
// user-configurable via SOMM_USAGE_DAYS and defaults to 30. Invalid values
// (zero, negative, non-numeric) must fall back to the default without
// failing the run — the window governs a host-local measurement, not a
// value the CLI invocation may ever fail loud over (tasks.md 2a.0a).
func TestStatsWindowDays(t *testing.T) {
	tests := []struct {
		name string
		env  string
		set  bool
		want int
	}{
		{name: "unset env yields the default", set: false, want: statsDefaultDays},
		{name: "valid positive integer overrides the default", env: "7", set: true, want: 7},
		{name: "zero falls back to the default", env: "0", set: true, want: statsDefaultDays},
		{name: "negative falls back to the default", env: "-5", set: true, want: statsDefaultDays},
		{name: "non-numeric falls back to the default", env: "banana", set: true, want: statsDefaultDays},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.set {
				t.Setenv(statsWindowDaysEnv, tt.env)
			} else {
				t.Setenv(statsWindowDaysEnv, "")
				os.Unsetenv(statsWindowDaysEnv)
			}
			if got := statsWindowDays(); got != tt.want {
				t.Errorf("statsWindowDays() = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestRunOpencodeStats_RejectsNonLookPath is the threat-matrix "binary
// resolution / PATH hijack" case (tasks.md 1b.4): the runner must resolve
// `opencode` only via exec.LookPath against PATH, never a shell and never
// the current working directory. Pointing PATH at an empty directory proves
// this: if the runner used a shell or a cwd-relative search instead, it
// could still find a binary this test's PATH deliberately excludes.
func TestRunOpencodeStats_RejectsNonLookPath(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv("PATH", emptyDir)

	_, err := runOpencodeStats(context.Background())
	if err == nil {
		t.Fatal("runOpencodeStats() error = nil, want a PATH-resolution error when opencode is not on PATH")
	}
	if !strings.Contains(err.Error(), "not found on PATH") {
		t.Fatalf("runOpencodeStats() error = %q, want it to name PATH resolution explicitly", err.Error())
	}
}

// sampleStatsOutput is a single-model `opencode stats --models N --days N`
// capture, used by the concurrency/TTL tests below. It is a Go string
// constant rather than a testdata fixture read via readFixture so the
// single-flighted runner closure (invoked from a background goroutine in
// TestExecUsageReader_ConcurrentSingleFlight) never calls a *testing.T
// method off the main test goroutine.
const sampleStatsOutput = `┌────────────────────────────────────────────────────────┐
│                      MODEL USAGE                       │
├────────────────────────────────────────────────────────┤
│ opencode-go/mimo-v2.5                                  │
│  Messages                                          896 │
│  Input Tokens                                     2.1M │
│  Output Tokens                                  267.0K │
│  Cache Read                                     142.3M │
│  Cache Write                                         0 │
│  Cost                                          $0.7627 │
└────────────────────────────────────────────────────────┘
`

// errFakeUsage is a sentinel error for TTL/stale tests that need a
// deterministic non-nil failure without depending on runOpencodeStats.
var errFakeUsage = fmt.Errorf("fake usage failure")

// TestExecUsageReader_OversizeStdout is the threat-matrix "unbounded stdout"
// case (tasks.md 1b.6): output past the 1 MiB cap is treated as malformed —
// Read warns and returns (nil, error) non-fatally, never buffering or
// parsing the oversized payload.
func TestExecUsageReader_OversizeStdout(t *testing.T) {
	oversized := make([]byte, statsMaxStdout+1)
	for i := range oversized {
		oversized[i] = 'a'
	}

	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) { return oversized, nil }

	got, err := r.Read(context.Background())
	if err == nil {
		t.Fatal("Read() error = nil, want non-nil for oversize stdout")
	}
	if got != nil {
		t.Errorf("Read() = %v, want nil result alongside the error", got)
	}
}

// TestExecUsageReader_TimeoutBounded is the threat-matrix "hang/no exit"
// case (tasks.md 1b.7): a runner that never returns on its own must still
// bound Read's total wait to the configured timeout.
func TestExecUsageReader_TimeoutBounded(t *testing.T) {
	r := newExecUsageReader()
	r.timeout = 30 * time.Millisecond
	r.runner = func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}

	start := time.Now()
	got, err := r.Read(context.Background())
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("Read() error = nil, want non-nil for a hung runner")
	}
	if got != nil {
		t.Errorf("Read() = %v, want nil result alongside the error", got)
	}
	if elapsed > time.Second {
		t.Fatalf("Read() took %v, want bounded near the 30ms timeout (proves it does not wait forever)", elapsed)
	}
}

// TestExecUsageReader_StderrTruncated is the threat-matrix "stderr
// propagation" case (tasks.md 1b.8): stderr must never be logged/propagated
// in full — truncateStderr (reused from discover.go) bounds it.
func TestExecUsageReader_StderrTruncated(t *testing.T) {
	longStderr := strings.Repeat("x", discoverMaxStderr*4)
	truncated := truncateStderr([]byte(longStderr), discoverMaxStderr)

	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		return nil, fmt.Errorf("opencode stats: process exited with error: exit status 1 (stderr: %s)", truncated)
	}

	got, err := r.Read(context.Background())
	if err == nil {
		t.Fatal("Read() error = nil, want non-nil for a non-zero exit")
	}
	if got != nil {
		t.Errorf("Read() = %v, want nil result alongside the error", got)
	}
	if strings.Contains(err.Error(), longStderr) {
		t.Error("Read() error contains the full untruncated stderr, want it bounded")
	}
}

// TestExecUsageReader_ConcurrentSingleFlight is the threat-matrix
// "concurrent tool calls" case (tasks.md 1b.9; measured-usage-shape spec,
// Requirement: Caching and Staleness, Scenario "Concurrent callers share one
// invocation"): N callers racing Read() must share one subprocess
// invocation, never spawn N.
func TestExecUsageReader_ConcurrentSingleFlight(t *testing.T) {
	var calls int32
	release := make(chan struct{})

	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		<-release // hold the "subprocess" open until every caller has joined
		return []byte(sampleStatsOutput), nil
	}

	const n = 20
	var wg sync.WaitGroup
	results := make([][]ModelUsage, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = r.Read(context.Background())
		}(i)
	}

	// Give every goroutine a chance to reach the in-flight wait before
	// releasing the single shared "subprocess" call.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("runner invocation count = %d, want exactly 1 (single-flight)", got)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Errorf("Read() call %d error = %v, want nil", i, errs[i])
		}
		if len(results[i]) != 1 || results[i][0].Ref != "opencode-go/mimo-v2.5" {
			t.Errorf("Read() call %d = %+v, want the shared mimo-v2.5 result", i, results[i])
		}
	}
}

// TestExecUsageReader_TTL proves success is cached longer than failure
// (design D-C: success 6h, failure 60s) and that an expired entry
// re-invokes the runner. Mirrors TestExecDiscoverer_TTLCache exactly
// (tasks.md 1b.10; measured-usage-shape spec, Requirement: Caching and
// Staleness). cachedAt is rewound directly (white-box, same package)
// instead of sleeping out real hours.
func TestExecUsageReader_TTL(t *testing.T) {
	var calls int32
	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return []byte(sampleStatsOutput), nil
	}

	if _, err := r.Read(context.Background()); err != nil {
		t.Fatalf("Read() error = %v, want nil", err)
	}
	if _, err := r.Read(context.Background()); err != nil {
		t.Fatalf("Read() error = %v, want nil", err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("runner invocation count = %d, want 1 (second call within success TTL must hit the cache)", got)
	}

	r.mu.Lock()
	r.cachedAt = time.Now().Add(-statsSuccessTTL - time.Second)
	r.mu.Unlock()

	if _, err := r.Read(context.Background()); err != nil {
		t.Fatalf("Read() error = %v, want nil", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("runner invocation count = %d, want 2 (success TTL expired, must re-invoke)", got)
	}

	// Now exercise the shorter failure TTL on a fresh reader with no prior
	// success cached, so the stale-serving path (1b.11) does not interfere.
	failing := &execUsageReader{runner: func(ctx context.Context) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return nil, errFakeUsage
	}, timeout: statsTimeout}

	if _, err := failing.Read(context.Background()); err == nil {
		t.Fatal("Read() error = nil, want non-nil for the injected failure")
	}
	before := atomic.LoadInt32(&calls)
	if _, err := failing.Read(context.Background()); err == nil {
		t.Fatal("Read() error = nil, want non-nil (still within failure TTL)")
	}
	if got := atomic.LoadInt32(&calls); got != before {
		t.Fatalf("runner invocation count changed from %d to %d, want unchanged (cached failure within TTL)", before, got)
	}

	failing.mu.Lock()
	failing.cachedAt = time.Now().Add(-statsFailureTTL - time.Second)
	failing.mu.Unlock()

	if _, err := failing.Read(context.Background()); err == nil {
		t.Fatal("Read() error = nil, want non-nil for the injected failure")
	}
	if got := atomic.LoadInt32(&calls); got != before+1 {
		t.Fatalf("runner invocation count = %d, want %d (failure TTL expired, must re-invoke)", got, before+1)
	}
}

// TestExecUsageReader_StaleOnRefreshFailure covers the "failed refresh
// serves the last-known-good result, marked stale" scenario (tasks.md
// 1b.11; measured-usage-shape spec, Requirement: Caching and Staleness).
// Unlike a first-ever failure (proven by TestExecUsageReader_TTL), a refresh
// failure AFTER a prior success must not discard that success: Read keeps
// returning it, with no error, while the internal stale flag records that
// the returned data is no longer this request's live measurement.
func TestExecUsageReader_StaleOnRefreshFailure(t *testing.T) {
	var succeed atomic.Bool
	succeed.Store(true)

	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		if succeed.Load() {
			return []byte(sampleStatsOutput), nil
		}
		return nil, errFakeUsage
	}

	got, err := r.Read(context.Background())
	if err != nil {
		t.Fatalf("Read() error = %v, want nil for the initial successful read", err)
	}
	if len(got) != 1 {
		t.Fatalf("Read() = %d models, want 1", len(got))
	}
	r.mu.Lock()
	initiallyStale := r.stale
	r.mu.Unlock()
	if initiallyStale {
		t.Fatal("stale = true after a successful read, want false")
	}

	// Force the next call past the success TTL and make the refresh fail.
	r.mu.Lock()
	r.cachedAt = time.Now().Add(-statsSuccessTTL - time.Second)
	r.mu.Unlock()
	succeed.Store(false)

	got2, err2 := r.Read(context.Background())
	if err2 != nil {
		t.Fatalf("Read() error = %v, want nil (a failed refresh must keep serving the last-known-good result)", err2)
	}
	if len(got2) != 1 || got2[0].Ref != got[0].Ref {
		t.Fatalf("Read() = %+v, want the same last-known-good result %+v", got2, got)
	}
	r.mu.Lock()
	stale := r.stale
	r.mu.Unlock()
	if !stale {
		t.Fatal("stale = false after a failed refresh with a prior success cached, want true")
	}
}

// TestExecUsageReader_DisabledEnv proves SOMM_USAGE=off is the rollback
// path (tasks.md 1b.12): Read must never invoke the runner at all.
func TestExecUsageReader_DisabledEnv(t *testing.T) {
	t.Setenv("SOMM_USAGE", "off")

	var calls int32
	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		atomic.AddInt32(&calls, 1)
		return []byte(sampleStatsOutput), nil
	}

	got, err := r.Read(context.Background())
	if err != nil {
		t.Fatalf("Read() error = %v, want nil", err)
	}
	if got != nil {
		t.Errorf("Read() = %v, want nil (disabled)", got)
	}
	if calls != 0 {
		t.Fatalf("runner invocation count = %d, want 0 (SOMM_USAGE=off must never invoke the runner)", calls)
	}
}

// TestUsageReader_AbsentBinaryWarnsNotFails covers the Non-Fatal Failure
// Posture requirement (tasks.md 1b.14; measured-usage-shape spec): an
// absent `opencode` binary must warn exactly once (mirrors
// TestFileReferencePricer_WarnsOnceNotPerLookup's log-capture pattern,
// referenceprice_test.go:185-207) and never panic — every candidate falls
// through to the cold-start chain, proven here via an empty UsageIndex still
// resolving cleanly rather than crashing.
func TestUsageReader_AbsentBinaryWarnsNotFails(t *testing.T) {
	var buf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prevLogger)

	r := newExecUsageReader()
	r.runner = func(ctx context.Context) ([]byte, error) {
		return nil, fmt.Errorf(`opencode binary not found on PATH: exec: "opencode": executable file not found in $PATH`)
	}

	got, err := r.Read(context.Background())
	if err == nil {
		t.Fatal("Read() error = nil, want non-nil when opencode is absent")
	}
	if got != nil {
		t.Errorf("Read() = %v, want nil result alongside the error", got)
	}

	// Non-fatal: the cold-start chain still resolves cleanly from an empty index.
	idx := UsageIndex{}
	if _, _, ok := idx.Shape("opencode-go/some-model"); ok {
		t.Fatal("Shape() ok = true from an empty index, want false (cold-start chain, not a crash)")
	}

	if n := strings.Count(buf.String(), "opencode usage read failed"); n != 1 {
		t.Fatalf("warn count = %d, want exactly 1: log=%s", n, buf.String())
	}
}
