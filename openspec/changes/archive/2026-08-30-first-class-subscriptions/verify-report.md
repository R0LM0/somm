```yaml
schema: gentle-ai.verify-result/v1
evidence_revision: sha256:ea969392ff2c2e091cba8c566b8a800c63d5730fc2ce4ec94470c275ddd84441
verdict: pass_with_warnings
blockers: 0
critical_findings: 0
requirements: 14/14
scenarios: 30/30
test_command: go test ./... -short -count=1
test_exit_code: 0
test_output_hash: sha256:e1d4cb5edaf56437fb5d872cf94c2d3c8c2a6585a668ccb0882a95be29e702e6
build_command: go build ./...
build_exit_code: 0
build_output_hash: sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
```

## Verification Report

**Change**: first-class-subscriptions
**Version**: 5 spec deltas (measured-usage-shape, multi-provider-catalog, plan-quota-currency,
setup-wizard, subscription-inventory)
**Mode**: Strict TDD
**Scope**: full final verification — all 7 PR slices (1a, 1b, 2a, 2b, 3, 4, 5), all 87 tasks,
all 14 requirements / 30 scenarios across the five spec deltas.

### Envelope Field Notes

- `evidence_revision` is the exact runtime-attempt token issued for this verification attempt
  (`sha256:ea969392...4441`), consistent with the convention established in the PR 1a verify
  report: no documented derivation formula for this field exists in report-format.md,
  sdd-phase-common.md, or the validator's `--help`; the validator's acceptance is syntactic.
- `test_output_hash` covers the full stdout+stderr of one execution of the envelope test
  command. Go test output embeds per-package durations, so the digest is specific to that
  execution and is not reproducible byte-for-byte across runs; the exit code is the stable
  signal.
- The envelope test command is `go test ./... -short -count=1` (exit 0). The non-short full
  suite `go test ./... -count=1` exits 1 on this host solely at the pre-existing,
  environment-dependent `internal/api.TestExecDiscoverer_RealCLI` integration test — fully
  distinguished with current evidence under "Issues Found / WARNING 1", not silently called
  PASS.

### Completeness

| Metric | Value |
|--------|-------|
| Tasks total | 87 |
| Tasks complete | 87 |
| Tasks incomplete | 0 |

Independently counted from `tasks.md`: 87 `- [x]`, 0 `- [ ]` (Phases 1a: 11, 1b: 17, 2a: 10,
2b: 9, 3: 16, 4: 16, 5: 8). Every task cites the spec requirement or design decision it
satisfies. Cross-checked against the cumulative Engram apply-progress topic
`sdd/first-class-subscriptions/apply-progress` (87/87, consistent).

### Build & Tests Execution

**Build**: Passed

```text
go build ./...
(no output, exit 0)
build_output_hash: sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
(empty-output digest)

go vet ./...
(no output, exit 0)
```

**Tests (envelope command)**: All passed

```text
go test ./... -short -count=1
ok  github.com/R0LM0/somm/v2/cmd/somm
ok  github.com/R0LM0/somm/v2/internal/api
ok  github.com/R0LM0/somm/v2/internal/guide
ok  github.com/R0LM0/somm/v2/internal/profile
ok  github.com/R0LM0/somm/v2/internal/profile/plans
exit 0
```

**Focused per-slice commands** (all exit 0, all subtests PASS, run with `-count=1`):

