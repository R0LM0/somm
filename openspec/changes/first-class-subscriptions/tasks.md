# Tasks: first-class-subscriptions

All line citations verified against the working tree (uncommitted work included) at the time
this file was written. Every task cites the spec requirement or design decision it satisfies.

## Review Workload Forecast

| Field | Value |
|---|---|
| Estimated changed lines (authored, goldens excluded) | 1a ~230, 1b ~230, 2a ~200, 2b ~150, 3 ~300, 4 ~340, 5 ~140 — total ~1,590 across 7 PRs |
| 400-line budget risk | High for the change as a whole; Medium per PR once split as below |
| Chained PRs recommended | Yes |
| Suggested split | PR 1a → PR 1b → PR 2a → PR 2b → PR 3 → PR 4 → PR 5 (7 PRs) |
| Delivery strategy | auto-chain |
| Chain strategy | stacked-to-main — decided by the user on 2026-08-30 |

Decision needed before apply: No
Chained PRs recommended: Yes
Chain strategy: stacked-to-main
400-line budget risk: High

**Forecast note**: design.md flagged slice 1 (~450 lines) Medium-High and slice 2 (~700 lines) as
not fitting at all. Both are split here: slice 1 → **1a** (parsing + `UsageIndex`, zero I/O, no
subprocess) and **1b** (subprocess seam + TTL/single-flight + threat-matrix hardening); slice 2 →
**2a** (`plans` package + YAML reduction, 24-id goldens) and **2b** (`recommend` wiring +
`usageKey`, 28-id goldens), exactly as design.md's "Review budget" table prescribes. Slices 3, 4,
5 fit as designed. After this split, every one of the 7 PRs is independently estimated under 400
authored lines (goldens excluded per the review-budget guard); none required a further split.

### Suggested Work Units

| Unit | Goal | Likely PR | Focused test command | Runtime harness | Rollback boundary |
|---|---|---|---|---|---|
| 1a | Usage-reader parsing + `UsageIndex` derivation, zero I/O | PR 1a | `go test ./internal/api/... -run 'TestParseMagnitude|TestParseStatsOutput|TestUsageIndex' -v` | N/A — pure parsing/derivation over fixtures; never invokes the real `opencode` CLI (constraint) | Revert `internal/api/usage.go` (parsing/index portion), `usage_test.go`, new `testdata/` fixtures; no existing file touched |
| 1b | Usage-reader subprocess seam: TTL, single-flight, timeout, disable env, threat-matrix hardening | PR 1b | `go test ./internal/api/... -run 'TestExecUsageReader|TestUsageReader' -v` | Optional manual: real `opencode stats` run locally, gated by `testing.Short()`; not run this session | Revert `execUsageReader`/`runOpencodeStats`/`noopUsageReader` additions to `usage.go`; PR 1a's parser stays intact and unconsumed |
| 2a | Measured shape feeds `plans.Table` derivation; YAML reduced to per-plan ceilings | PR 2a | `go test ./internal/profile/plans/... -v` | N/A — pure package, no I/O, no consumer wired yet | Revert `plans.go` schema/`WithMeasuredShapes`, `opencode-zen-go.yaml`, `plans_test.go`; `recommend.go` keeps calling the pre-change `Table` shape until PR 2b |
| 2b | `RecommendConfig` wires the usage reader + `WithMeasuredShapes` + `usageKey` lookup | PR 2b | `go test ./internal/api/... -run 'TestRecommendConfig|TestCollectCandidates|TestFindBestModel' -v` | N/A — no network/Bash tool this session; concurrency asserted via an injected fake `UsageReader` | Revert `recommend.go`'s wiring block + `usageKey` + `recommend_test.go` golden updates; PR 2a's `plans` package stays valid standalone |
| 3 | Denominator classes, zero-price gate split, "quota not published," cross-class winner, `buildReason` freshness fix | PR 3 | `go test ./internal/api/... -run 'TestCollectCandidates|TestDenominatorOf|TestScoredModel_DenomClass|TestCrossClassWinner|TestBuildReason' -v` | N/A — no network/Bash tool this session | Revert the gate/`denomClass`/cross-class/`buildReason` additions in `recommend.go`; `SOMM_USAGE=off` restores curated-shape derivation per Rollback Plan |
| 4 | Subscription-inventory reader + wizard tier-question replacement | PR 4 | `go test ./internal/api/... -run 'TestParseProvidersOutput|TestExecInventoryReader' -v && go test ./cmd/somm/... -run 'TestSetup|TestSaveEnvFile' -v` | Optional manual: `somm setup` against a real `opencode providers list`; not run this session | Revert `inventory.go`/`inventory_test.go` + `setup.go`/`tui.go` wizard changes; legacy go/zen prompt path stays reachable on inventory failure |
| 5 | `Subscription` domain widened; MCP schema/`bySubscription` opened; `TierCurrency` generalized | PR 5 | `go test ./... -run 'TestTierCurrency|TestListModelsSchema|TestBuildModelSummary' -v` | N/A — schema/string-domain change only | Revert `main.go` enum/`bySubscription` + `resolve.go` `TierCurrency` change; existing `go`/`zen` values keep resolving unchanged |