```text
go test ./internal/api/... -run 'TestParseMagnitude|TestParseStatsOutput|TestUsageIndex|TestExecUsageReader|TestUsageReader|TestStatsWindowDays|TestParseProvidersOutput|TestExecInventoryReader' -v
  -> 20 test functions PASS (PR 1a parsing/index, PR 1b subprocess seam, D-H window, PR 4 parsing/seam)
go test ./internal/profile/plans/... -v
  -> 10 test functions PASS (PR 2a: reduced schema, WithMeasuredShapes, byte-identical arithmetic goldens)
go test ./internal/api/ -run 'TestCollectCandidates|TestScoredModel_DenomClass|TestDenominatorOf|TestCrossClass|TestBuildReason|TestLoadPlansTableForRoles|TestRecommendConfig|TestDiscoveredProviderStatuses|TestResolveQuotaDenominators|TestApplyMeasuredUsage|TestQuotaRanking' -v
  -> 41 test functions PASS (PR 2b wiring + PR 3 classes/gate/reasons)
go test ./cmd/somm/... -run 'TestSetup|TestSaveEnvFile|TestTierCurrency|TestListModelsSchema|TestBuildModelSummary' -v
  -> 9 test functions PASS (PR 4 wizard + PR 5 schema/summary)
go test ./internal/profile/ -run 'TestTierCurrency|TestResolveWithTier' -v
  -> 7 test functions PASS (PR 5 tier resolution)
```

**Non-short full suite** (distinguished, not part of the envelope command):

```text
go test ./... -count=1
FAIL github.com/R0LM0/somm/v2/internal/api  (exit 1)
--- FAIL: TestExecDiscoverer_RealCLI (5.36s)
    discover_test.go:566: Discover() error = opencode discovery: process exited with error:
    exit status 1 (stderr: ), want nil against a real opencode install
(all other 4 packages ok)
full-suite output hash: sha256:a572c165382e41e21c48a526a43c91a7f0494ecc0151e10f5ae78830db23a9f0
```

Current evidence distinguishing this failure (WARNING 1 below): the identical test run in
isolation — `go test ./internal/api/ -run 'TestExecDiscoverer_RealCLI' -v -count=1` — PASSES
(4.74s, exit 0) against the same host CLI; `opencode models --verbose` invoked directly exits 0
with 75,437 bytes of output; `git diff HEAD -- internal/api/discover.go internal/api/discover_test.go`
is empty (this change never touched the discovery seam); the test skips under `-short` by design
(design Testing Strategy: Integration row). Root cause: the pre-existing `discoverTimeout = 5s`
(`discover.go`) is marginal for this host — the CLI takes ~4.7s unloaded and exceeds 5s under
full-suite parallel load; on Windows, `exec.CommandContext`'s timeout kill surfaces as
"exit status 1". Environment-dependent timing flake, pre-existing, unrelated to this change's
code. Design D-C already recorded that 5s "is likely too tight" for the stats query and chose
60s there; the discovery constant was out of scope for this change.

**Coverage**: Not available — no coverage tooling configured in this repo (consistent with all
prior verify passes for this project).

### Spec Compliance Matrix

| Requirement | Scenario | Test | Result |
|-------------|----------|------|--------|
| measured-usage-shape: Stats Output Parsing | A well-formed row is parsed and reduced to per-request shape | `TestParseStatsOutput/well-formed_capture_reduces_to_per-request_shape`, `TestParseMagnitude` | COMPLIANT |
| measured-usage-shape: Stats Output Parsing | An unparseable row is dropped, not fatal | `TestParseStatsOutput/malformed_row_drops_only_its_own_model` | COMPLIANT |
| measured-usage-shape: Stats Output Parsing | Truncated stdout fails the whole parse | `TestParseStatsOutput/truncated_stdout_fails_the_whole_parse` | COMPLIANT |
| measured-usage-shape: Stats Output Parsing | Oversized stdout is rejected before parsing | `TestExecUsageReader_OversizeStdout` (subprocess-read boundary; `io.LimitReader(statsMaxStdout+1)`, usage.go:415) | COMPLIANT |
| measured-usage-shape: Non-Fatal Failure Posture | `opencode` absent yields a warning, not a failure | `TestUsageReader_AbsentBinaryWarnsNotFails` | COMPLIANT |
| measured-usage-shape: Caching and Staleness | Concurrent callers share one invocation | `TestExecUsageReader_ConcurrentSingleFlight` | COMPLIANT |
| measured-usage-shape: Caching and Staleness | A failed refresh serves the last-known-good result, marked stale | `TestExecUsageReader_StaleOnRefreshFailure` (`stale` flag, usage.go:462-465) | COMPLIANT |
| measured-usage-shape: Cold-Start Fallback Chain | Never-run model uses a provider-averaged shape | `TestUsageIndex_Shape/never-run_model_borrows_its_provider_average` + `TestBuildReason_ProviderAverageFreshnessLabelledEstimate` (estimate labelling) | COMPLIANT |
| measured-usage-shape: Cold-Start Fallback Chain | Provider with zero measured models falls to the price bridge | `TestUsageIndex_Shape/provider_with_no_measurement_reports_no_shape` + `TestResolveQuotaDenominators_UntabulatedFallback` (`hasQuota=false`, no third mechanism) | COMPLIANT |
| multi-provider-catalog: Zero-Price Exclusion (MODIFIED) | A flat-rate model with measured usage is rankable, not excluded | `TestCollectCandidates_ZeroPriceAdmittedWhenPricingPresent` + `TestRecommendConfig_ZeroPriceModelWithSignalCanWin` | COMPLIANT |
| multi-provider-catalog: Zero-Price Exclusion (MODIFIED) | Its winning reason states "quota not published," not a fabricated count | `TestBuildReason_QuotaFallbackOmitsCuratedDate` (asserts literal "cuota no publicada", no projected count) | COMPLIANT |
| multi-provider-catalog: Zero-Price Exclusion (MODIFIED) | A flat-rate model with no signal at all is still excluded, distinguishably | `TestCollectCandidates_ExcludedWithNoSignalAtAll` + `TestDiscoveredProviderStatuses_NoSignalReasonDistinguishableFromOthers` | COMPLIANT |
| plan-quota-currency: Embedded Quota Table (MODIFIED) | Table resolves a known plan's ceiling | `TestParseTable_ReducedSchema` + `TestReferenceDataFixture` (multiplier defaults to 1 when absent) | COMPLIANT |
| plan-quota-currency: Embedded Quota Table (MODIFIED) | Table omits a plan with no published ceiling | `Requests`/`CostPerRequest` return `ok=false` for untabulated refs (plans.go:202-206, 229-233) + `TestCollectCandidates_QuotaUntabulatedFallbackUsesPriceOverPMinBridge` — never a zero/default ceiling | COMPLIANT |
| plan-quota-currency: Embedded Quota Table (MODIFIED) | Multiplier scales window budget — unchanged arithmetic | `TestRequests_ByteIdenticalArithmetic` + `TestCostPerRequest_ByteIdenticalArithmetic` + `TestWithMeasuredShapes_MultiplierKeyedByBareOCID` | COMPLIANT |
| plan-quota-currency: Quota Not Published State (ADDED) | A plan with no ceiling reports "quota not published" | `TestBuildReason_QuotaFallbackOmitsCuratedDate` (recommend.go:1381-1385 emits the state, never a projected count, never a substitute ceiling) | COMPLIANT |
| plan-quota-currency: No Cross-Window/Cross-Plan Conversion (ADDED) | A 5h ceiling is never extrapolated to a weekly figure | `TestRequests_AllWindows` (pre-existing, exact fixed-divisor invariants); no code path computes `$12 * (7*24/5)` — `windowDivisor` (plans.go:99-107) divides the published monthly ceiling by exact constants 5/2/1 reproducing the published $12/5h and $30/week values directly | COMPLIANT |
| plan-quota-currency: No Cross-Window/Cross-Plan Conversion (ADDED) | Two different plans' candidates are never compared on one quota score | `TestCrossClassWinner_QualityOnlyTiebreak`; `crossClassRank` (recommend.go:595-640) ranks within class, then compares class winners on quality only — no cross-plan quota number exists anywhere | COMPLIANT |
| setup-wizard: Tier Capture (MODIFIED) | Discovery replaces the blocking question | `TestSetup_TierScreenReplacedByDiscovery` | COMPLIANT |
| setup-wizard: Tier Capture (MODIFIED) | Discovery re-runs on every setup call, without `--force` | `TestSetup_DiscoveryRerunsWithoutForce` | COMPLIANT |
| setup-wizard: Tier Capture (MODIFIED) | Discovery unavailable falls back to the legacy prompt, once-only | `TestSetup_DiscoveryUnavailableFallsBackToLegacyPrompt` | COMPLIANT |
| setup-wizard: Persistence (MODIFIED) | Save writes keys and config | `TestSaveEnvFile` + `TestSaveEnvFile_RoundTripsAllThreeKeys` | COMPLIANT |
| setup-wizard: Persistence (MODIFIED) | Save writes the discovered subscription set, not a single scalar | `TestSaveEnvFile_PersistsDiscoveredSetNotScalar` (`SOMM_OC_TIER=opencode-go,openai,kimi-for-coding,github-copilot`) | COMPLIANT |
| setup-wizard: Persistence (MODIFIED) | Multi-value tier resolves without a fatal error | `TestTierCurrency_MultiValueNoFatalError` | COMPLIANT |
| subscription-inventory: Providers List Parsing | Four credentials are parsed into four entries | `TestParseProvidersOutput` (footer "4 credentials" ignored, not counted malformed) | COMPLIANT |
| subscription-inventory: Providers List Parsing | A malformed credential line is dropped, not fatal | `TestParseProvidersOutput_MalformedLineDropped` | COMPLIANT |
| subscription-inventory: Open Subscription Domain | A discovered identifier outside go/zen/both is accepted | `TestListModelsSchema_AcceptsDiscoveredIdentifier` (enum removed; `type: string` + `default: "both"`, main.go:328-344) | COMPLIANT |
| subscription-inventory: Open Subscription Domain | `bySubscription` reports counts for discovered identifiers | `TestBuildModelSummary_BySubscriptionSupersetKeys` (go/zen/both always present plus per-provider keys, main.go:406-420) | COMPLIANT |
| subscription-inventory: Non-Fatal Failure Posture | Providers list unavailable falls back to legacy scalar behavior | `TestExecInventoryReader_UnavailableReturnsFallbackSignal` + `TestExecInventoryReader_ZeroCredentialsReturnsFallbackSignal` + `TestTierCurrency_UnavailableInventoryFallsBackToScalarGate` | COMPLIANT |
| subscription-inventory: Caching | Repeated calls within the freshness window reuse the cached inventory | `TestExecInventoryReader_Caching` + `TestExecInventoryReader_ConcurrentSingleFlight` | COMPLIANT |