## Phase 1a: Usage Reader — Parsing & Index (PR 1a)

- [x] 1a.1 [RED] `internal/api/usage_test.go`: `TestParseMagnitude` — `"2.1M"`→2,100,000, `"267.0K"`→267,000, `"$0.7627"`→0.7627, `"-"`/`""`→0, malformed→error (measured-usage-shape spec, Requirement: Stats Output Parsing).
- [x] 1a.2 [GREEN] `internal/api/usage.go`: implement `parseMagnitude(s string) (float64, error)` — strip `$`/`,`, expand `K`/`M`/`B` suffix (design's Parse strategy).
- [x] 1a.3 Add fixture `internal/api/testdata/gentle_ai_mock_stats.txt` — verbatim `opencode stats --models N --days N` capture for `opencode-go/mimo-v2.5` (896 messages, `2.1M` input, `267.0K` output, `142.3M` cache read, `$0.7627` cost) per spec Scenario "A well-formed row is parsed and reduced to per-request shape."
- [x] 1a.4 Add malformed/truncated/empty/ANSI/reordered-column fixture variants under `internal/api/testdata/` (design Testing Strategy, Unit row 1).
- [x] 1a.5 [RED] `internal/api/usage_test.go`: `TestParseStatsOutput` — well-formed row reduces to per-request shape (input 2,344, cache-read 158,817, output 298); malformed row dropped individually; truncated stdout returns a whole-parse error; ANSI stripped; reordered columns tolerated via header-name mapping (spec Requirement: Stats Output Parsing, all 4 scenarios).
- [x] 1a.6 [GREEN] `internal/api/usage.go`: implement `ModelUsage` struct + `parseStatsOutput(raw []byte) ([]ModelUsage, error)` mirroring `parseDiscoverOutput` (`discover.go:91-128`): strip ANSI, locate header row, map column names to indices, split on `│`, per-row drop, whole-parse error only on absent header/truncated table.
- [x] 1a.7 [RED] `internal/api/usage_test.go`: `TestUsageIndex_Shape` — exact-ref measured → `(Shape, ShapeMeasured, true)`; provider-has-other-measured → averaged `Shape` with `ShapeProviderAverage`; provider-has-none → `(_, _, false)` (measured-usage-shape spec, Requirement: Cold-Start Fallback Chain, both scenarios).
- [x] 1a.8 [GREEN] `internal/api/usage.go`: implement `ShapeSource`, `UsageIndex map[string]ModelUsage`, `Shape(ref string) (plans.Shape, ShapeSource, bool)` with provider-average fallback.
- [x] 1a.9 [RED] `internal/api/usage_test.go`: `TestUsageIndex_BurnPerRequest` — measured `(input+cached+output)/messages`; absent ref → false.
- [x] 1a.10 [GREEN] `internal/api/usage.go`: implement `BurnPerRequest(ref string) (float64, bool)`.
- [x] 1a.11 `go test ./internal/api/... -run 'TestParseMagnitude|TestParseStatsOutput|TestUsageIndex' -v` green.

### Phase 1a — deviation from the task text, and why

Tasks 1a.5 and 1a.6 describe a **columnar** layout: "map column names to indices, split on `│`",
with the reordered fixture framed as "reordered columns tolerated via header-name mapping". The
real `opencode stats --models` output is **not columnar**. Each model is a vertical block: one
line carrying the executable `provider/model` reference, followed by one `label  value` row per
metric (`Messages`, `Input Tokens`, `Output Tokens`, `Cache Read`, `Cache Write`, `Cost`). There
is no header row to map.

The implemented parser therefore maps by **row label** rather than by column index, which is the
order-independent property the reordered fixture actually exercises — the intent of 1a.5/1a.6 is
satisfied, the mechanism differs. Truncation is detected by the MODEL USAGE table's closing
border never arriving before EOF, which is the direct analogue of `parseDiscoverOutput`'s
brace-depth-never-returns-to-zero rule (`internal/api/discover.go:91-128`).

Two contract details settled during implementation and worth carrying into PR 1b:

- `UsageIndex.Shape` falls back to a provider average, but `BurnPerRequest` deliberately does
  **not**. A burn figure is this model's own measurement or nothing — averaging a burn signal
  across models would invent a number presented as measured.
- An entry with zero messages is treated as unusable rather than as a zero-valued shape, so it
  can never contribute a divide-by-zero shape or pollute a provider average.

## Phase 1b: Usage Reader — Subprocess Seam (PR 1b)

- [x] 1b.1 `internal/api/usage.go`: add `UsageReader interface{ Read(ctx) ([]ModelUsage, error) }` and constants `statsTimeout=60s`, `statsSuccessTTL=6h`, `statsFailureTTL=60s`, `statsMaxStdout=1MiB`, `statsDisabledEnv="SOMM_USAGE"` (design D-C).
- [x] 1b.2 [RED] `TestExecUsageReader_ArgvBuilder` — `buildStatsArgv()` returns fixed `["stats","--models","N","--days","N"]` tokens under a hostile env (threat matrix: argument composition).
- [x] 1b.3 [GREEN] implement `buildStatsArgv() []string` — fixed literals, no interpolation.
- [x] 1b.4 [RED] `TestRunOpencodeStats_RejectsNonLookPath` — the runner resolves `opencode` only via `exec.LookPath`, never a shell or user-supplied path (threat matrix: binary resolution / PATH hijack).
- [x] 1b.5 [GREEN] implement `runOpencodeStats(ctx) ([]byte, error)` mirroring `runOpencodeDiscover` (`discover.go:343-375`).
- [x] 1b.6 [RED] `TestExecUsageReader_OversizeStdout` — stdout over `statsMaxStdout` returns a non-fatal malformed error, never buffered in full (threat matrix: unbounded stdout).
- [x] 1b.7 [RED] `TestExecUsageReader_TimeoutBounded` — an injected runner blocking past `statsTimeout` returns a bounded error (threat matrix: hang/no exit).
- [x] 1b.8 [RED] `TestExecUsageReader_StderrTruncated` — long stderr is truncated before it is logged/returned (threat matrix: stderr propagation), reusing `truncateStderr` (`discover.go:330-336`).
- [x] 1b.9 [RED] `TestExecUsageReader_ConcurrentSingleFlight` — N concurrent `Read` calls spawn exactly 1 subprocess (threat matrix: concurrent tool calls; measured-usage-shape spec, Requirement: Caching and Staleness, Scenario "Concurrent callers share one invocation").
- [x] 1b.10 [RED] `TestExecUsageReader_TTL` — success cached `statsSuccessTTL`, failure cached `statsFailureTTL`, refresh after expiry (spec Requirement: Caching and Staleness).
- [x] 1b.11 [RED] `TestExecUsageReader_StaleOnRefreshFailure` — a failed refresh after a prior success keeps serving the last-known-good result, flagged stale (spec Scenario "A failed refresh serves the last-known-good result, marked stale").
- [x] 1b.12 [RED] `TestExecUsageReader_DisabledEnv` — `SOMM_USAGE=off` short-circuits without invoking the subprocess.
- [x] 1b.13 [GREEN] implement `execUsageReader{runner, timeout, mu, cachedAt, cached, cachedErr, stale, inFlight}` + `Read(ctx)` mirroring `execDiscoverer` (`discover.go:213-283`) — satisfies 1b.6-1b.12.
- [x] 1b.14 [RED] `TestUsageReader_AbsentBinaryWarnsNotFails` — `opencode` absent on PATH yields one warning and every candidate falls to the cold-start chain, never a fatal error (spec Requirement: Non-Fatal Failure Posture).
- [x] 1b.15 [GREEN] wire the warn-once-and-continue posture into `execUsageReader.invoke`, mirroring `execDiscoverer.invoke` (`discover.go:288-313`).
- [x] 1b.16 `internal/api/usage.go`: add `noopUsageReader{}` resolved under `testing.Testing()` (mirrors `noopDiscoverer`, `discover.go:396-414`) + `Client.usageReader()` resolver — mandatory hermeticity (design Testing Strategy).
- [x] 1b.17 `go test ./internal/api/... -run 'TestExecUsageReader|TestUsageReader' -v` green; `go test ./internal/api/... -short` confirms no real CLI invocation.

### Phase 1b — deviations from the task text, and why

**1b.15 folded into 1b.13's GREEN, not a separate change.** `execUsageReader.invoke`
(1b.13) was written as a direct mirror of `execDiscoverer.invoke`
(`discover.go:285-313`), which already collapses every failure — binary absent,
non-zero exit, oversize stdout, malformed parse — to one `slog.Warn` call per
`invoke` and a non-fatal `(nil, error)` return. There is no separate "wiring" step
distinct from writing `invoke` itself: 1b.14's RED test was written and observed to
fail only because `execUsageReader` did not exist yet (compile error), and passed
immediately once 1b.13 landed, with no additional code change for 1b.15. This is
recorded rather than silently merged, per the instruction to flag task-list
deviations explicitly.

**`buildStatsArgv`'s two `N` values are an implementation decision, not specified
anywhere.** Neither `design.md` nor `specs/measured-usage-shape/spec.md` gives a
concrete value for `opencode stats --models N --days N` — every reference in the
proposal/design/spec/tasks documents uses the literal placeholder `N`. Chose
`--days 30` because design D-C's own caching rationale is stated in terms of
"30-day aggregates move by <0.2% per request"; chose `--models 200` as a generous
cap comfortably above any host's discovered catalog size, so the cold-start
provider-average fallback (measured-usage-shape spec, Requirement: Cold-Start
Fallback Chain) has every model this host has run in the window available to
average over. Both are named constants (`statsQueryDays`, `statsQueryModels`) so a
future PR can retune them without touching the argv-builder shape or its test.

**Threat-matrix stderr bound reuses `discoverMaxStderr`, not a new `statsMaxStderr`
constant.** The design table names only `statsMaxStdout` as usage-reader-specific;
`truncateStderr`'s bound (`discoverMaxStderr`, `discover.go:183`) is a
subprocess-boundary policy, not a per-CLI-command one, so it is reused directly
rather than duplicated under a new name.

**One work unit landed as two files instead of editing `usage.go`/`usage_test.go`
directly.** The subprocess seam (`usage_reader_test.go`) was added as a new file
alongside PR 1a's parsing file (`usage.go`/`usage_test.go`), not merged into the
existing test file, so the PR 1b diff stays a clean addition reviewable
independently of PR 1a's already-verified content — consistent with the rollback
boundary in the Suggested Work Units table ("Revert `execUsageReader`/
`runOpencodeStats`/`noopUsageReader` additions to `usage.go`; PR 1a's parser stays
intact and unconsumed"). Production code (`buildStatsArgv`, `runOpencodeStats`,
`execUsageReader`, `noopUsageReader`, `Client.usageReader()`) was appended to the
existing `usage.go`, per the task text's explicit file reference.

## Phase 2a: Measured Shape → Plans Derivation (PR 2a)

Carried in from PR 1b by maintainer decision on 2026-08-30 (design D-H): the measurement window
becomes configurable instead of a hardcoded 30. Folded in here rather than given its own runtime
attempt, because a single environment-variable read does not warrant a full acquire/verify/settle
cycle of its own.

- [x] 2a.0a [RED] `internal/api/usage_reader_test.go`: `TestStatsWindowDays` — unset env yields the 30-day default; a valid positive integer overrides it; zero, negative and non-numeric values fall back to the default without failing the run (design D-H).
- [x] 2a.0b [GREEN] `internal/api/usage.go`: replace the fixed `--days` constant with a resolver reading `SOMM_USAGE_DAYS`, defaulting to 30. Keep the model cap a fixed constant — it bounds a cold-start average, not a user preference. `buildStatsArgv` keeps emitting fixed literals; only the day count is resolved (threat matrix: argument composition).
- [x] 2a.1 [RED] `internal/profile/plans/plans_test.go`: `TestParseTable_ReducedSchema` — parses the per-plan `tier_usd`, `cache_read_ratio`, `multipliers: {ocid: n}` shape (plan-quota-currency spec, MODIFIED Requirement: Embedded Quota Table).
- [x] 2a.2 [GREEN] `internal/profile/plans/plans.go`: restructure `Table` — add plan-level `TierUSD`, `CacheReadRatio`, `Multipliers map[string]float64` yaml-tagged fields; `Models map[string]ModelPlan` (`plans.go:50-54`) becomes derived-only, no longer YAML-populated; update `parseTable` validation.
- [x] 2a.3 [RED] `TestWithMeasuredShapes` — given measured shapes keyed by executable ref, returns a **new** `Table` whose `Models` has one `ModelPlan` per input ref: `Shape`=measured, `CacheReadRatio`/`TierUSD` from plan defaults, `Multiplier`=`Multipliers[ref]` or 1 (design D-D).
- [x] 2a.4 [GREEN] implement `func (t *Table) WithMeasuredShapes(shapes map[string]Shape) *Table` — returns a new `Table`; does not mutate the receiver or touch `CostPerRequest`/`Requests` (design D-D).
- [x] 2a.5 [RED] `TestCostPerRequest_ByteIdenticalArithmetic` / `TestRequests_ByteIdenticalArithmetic` — golden-value regression confirming `CostPerRequest` (`plans.go:116-132`) and `Requests` (`plans.go:143-161`) formulas are byte-for-byte unchanged against a `WithMeasuredShapes`-derived `Table`.
- [x] 2a.6 Rewrite `internal/profile/plans/opencode-zen-go.yaml` to the reduced shape: `plan`, `curated_at`, `tier_usd: 60`, `cache_read_ratio: 0.1`, `multipliers: {hy3: 8}` — delete all 21 `shape:` blocks (`opencode-zen-go.yaml:31-115`).
- [x] 2a.7 Recompute the 24 affected model-id goldens in `plans_test.go` against the reduced schema + `WithMeasuredShapes` derivation.
- [x] 2a.8 `go test ./internal/profile/plans/... -v` green.

### Phase 2a — deviations from the task text, and why

**1. `tier_usd`/`cache_read_ratio` collapse loses real per-model variance — verified against design.md as an intentional, already-accepted gap, not silently dropped.** The shipped table before this change carried `tier_usd` values of 15, 30, and 60 across its 21 models, and `cache_read_ratio` values ranging from 0.008333 to 0.25. The task text's proposed reduction to single plan-level `tier_usd: 60`/`cache_read_ratio: 0.1` genuinely discards this variance. Before implementing, this was checked against design.md and proposal.md, both independently: design.md's own worked YAML example (Interfaces/Contracts section) shows this exact reduced content, annotated `tier_usd: 60 # per-plan ceiling (the irreducible hardcoding, accepted gap 1)`; proposal.md's D2 table independently states `ModelPlan.TierUSD, Multiplier` "Survives as curated, reduced to per-plan scalars." Two independent SDD artifacts reach the same literal content with an explicit "accepted gap" framing — this is a deliberate, reasoned design decision (a subscription plan has one included-usage budget; the old per-model variance was curated noise from hand-maintenance, not a real distinction), not an oversight. Implemented exactly as specified. Recorded here per the instruction to report rather than silently drop lost information, even though the loss itself was pre-approved.

**2. `TestReferenceDataFixture`'s "within 40% of OpenCode's published estimate" check is dropped, not recomputed.** That check validated the OLD per-model `tier_usd`/`cache_read_ratio` against OpenCode's published per-model quota figures. Under the reduced schema, several models' derived quota diverges from their own published figure by far more than 40% — a direct, mechanical consequence of deviation 1 above, not a bug. Recomputing a new tolerance would either (a) widen it enough to be meaningless, or (b) mask the real magnitude of the accepted gap. The test now proves what remains true and provable: the derivation pipeline (embedded YAML plan defaults → `WithMeasuredShapes` → `Requests`) is wired correctly and stable, via an exact recomputed golden per model obtained by running the real derivation (never hand-computed — see `plans_test.go`'s `TestReferenceDataFixture` doc comment for the full rationale).

**3. `WithMeasuredShapes`'s `Multipliers` lookup uses the literal input key (`t.Multipliers[ref]`), matching design D-D's exact wording — but this is a known, unresolved key-space question for PR 2b.** Design D-D states `Multiplier=Multipliers[ref] or 1`, using `ref` (the same key as the `shapes` map, i.e. executable ref `providerID/slug`) directly. The embedded YAML's curated `multipliers: {hy3: 8}` map, however, uses a bare ocID key (matching the old table's per-model convention and design's own literal YAML example). PR 2a has no consumer wired yet (per the Suggested Work Units rollback boundary), so this mismatch is inert today — `WithMeasuredShapes` is only exercised in `plans_test.go` with self-consistent ref-shaped keys in both the `shapes` and `Multipliers` maps. When PR 2b wires real `internal/api` refs (e.g. `opencode-go/hy3`) against this YAML's bare `hy3` key, the direct lookup will not match unless PR 2b either extracts the bare slug before the `Multipliers` lookup or the YAML's authored keys are changed to ref-shaped. Flagged here per the instruction to leave known gaps visible rather than silently resolve them — analogous to `usage_test.go`'s existing `BurnPerRequest` spec-coverage note.

## Phase 2b: Recommend Wiring (PR 2b)

- [ ] 2b.1 [RED] `internal/api/recommend_test.go`: `TestRecommendConfig_UsageReadRunsConcurrentWithListModels` — usage read starts alongside `ListModels` so wall-clock cost is `max`, not `sum` (design D-B, mirrors `api.go:212-221`).
- [ ] 2b.2 [GREEN] `internal/api/recommend.go` `RecommendConfig`: start `c.usageReader().Read(ctx)` alongside the existing `WaitGroup` pattern (`api.go:196-222` shape); build a `UsageIndex` from the result.
- [ ] 2b.3 [RED] `TestCollectCandidates_MeasuredShapeFeedsPlansTable` — `plansTable.WithMeasuredShapes(...)` runs before `collectCandidates` when the effective currency is quota.
- [ ] 2b.4 [GREEN] wire `plansTable = plansTable.WithMeasuredShapes(...)` into the existing plan-table-load branch (`recommend.go:318-328`).
- [ ] 2b.5 [GREEN] `internal/api/recommend.go:895`: change `plansTable.Requests(slugOf(candidates[i].model), ...)` to `plansTable.Requests(usageKey(candidates[i].model), ...)` — the one-line key-space fix (design D-D); add `usageKey(m EnrichedModel) string` returning the `mergeKey`-shaped provider/slug (`api.go:311-313` pattern).
- [ ] 2b.6 Recompute the 28 affected model-id goldens in `recommend_test.go` against the `usageKey`-derived lookup.
- [ ] 2b.7 `go build ./... && go test ./internal/api/... -run 'TestRecommendConfig|TestCollectCandidates|TestFindBestModel' -v` green.
- [ ] 2b.8 `go test ./... -run TestRecommendConfig_GoldenParity` — usd-currency path unaffected, PASS.

## Phase 3: Denominator Classes & Quota Not Published (PR 3)

- [ ] 3.1 [RED] `TestCollectCandidates_ZeroPriceAdmittedWhenPricingPresent` — a `m.Pricing != nil && m.Pricing.Prompt == 0` candidate is now admitted, not dropped (multi-provider-catalog spec, MODIFIED Requirement: Zero-Price Discovered Models Are Excluded With a Distinguishable Reason).
- [ ] 3.2 [RED] `TestCollectCandidates_NilPricingStillExcluded` — `m.Pricing == nil` still drops the candidate (design D-E, gate purpose 1 stays).
- [ ] 3.3 [GREEN] `internal/api/recommend.go:776`: narrow the gate to `if m.Pricing == nil { continue }` only. **Note**: this alone is harmless but not useful — `qualityPriceRatio` already returns 0 for a non-positive denominator (`recommend.go:691-697`); the real deliverable is 3.4-3.9.
- [ ] 3.4 [RED] `TestScoredModel_DenomClass` — `quotaTabulated` (in derived table, positive cost) / `flatRate` (`price == 0`) / `pricedBridge` (everything else) classification (design D-E denominator classes table).
- [ ] 3.5 [GREEN] add `denomClass` field to `scoredModel` (`recommend.go:280-289`) and a classifier function.
- [ ] 3.6 [RED] `TestDenominatorOf_FlatRateBurnBridge` — `flatRate` denominator is `burnPerRequest / minBurn` within the class, never a literal `0` under either currency.
- [ ] 3.7 [GREEN] extend `denominatorOf` (`recommend.go:645-650`) with the `flatRate` burn bridge, sourced from `UsageIndex.BurnPerRequest`.
- [ ] 3.8 [RED] `TestCrossClassWinner_QualityOnlyTiebreak` — class winners rank within class (`sortByValue`/`sortByQuality` unchanged), then compare cross-class on `qraw` only, tiebreak precedence `flatRate > quotaTabulated > pricedBridge`.
- [ ] 3.9 [GREEN] implement cross-class winner selection in `findTopModels`/`collectCandidates` per 3.8.
- [ ] 3.10 [RED] `TestBuildReason_QuotaNotPublished` — a `flatRate`/`pricedBridge` winner under `currency: quota` states "quota not published," never a projected count (plan-quota-currency spec, ADDED Requirement: Quota Not Published State).
- [ ] 3.11 [GREEN] `internal/api/recommend.go` `buildReason`: add the "quota not published" branch.
- [ ] 3.12 [RED] `TestBuildReason_MeasuredFreshnessNotCuratedAt` — a measured/averaged-shape winner's freshness claim cites the measurement window, not `plansTable.CuratedAt` (design D-F correction, `recommend.go:1086`).
- [ ] 3.13 [GREEN] `buildReason` (`recommend.go:1084-1089` region): branch the freshness text on `ShapeSource`, citing `CuratedAt` only for the curated ceiling/multiplier inputs.
- [ ] 3.14 [RED] `TestCollectCandidates_ExcludedWithNoSignalAtAll` — a `$0` model absent from stats, whose provider has no measured models and no benchmark data, is excluded with a reason distinguishable from both the old flat-rate reason and the generic no-pricing reason (multi-provider-catalog spec scenario).
- [ ] 3.15 [GREEN] add the distinguishable no-signal exclusion reason.
- [ ] 3.16 `go build ./... && go test ./internal/api/... -v` full green; confirm no code path performs cross-window/cross-plan quota conversion (plan-quota-currency spec, ADDED Requirement: No Cross-Window or Cross-Plan Quota Conversion — characterization check, no new conversion path introduced).

## Phase 4: Subscription Inventory & Wizard (PR 4)

- [ ] 4.1 [RED] `internal/api/inventory_test.go`: `TestParseProvidersOutput` — four credentials parsed with name+authKind; trailing `"4 credentials"` footer ignored, not counted as malformed (subscription-inventory spec, Requirement: Providers List Parsing).
- [ ] 4.2 [RED] `TestParseProvidersOutput_MalformedLineDropped` — one non-matching line dropped individually; remaining entries parse.
- [ ] 4.3 [GREEN] `internal/api/inventory.go`: implement `Subscription{ProviderID, DisplayName, AuthKind}` + `parseProvidersOutput(raw []byte) ([]Subscription, error)`.
- [ ] 4.4 Add fixture `internal/api/testdata/gentle_ai_mock_providers.txt` — `OpenAI (oauth)`, `Kimi For Coding (api)`, `OpenCode Go (api)`, `GitHub Copilot (oauth)`, `4 credentials` footer.
- [ ] 4.5 [RED] `TestExecInventoryReader_Caching` — repeated calls within the freshness window invoke the subprocess at most once (spec Requirement: Caching).
- [ ] 4.6 [RED] `TestExecInventoryReader_UnavailableFallsBackToLegacyScalar` — absent/erroring/zero-credential CLI warns once, caller receives legacy `go|zen|both` behavior (spec Requirement: Non-Fatal Failure Posture).
- [ ] 4.7 [GREEN] `internal/api/inventory.go`: implement `SubscriptionInventory` interface, `execInventoryReader` (TTL/single-flight mirroring `execDiscoverer`, `discover.go:209-283`), `noopInventoryReader{}` under `testing.Testing()`, `Client.inventoryReader()` resolver.
- [ ] 4.8 `go test ./internal/api/... -run 'TestParseProvidersOutput|TestExecInventoryReader' -v` green.
- [ ] 4.9 [RED] `cmd/somm/setup_test.go`: `TestSetup_TierScreenReplacedByDiscovery` — with 4 discovered providers, `somm setup` skips the blocking go/zen prompt and persists all four identifiers (setup-wizard spec, MODIFIED Requirement: Tier Capture, Scenario "Discovery replaces the blocking question").
- [ ] 4.10 [RED] `TestSetup_DiscoveryRerunsWithoutForce` — a newly configured provider is added to `SOMM_OC_TIER` on a plain re-run, without `--force` (spec Scenario "Discovery re-runs on every setup call, without --force").
- [ ] 4.11 [RED] `TestSetup_DiscoveryUnavailableFallsBackToLegacyPrompt` — CLI absent/zero providers shows the legacy go/zen prompt, once-only, `--force`-gated (spec Scenario "Discovery unavailable falls back to the legacy prompt, once-only").
- [ ] 4.12 [GREEN] `cmd/somm/setup.go`: replace `existingTier`/`skipTierScreen` gating (`setup.go:104-108, 161-176`) with a subscription-inventory call; on success, skip `scrTier` and persist the discovered set every run; on failure, keep the existing once-only go/zen gate.
- [ ] 4.13 [GREEN] `cmd/somm/tui.go`: `scrTier`/`updateTier`/`viewTier` (`tui.go:38-39, 621-656, 812-816`) stay as the fallback screen only — no removal.
- [ ] 4.14 [RED] `TestSaveEnvFile_PersistsDiscoveredSetNotScalar` — `.env` gets `SOMM_OC_TIER=opencode-go,openai,kimi-for-coding,github-copilot` (setup-wizard spec, MODIFIED Requirement: Persistence, Scenario "Save writes the discovered subscription set, not a single scalar").
- [ ] 4.15 [GREEN] `cmd/somm/setup.go` `saveEnvFile` (`setup.go:202-204`): join the discovered identifier slice with commas for `SOMM_OC_TIER`.
- [ ] 4.16 `go test ./cmd/somm/... -run 'TestSetup|TestSaveEnvFile' -v` green.

## Phase 5: Contract Opening (PR 5)

- [ ] 5.1 [RED] `internal/profile/resolve_test.go`: `TestTierCurrency_MultiValueNoFatalError` — `SOMM_OC_TIER=opencode-go,openai` resolves without "unrecognized SOMM_OC_TIER value" (setup-wizard spec, Persistence Scenario "Multi-value tier resolves without a fatal error"; design D-G row 4).
- [ ] 5.2 [RED] `TestTierCurrency_UnavailableInventoryFallsBackToScalarGate` — when inventory is unavailable, exactly `""`/`"go"`/`"zen"` are accepted and others rejected, preserving `cmd/somm/main_test.go:95-131`'s fail-loud assertion (design D-G row 3).
- [ ] 5.3 [GREEN] `internal/profile/resolve.go` `TierCurrency` (`resolve.go:38-47`): accept a comma-separated list; validate each token against the discovered inventory when available, else fall back to the `""/go/zen` gate.
- [ ] 5.4 [RED] `TestListModelsSchema_AcceptsDiscoveredIdentifier` — `subscription: "openai"` succeeds, not rejected as an invalid enum (subscription-inventory spec, MODIFIED Requirement: Open Subscription Domain, Scenario "A discovered identifier outside go/zen/both is accepted").
- [ ] 5.5 [GREEN] `cmd/somm/main.go:327`: remove the `enum` constraint from `listModelsSchema`, keep `type: string` + `default: "both"`, document accepted values in `description`.
- [ ] 5.6 [RED] `TestBuildModelSummary_BySubscriptionSupersetKeys` — `bySubscription` always has `go`/`zen`/`both` present plus one key per discovered provider (spec Scenario "bySubscription reports counts for discovered identifiers").
- [ ] 5.7 [GREEN] `cmd/somm/main.go` `buildModelSummary` (`main.go:400-406`): extend the `bySubscription` map with one entry per discovered provider identifier, keeping `go`/`zen`/`both` always present.
- [ ] 5.8 `go build ./... && go test ./... -v` full regression across all 7 slices; confirm every item in proposal.md's Success Criteria.