**Compliance summary**: 30/30 scenarios compliant, 14/14 requirements compliant. Every scenario
has a covering test that passed at runtime in this verification session.

### Correctness (Static Evidence)

| Requirement | Status | Notes |
|------------|--------|-------|
| Stats Output Parsing | Implemented | `parseMagnitude` (usage.go:33) + `parseStatsOutput` (usage.go:124): label-keyed rows, ANSI stripped, per-row drop, truncation = unclosed MODEL USAGE section |
| Non-Fatal Failure Posture (usage) | Implemented | `execUsageReader.invoke` (usage.go:554) collapses absent-binary/non-zero-exit/oversize/malformed to one warn + non-fatal error |
| Caching and Staleness (usage) | Implemented | TTL 6h/60s, single-flight via `inFlight`, stale-serving flag (usage.go:317-545) |
| Cold-Start Fallback Chain | Implemented | `UsageIndex.Shape` exact -> provider-average -> absent (usage.go:253); provider-average labelled `ShapeProviderAverage`; zero-message entries unusable |
| Zero-Price Exclusion (MODIFIED) | Implemented | Gate narrowed to `Pricing == nil`, plus no-signal exclusion (recommend.go:1012-1023); `noSignalReason` distinguishable from retired `flatRateReason` and no-pricing reason |
| Embedded Quota Table (MODIFIED) | Implemented | `opencode-zen-go.yaml` reduced to plan/tier_usd/cache_read_ratio/multipliers (42 lines, zero per-model shapes); `Models` derived-only (`yaml:"-"`); `WithMeasuredShapes` returns new Table (plans.go:173-192) |
| Quota Not Published State | Implemented | buildReason branch recommend.go:1381-1385; ranking still possible via burn/price bridges without presenting a projection |
| No Cross-Window/Cross-Plan Conversion | Implemented | Single `*plans.Table` per `RecommendConfig` call shared by all roles; cross-class comparison on quality only; fixed divisors, no multiplicative extrapolation path |
| Tier Capture (MODIFIED) | Implemented | `discoverSubscriptionsFn` injected into wizard model (setup.go:123); discovery success skips scrTier and persists every run; failure keeps once-only legacy prompt |
| Persistence (MODIFIED) | Implemented | `joinSubscriptionIDs` (setup.go:159) feeds existing `saveEnvFile` path |
| Providers List Parsing | Implemented | `parseProvidersOutput` (inventory.go:39) + `providerIDFromDisplayName` (inventory.go:64); footer recognized, per-line drop |
| Open Subscription Domain | Implemented | enum removed from `listModelsSchema`; `bySubscription` superset; `EnrichedModel.Subscription` stays string; `TierCurrency` accepts comma-separated discovered identifiers (resolve.go:39-64) |
| Non-Fatal Failure Posture (inventory) | Implemented | `execInventoryReader.warnFailure` (inventory.go:185); `SOMM_INVENTORY=off` kill switch (inventory.go:88); empty result -> legacy fallback signal |
| Caching (inventory) | Implemented | 5m success / 60s failure TTL, single-flight (inventory.go:108-156) |

### Coherence (Design)

| Decision | Followed? | Notes |
|----------|-----------|-------|
| D-A — parse human table, never opencode.db | Yes | No SQLite import anywhere; parser consumes the boxed text format only |
| D-B — in-process TTL, no on-disk snapshot; usage read concurrent with ListModels | Yes | `recommend.go:382-386` starts `usageReader().Read` in a goroutine alongside the existing WaitGroup pattern; `TestRecommendConfig_UsageReadRunsConcurrentWithListModels` proves it |
| D-C — own constants (60s/6h/60s/1MiB/SOMM_USAGE) | Yes | usage.go:317-334 match the design table exactly |
| D-D — measurement replaces inputs, not arithmetic; executable-ref key space | Yes | `CostPerRequest`/`Requests` byte-identical (golden regression tests); `usageKey` wraps `executableModelRef` (recommend.go:507-509); `multiplierFor` ref-then-bare-ocID lookup resolves the PR 2a/2b key-space gap |
| D-E — gate split, denominator classes, cross-class quality-only winner | Yes | recommend.go:1012-1023 (gate), 321-364 (classes), 595-640 (crossClassRank, precedence flatRate > quotaTabulated > pricedBridge), 872-885 (denominatorOf burn bridge under both currencies) |
| D-F — cold start averages inside UsageIndex; freshness cites measurement window | Yes | usage.go:253-293; buildReason freshness branches on `MeasuredShapeSource` (recommend.go:1372-1379), `CuratedAt` cited only for the ceiling/multiplier inputs |
| D-G — MCP contract relaxed, never replaced | Yes | enum removed, type/default kept, description documents values; bySubscription superset keeps go/zen/both always present; `SOMM_OC_TIER` comma-separated with legacy single values still valid |
| D-H — measurement window user-configurable, default 30 | Yes | `statsWindowDays()` reads `SOMM_USAGE_DAYS`, invalid/zero/negative fall back to 30 (usage.go:357-381); model cap stays a fixed constant (200) |
| Threat matrix (subprocess boundary) | Yes | LookPath-only resolution, fixed argv literals (no interpolation; only the day count is env-resolved), LimitReader bound, CommandContext timeout kill, stderr truncation reuse, single-flight — each with a dedicated passing test |
| Failure posture non-fatal (proposal D4) | Yes | Both readers warn-once-and-continue; nil UsageIndex degrades every candidate to the cold-start chain without panics |

### Strict TDD Compliance

| Check | Result | Details |
|-------|--------|---------|
| TDD Evidence reported | Yes (mixed format) | apply-progress carries the formal TDD Cycle Evidence table for Phase 5 (5.1-5.8); Phases 1a-4 carry explicit [RED]/[GREEN] pairing per task in tasks.md (all checked) plus per-phase deviation notes. Equivalent substance, two formats — see SUGGESTION 1 |
| All tasks have tests | Yes | 87/87 tasks either name a specific test function or are verification/suite tasks (1a.11, 1b.17, 2a.8, 2b.7-2b.8, 3.16, 4.8, 4.16, 5.8) whose commands were re-executed here green |
| RED confirmed (tests exist) | Yes | Every test function named in tasks.md exists in the tree and was enumerated in this session's `-v` runs |
| GREEN confirmed (tests pass) | Yes | All listed tests pass on independent re-execution (focused runs above + `-short` full suite exit 0) |
| Triangulation adequate | Yes | Table-driven tests with 2-11 distinct subtests per behavior asserting different expected values (e.g. TestParseMagnitude 11 cases, TestStatsWindowDays 5 cases, TestUsageIndex_Shape 5 cases) |
| Safety net for modified files | Yes | Pre-existing suites (`TestRequests_AllWindows`, `TestRecommendConfig_GoldenParity`, legacy setup/profile tests) remain green; byte-identical-arithmetic goldens explicitly guard the protected formulas |

**TDD Compliance**: 6/6 checks passed.

### Test Layer Distribution

| Layer | Tests | Files | Tools |
|-------|-------|-------|-------|
| Unit | ~95 test functions (incl. table-driven subtests) | usage_test.go, usage_reader_test.go, inventory_test.go, plans_test.go, recommend_test.go, recommend_surface_test.go, resolve_test.go, main_test.go, setup_test.go | Go testing stdlib only; subprocess seam exercised via injected `runner func(ctx) ([]byte, error)` — the real CLI is never invoked from a unit test (design constraint) |
| Integration | 1 pre-existing (TestExecDiscoverer_RealCLI) | discover_test.go | real `opencode` CLI; skips under `-short`; environment-dependent on this host (WARNING 1); not part of this change's scope |
| E2E | 0 | 0 | not installed |
| **Total** | **~95 + 1 integration** | **9 test files** | |

Hermeticity: `noopUsageReader`/`noopInventoryReader` resolve under `testing.Testing()`
(usage.go:605-609, inventory.go:228-233), mirroring `noopDiscoverer` — the `-short` full suite
passing with no host-CLI dependence confirms it.

### Changed File Coverage

Coverage analysis skipped — no coverage tool configured in this repo.

### Assertion Quality

Scanned all test files created/modified by this change for the strict-TDD banned patterns:
tautologies, orphan empty checks without a companion non-empty test, type-only assertions used
alone, ghost loops over possibly-empty collections, smoke-test-only assertions,
implementation-detail coupling, mock-heavy ratios. No violations found. The single-flight tests
use channels + atomic counters (real concurrency, exact call-count assertions); the malformed-
input tests pair drop assertions with explicit count assertions; golden tests compare exact
computed values, not presence.

**Assertion quality**: All assertions verify real behavior.

### Quality Metrics

**Linter**: Not available beyond `go vet`
**go vet**: No errors (`go vet ./...`, exit 0)
**Type checker**: N/A (Go compiler via `go build ./...`, exit 0)

### Proposal Success Criteria

| Criterion | Met? | Evidence |
|---|---|---|
| Quota derivation uses measured shape, not curated | Yes | `loadPlansTableForRoles` + `WithMeasuredShapes`; curated per-model shape no longer exists in the schema |
| `openai/gpt-5.6-luna` and `kimi-for-coding/*` ranked, not dropped | Yes | zero-price gate removed; flatRate class + burn bridge; `TestRecommendConfig_ZeroPriceModelWithSignalCanWin` |
| No-ceiling plans report "quota not published", never a projected count | Yes | buildReason branch + test |
| `opencode-zen-go.yaml` carries no per-model token shapes | Yes | file is 42 lines, plan-level fields only |
| `opencode` absent/failing yields warning + complete recommendation | Yes | warn-once posture in both readers; noop test hermeticity |
| No cross-window/cross-plan quota conversion anywhere | Yes | single table per call; quality-only cross-class comparison; fixed divisors |
| Each shipped slice under 400 changed lines | Partially | PRs 1b-5 individually fit or were accepted; the merged 2b+3 work unit landed 911 authored lines vs its 800-line work-unit budget (WARNING 2) — recorded in tasks.md by the apply phase itself |

### Issues Found

**CRITICAL**: None.

**WARNING**:
1. **Non-short full suite fails at the pre-existing, environment-dependent
   `TestExecDiscoverer_RealCLI`** — `go test ./... -count=1` exits 1 on this host, solely on
   this test. Current evidence: the same test passes in isolation (4.74s vs the 5s
   `discoverTimeout`, exit 0); the host CLI invoked directly exits 0 with valid output; the
   discovery seam is untouched by this change (empty git diff); the test skips under `-short`
   by design. Root cause is the marginal pre-existing 5s timeout on a slow host under parallel
   load (on Windows the timeout kill surfaces as "exit status 1"). Not a regression, not caused
   by this change, and not spec-relevant to it — but the non-short suite cannot be called green
   on this host, and this report does not do so.
2. **Work-unit budget overrun (merged PR 2b+3)**: 911 authored changed lines vs the ~450-line
   forecast and the 800-line work-unit budget (~14% over). Recorded transparently in tasks.md by
   the apply phase. Governance finding, not a functional defect.

**SUGGESTION**:
1. TDD evidence format is inconsistent across phases: formal Cycle Evidence table for Phase 5
   only; RED/GREEN task tags for Phases 1a-4. Both verify adequately, but a single format
   reduces future verify cost.
2. Consider raising `discoverTimeout` above 5s or adding explicit timing tolerance to
   `TestExecDiscoverer_RealCLI`; design D-C already judged 5s "likely too tight" for the sibling
   stats query on this class of host.
3. Design open questions remain intentionally unresolved product decisions: cross-class
   precedence discards quota protection when classes mix (role-level provider scoping is the
   intended mitigation), and `burnPerRequest` weights cached tokens equally with input. Both are
   flagged in design.md, not fabricated over.
4. `flatRateReason` is retained as an unused-in-production constant purely so tests can assert
   `noSignalReason` is distinguishable from it; consider removing it at archive if the
   distinguishability contract is re-expressed.

### Verdict

PASS WITH WARNINGS

All 87/87 tasks complete; all 14/14 requirements and 30/30 scenarios across the five spec deltas
are implemented and covered by tests that passed at runtime in this session; `go build ./...`,
`go vet ./...`, and `go test ./... -short -count=1` are green with recorded hashes. The two
warnings are a distinguished, pre-existing, environment-dependent integration-test failure in the
non-short suite (untouched by this change, passing in isolation) and a self-recorded work-unit
budget overrun — neither is a functional or spec-compliance defect.
