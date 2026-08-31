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

**Actual outcome, PR 2b + PR 3 merged into one runtime-attempt work unit (2026-08-30)**: the
combined forecast was 2b ~150 + 3 ~300 = ~450 lines against an 800-line work-unit budget. The
actual authored diff across both phases (`internal/api/models.go`, `recommend.go`, `usage.go`,
`recommend_test.go`, `recommend_surface_test.go`, `internal/profile/plans/plans.go`,
`plans_test.go` — `tasks.md` itself excluded) was **911 changed lines** (868 insertions + 82
deletions minus `tasks.md`'s own 39), roughly 2x the ~450 forecast and ~14% over the 800-line
work-unit budget, driven mainly by: (a) the FIRST TASK carried-in defect fix (not forecast at
all), (b) `crossClassRank`'s cross-class-precedence machinery being genuinely more code than a
single-line "sort by X" description suggests, and (c) the number of pre-existing tests whose
fixtures needed re-keying or reassertion once `usageKey`/the admission gate/the classification
changed underneath them. No PR was split further mid-session since both phases were already
merged into a single work unit by explicit instruction, and stopping partway would have left the
gate/classification change in a materially inconsistent, harder-to-review state than finishing it
in the same pass. Recorded per the instruction to track and report rather than silently absorb.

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

- [x] 2b.0 [RED->GREEN] carried-in defect fix from PR 2a's deviation note 3
      (tasks.md's "FIRST TASK"): `internal/profile/plans/plans_test.go`
      `TestWithMeasuredShapes_MultiplierKeyedByBareOCID` proved
      `WithMeasuredShapes` looked up `Multipliers` by the executable ref
      directly, silently missing the embedded YAML's bare-ocID
      `multipliers: {hy3: 8}` key (multiplier defaulted to 1, a wrong quota
      number with no error). **Decision**: `Multipliers` stays keyed by bare
      ocID — it is the sole per-model curated input in a table already
      scoped to one plan, and the shipped YAML plus the `Multipliers` field's
      own doc comment already committed to that convention in PR 2a. Fixed
      on the read side: `plans.go`'s new `(*Table).multiplierFor(ref)` tries
      the ref verbatim first (so a caller who intentionally curates
      `Multipliers` by full ref, as the pre-existing `TestWithMeasuredShapes`
      case does, keeps working), then falls back to the ref's bare trailing
      path segment. `go test ./internal/profile/plans/... -v` green,
      including the new test proving `hy3` resolves to multiplier 8 via the
      real embedded table and a ref-shaped lookup key.
- [x] 2b.1 [RED] `internal/api/recommend_test.go`: `TestRecommendConfig_UsageReadRunsConcurrentWithListModels` — usage read starts alongside `ListModels` so wall-clock cost is `max`, not `sum` (design D-B, mirrors `api.go:212-221`).
- [x] 2b.2 [GREEN] `internal/api/recommend.go` `RecommendConfig`: start `c.usageReader().Read(ctx)` alongside the existing `WaitGroup` pattern (`api.go:196-222` shape); build a `UsageIndex` from the result via new `newUsageIndex([]ModelUsage) UsageIndex` helper in `usage.go`.
- [x] 2b.3 [RED] `TestLoadPlansTableForRoles_MeasuredShapeFeedsPlansTable` (renamed from the task text's suggested `TestCollectCandidates_MeasuredShapeFeedsPlansTable` — see deviation note below) — `plansTable.WithMeasuredShapes(...)` runs before `collectCandidates` when the effective currency is quota.
- [x] 2b.4 [GREEN] wire `plansTable = plansTable.WithMeasuredShapes(...)` into the existing plan-table-load branch (`recommend.go:318-328`), extracted into new `loadPlansTableForRoles(roles, models, usage)` for direct unit testability.
- [x] 2b.5 [GREEN] `internal/api/recommend.go:895`: change `plansTable.Requests(slugOf(candidates[i].model), ...)` to `plansTable.Requests(usageKey(candidates[i].model), ...)` — the one-line key-space fix (design D-D); add `usageKey(m EnrichedModel) string` returning the `mergeKey`-shaped provider/slug (`api.go:311-313` pattern) — implemented as a thin wrapper over the pre-existing `executableModelRef`, which already computes exactly that shape.
- [x] 2b.6 Recomputed the affected model-id goldens in `recommend_test.go`/`recommend_surface_test.go` against the `usageKey`-derived lookup (see deviation note below — actual count was far smaller than the forecast's "28").
- [x] 2b.7 `go build ./... && go test ./internal/api/... -run 'TestRecommendConfig|TestCollectCandidates|TestFindBestModel' -v` green.
- [x] 2b.8 `go test ./... -run TestRecommendConfig_GoldenParity` — usd-currency path unaffected, PASS.

### Phase 2b — deviations from the task text, and why

**2b.3's test name.** The task text suggested `TestCollectCandidates_MeasuredShapeFeedsPlansTable`, but the wiring in question (2b.4) lives entirely inside `RecommendConfig`, not `collectCandidates` — `collectCandidates` already accepted an externally-built `*plans.Table` before this PR and is agnostic to how it was constructed. Rather than write an integration-level `RecommendConfig` test requiring a full HTTP+OpenRouter mock just to exercise this one wiring step, the wiring itself was extracted into a small, directly unit-testable function, `loadPlansTableForRoles(roles []profile.Role, models []EnrichedModel, usage UsageIndex) (*plans.Table, error)`, and the test named after it. This mirrors the existing pattern of extracting `resolveQuotaDenominators`/`priceOf` for direct unit testing rather than only testing them through `RecommendConfig`.

**2b.6's actual golden count was much smaller than "28."** The forecast's "28 affected model-id goldens" traces back to `exploration.md`/`proposal.md`'s historical count of every occurrence of an old-style curated model id across `recommend_test.go`, from before the 2a/2b split existed. In the actual current tree, changing `recommend.go:895` from `slugOf` to `usageKey` only broke tests that (a) build a `plansTable.Models` map keyed by a bare `mkModel`-style OCID (which has no `ModelRef`/`ProviderID` and always resolves `usageKey` to `"opencode-go/" + OCID` via `mkModel`'s `Subscription: "both"` default) AND (b) actually exercise the tabulated-quota path. That was 4 test functions: `TestScoreBreakdown_QuotaDerivationAndQualityScore` (`recommend_surface_test.go`), `TestFindBestModel_QuotaCurrencyRanksHighQuotaAboveLowQuotaWinner`, `TestResolveQuotaDenominators_SaturationCapAndHeadroom` (6 table-driven sub-cases, same one model id reused), and `TestResolveQuotaDenominators_UntabulatedFallback` — each fixed by re-keying its `plansTable.Models` map from the bare id to `"opencode-go/" + id`, with no assertion values changed (the arithmetic is untouched; only the lookup key changed). A fifth test, `TestQuotaRankingUsesBareModelSlugForNamespacedModel`, was renamed to `TestQuotaRankingUsesExecutableRefNotBareSlug` and rewritten to assert the corrected behavior directly, since its entire premise (bare-slug lookup is correct for a namespaced model) is exactly the bug 2b.5 fixes. Every other quota test in the file either used an empty `Models` map (untabulated-fallback scenarios, unaffected) or called `buildReason`/`resolveQuotaDenominators` directly with pre-set `scoredModel` fields bypassing the table lookup entirely (also unaffected). This is recorded per the instruction to report rather than silently note a forecast mismatch — consistent with the runtime-attempt note that "every forecast so far has run 2-2.5x low," this one instead ran roughly 5x high.

## Phase 3: Denominator Classes & Quota Not Published (PR 3)

- [x] 3.1 [RED] `TestCollectCandidates_ZeroPriceAdmittedWhenPricingPresent` — a `m.Pricing != nil && m.Pricing.Prompt == 0` candidate is now admitted, not dropped (multi-provider-catalog spec, MODIFIED Requirement: Zero-Price Discovered Models Are Excluded With a Distinguishable Reason).
- [x] 3.2 [RED] `TestCollectCandidates_NilPricingStillExcluded` — `m.Pricing == nil` still drops the candidate (design D-E, gate purpose 1 stays).
- [x] 3.3 [GREEN] `internal/api/recommend.go`: narrow the gate to `if m.Pricing == nil { continue }` for pricing-absent candidates; the zero-price case is folded into the same gate with the signal check from 3.14/3.15 (see deviation note below — these were implemented together, not as two separate passes).
- [x] 3.4 [RED] `TestScoredModel_DenomClass` — `quotaTabulated` (in derived table, positive cost) / `flatRate` (`price == 0`) / `pricedBridge` (everything else) classification (design D-E denominator classes table).
- [x] 3.5 [GREEN] add `denomClass`/`burnDenom` fields to `scoredModel`, `denomClass` type + `classifyDenomClass`/`classPrecedence` functions, and `classifyDenomClasses(candidates)` wired at the end of `collectCandidates`.
- [x] 3.6 [RED] `TestDenominatorOf_FlatRateBurnBridge` + `TestCollectCandidates_ClassifiesAndBridgesFlatRateCandidates` — `flatRate` denominator is `burnPerRequest / minBurn` within the class, never a literal `0` under either currency.
- [x] 3.7 [GREEN] extend `denominatorOf` with the `flatRate` burn bridge, sourced from `EnrichedModel.MeasuredBurnPerRequest` (see deviation note below on why this is attached to the model, not threaded via `UsageIndex`, matching `ReferenceInputPerM`'s existing pattern).
- [x] 3.8 [RED] `TestCrossClassWinner_QualityOnlyTiebreak` — class winners rank within class (`sortByValue`/`sortByQuality` unchanged), then compare cross-class on `qraw` only, tiebreak precedence `flatRate > quotaTabulated > pricedBridge`.
- [x] 3.9 [GREEN] implement `crossClassRank` and wire it into `findTopModels`'s weighted-role branch (replacing the direct `sortByQuality`/`sortByValue` calls — the empty-weights price-minimizing branch is untouched, see deviation note).
- [x] 3.10 [RED] `TestBuildReason_QuotaNotPublished` (folded into the existing `TestBuildReason_QuotaFallbackOmitsCuratedDate`, updated in place — see deviation note) — a `flatRate`/`pricedBridge` winner under `currency: quota` states "cuota no publicada" (Spanish for "quota not published," matching this function's existing user-facing language), never a projected count.
- [x] 3.11 [GREEN] `internal/api/recommend.go` `buildReason`: changed the untabulated-winner branch's text from "sin datos de cuota" to "cuota no publicada".
- [x] 3.12 [RED] `TestBuildReason_MeasuredFreshnessNotCuratedAt` + `TestBuildReason_ProviderAverageFreshnessLabelledEstimate` — a measured/averaged-shape winner's freshness claim cites the measurement window, not `plansTable.CuratedAt`.
- [x] 3.13 [GREEN] `buildReason`: branch the freshness text on `EnrichedModel.MeasuredShapeSource`, citing `CuratedAt` only when it is unset (a `hasQuota=true` candidate built directly without going through a real `RecommendConfig` run, e.g. `TestBuildReason_QuotaTabulatedContainsCuratedDate` — a real run's tabulated winner ALWAYS has a `MeasuredShapeSource` set, since the plans schema reduction removed the curated-only-shape path entirely).
- [x] 3.14 [RED] `TestCollectCandidates_ExcludedWithNoSignalAtAll` — a `$0` model absent from stats, whose provider has no measured models and no benchmark data, is excluded with a reason distinguishable from both the old flat-rate reason and the generic no-pricing reason (multi-provider-catalog spec scenario).
- [x] 3.15 [GREEN] add `noSignalReason` and `hasAnyRankingSignal(m)`; rewire `discoveredProviderStatuses`'s aggregation from a binary anyPriced/anyZero split to a three-way anyPriced/anyZeroWithSignal/anyZeroNoSignal split (see deviation note).
- [x] 3.16 `go build ./... && go test ./internal/api/... -v` full green; confirmed no code path performs cross-window/cross-plan quota conversion — `plans.go`'s `CostPerRequest`/`Requests`/`windowDivisor` are byte-identical to pre-Phase-3 (verified via `git diff`, zero lines changed in those functions), and `RecommendConfig` resolves exactly one `*plans.Table` per call, shared by every role/candidate — there is no code path that could compare two different tables' outputs. `TestRequests_AllWindows`'s exact `month == 5h*5`/`month == week*2` assertions (pre-existing) already characterize the fixed-divisor, no-multiplication invariant directly.

### Phase 3 — deviations from the task text, and why

**3.3's gate narrowing and 3.14/3.15's no-signal exclusion were implemented as one coherent change, not two sequential passes.** The task text's literal order narrows the gate to admit ALL `$0` candidates first (3.3), then adds a targeted no-signal exclusion later (3.14/3.15). Implementing 3.3 literally in isolation would have made `TestRecommendConfig_ZeroPriceModelNeverWinsSurfacesFlatRateReason` (a pre-existing test asserting the OLD "any $0 model is unconditionally excluded" behavior) fail immediately and stay broken until 3.14/3.15 landed later in the same session — an unnecessary transient regression with no observable value, since both changes touch the exact same gate expression. Both were written together: `if m.Pricing.Prompt == 0 && m.Pricing.Completion == 0 && !hasAnyRankingSignal(m) { continue }`, immediately after the unconditional `if m.Pricing == nil { continue }` (3.3's own narrowing). Each RED test was still written and observed failing against the code as it stood at that point in the sequence before its corresponding GREEN landed (3.1/3.2 RED against the pre-3.3 gate; 3.14 RED against the post-3.3-only gate, before `hasAnyRankingSignal` existed).

**Admission signal for a `$0` candidate is "measured usage/provider-average OR benchmark data," matching the ADDED Requirement's literal exclusion condition ("neither measured usage, a provider-averaged estimate, nor any other ranking signal, e.g. benchmark data") read as a disjunction.** This directly invalidated the pre-existing `TestRecommendConfig_ZeroPriceModelNeverWinsSurfacesFlatRateReason` test, whose fixture model has a benchmark value (`intelligence: 80`) — under the MODIFIED requirement this model is now genuinely rankable and CAN win, which is the explicit point of this PR. Renamed to `TestRecommendConfig_ZeroPriceModelWithSignalCanWin` and rewritten to assert the new, correct behavior (admitted, wins, `Ranked: true`, no `ExcludedReason`). A new counterpart, `TestCollectCandidates_ExcludedWithNoSignalAtAll` (task 3.14 itself), proves a genuinely signal-less `$0` model still cannot win.

**`flatRateReason` is retired from `discoveredProviderStatuses`'s production code path but the constant is kept, unused in that function, purely so tests/callers can assert the new `noSignalReason` is distinguishable from it — the ADDED requirement's own wording.** Two other pre-existing tests whose fixtures also lack any signal (`TestDiscoveredProviderStatuses_FlatRateProviderCarriesRepresentativeReferencePrice`'s two `nil`-intelligence models) were updated to assert "distinguishable from `flatRateReason`" rather than "equals `flatRateReason`," since that text is never produced anymore.

**`MeasuredBurnPerRequest`/`MeasuredShapeSource` are attached to `EnrichedModel` once per `RecommendConfig` call (`applyMeasuredUsage`), not threaded through `collectCandidates`/`findTopModels`/`findBestModel`/`denominatorOf` as a `UsageIndex` parameter.** The task text's design citation says the burn bridge is "sourced from `UsageIndex.BurnPerRequest`," which literally suggests threading `UsageIndex` through the ranking call chain. That would have required adding a parameter to `collectCandidates`, `findTopModels`, and `findBestModel` — all three already have five-plus parameters and roughly 30 call sites across `recommend.go` and `recommend_test.go`, none of which need a `UsageIndex` for anything other than this one flatRate-denominator computation. Attaching the resolved value directly to `EnrichedModel` instead mirrors this exact file's own pre-existing, already-established pattern for the identical kind of problem: `ReferenceInputPerM`/`ReferenceOutputPerM` are resolved once (`applyReferencePricing`) and attached to `EnrichedModel` rather than threading a `ReferencePricer` through the ranking chain. Every consumer (`hasAnyRankingSignal`, `classifyDenomClasses`, `buildReason`'s freshness branch) reads the attached field directly — zero new parameters on any ranking function. `MeasuredBurnPerRequest` is populated ONLY from `UsageIndex.BurnPerRequest` (exact-measured only, never a provider average), matching that method's own pre-existing "own measurement or nothing" policy recorded in Phase 1a's deviation notes.

**Cross-class ranking (`crossClassRank`) only wraps the weighted-role branch of `findTopModels`, not the empty-weights (`len(role.Weights) == 0`) price-minimizing branch.** That branch sorts by raw `price` ascending (never a ratio), so a flat-rate candidate's `price == 0` already sorts it first — correctly and for the right reason (a $0 request is genuinely the cheapest) — with no incommensurable-ratio problem to solve. Introducing class partitioning there would be unmotivated complexity with no behavior to fix.

**"Cuota no publicada" (Spanish) is the literal user-facing string, not the English "quota not published" from the spec's requirement text.** Every other string `buildReason` emits is Spanish (this function's pre-existing, established convention for all its output, matching the Language Domain Contract's rule that public/contextual comments and copy follow the target context's language — here, the application's existing end-user language). The spec's ADDED Requirement text states the requirement in English shorthand; it is not read as mandating the literal English string appear in a Spanish-language UI surface.

**`buildReason`'s freshness branch reads `MeasuredShapeSource` directly rather than adding a new field to `scoredModel`.** `scoredModel.model` already carries the full `EnrichedModel`, so `best.model.MeasuredShapeSource` is available with no new field, mirroring the same "attach to EnrichedModel, read from `.model`" pattern used for the burn bridge above.

## Phase 4: Subscription Inventory & Wizard (PR 4)

- [x] 4.1 [RED] `internal/api/inventory_test.go`: `TestParseProvidersOutput` — four credentials parsed with name+authKind; trailing `"4 credentials"` footer ignored, not counted as malformed (subscription-inventory spec, Requirement: Providers List Parsing).
- [x] 4.2 [RED] `TestParseProvidersOutput_MalformedLineDropped` — one non-matching line dropped individually; remaining entries parse.
- [x] 4.3 [GREEN] `internal/api/inventory.go`: implement `Subscription{ProviderID, DisplayName, AuthKind}` + `parseProvidersOutput(raw []byte) ([]Subscription, error)`.
- [x] 4.4 Add fixture `internal/api/testdata/gentle_ai_mock_providers.txt` — `OpenAI (oauth)`, `Kimi For Coding (api)`, `OpenCode Go (api)`, `GitHub Copilot (oauth)`, `4 credentials` footer.
- [x] 4.5 [RED] `TestExecInventoryReader_Caching` — repeated calls within the freshness window invoke the subprocess at most once (spec Requirement: Caching).
- [x] 4.6 [RED] `TestExecInventoryReader_UnavailableFallsBackToLegacyScalar` — absent/erroring/zero-credential CLI warns once, caller receives legacy `go|zen|both` behavior (spec Requirement: Non-Fatal Failure Posture).
- [x] 4.7 [GREEN] `internal/api/inventory.go`: implement `SubscriptionInventory` interface, `execInventoryReader` (TTL/single-flight mirroring `execDiscoverer`, `discover.go:209-283`), `noopInventoryReader{}` under `testing.Testing()`, `Client.inventoryReader()` resolver.
- [x] 4.8 `go test ./internal/api/... -run 'TestParseProvidersOutput|TestExecInventoryReader' -v` green.
- [x] 4.9 [RED] `cmd/somm/setup_test.go`: `TestSetup_TierScreenReplacedByDiscovery` — with 4 discovered providers, `somm setup` skips the blocking go/zen prompt and persists all four identifiers (setup-wizard spec, MODIFIED Requirement: Tier Capture, Scenario "Discovery replaces the blocking question").
- [x] 4.10 [RED] `TestSetup_DiscoveryRerunsWithoutForce` — a newly configured provider is added to `SOMM_OC_TIER` on a plain re-run, without `--force` (spec Scenario "Discovery re-runs on every setup call, without --force").
- [x] 4.11 [RED] `TestSetup_DiscoveryUnavailableFallsBackToLegacyPrompt` — CLI absent/zero providers shows the legacy go/zen prompt, once-only, `--force`-gated (spec Scenario "Discovery unavailable falls back to the legacy prompt, once-only").
- [x] 4.12 [GREEN] `cmd/somm/setup.go`: replace `existingTier`/`skipTierScreen` gating (`setup.go:104-108, 161-176`) with a subscription-inventory call; on success, skip `scrTier` and persist the discovered set every run; on failure, keep the existing once-only go/zen gate.
- [x] 4.13 [GREEN] `cmd/somm/tui.go`: `scrTier`/`updateTier`/`viewTier` (`tui.go:38-39, 621-656, 812-816`) stay as the fallback screen only — no removal.
- [x] 4.14 [RED] `TestSaveEnvFile_PersistsDiscoveredSetNotScalar` — `.env` gets `SOMM_OC_TIER=opencode-go,openai,kimi-for-coding,github-copilot` (setup-wizard spec, MODIFIED Requirement: Persistence, Scenario "Save writes the discovered subscription set, not a single scalar").
- [x] 4.15 [GREEN] `cmd/somm/setup.go` `saveEnvFile` (`setup.go:202-204`): join the discovered identifier slice with commas for `SOMM_OC_TIER`.
- [x] 4.16 `go test ./cmd/somm/... -run 'TestSetup|TestSaveEnvFile' -v` green.

### Phase 4 — implementation notes

- Provider identifiers are derived by lowercasing display names and replacing runs of non-alphanumeric characters with hyphens, producing `openai`, `kimi-for-coding`, `opencode-go`, and `github-copilot` for the fixture credentials.
- `execInventoryReader` mirrors the existing discovery seam with a five-minute success cache, sixty-second failure cache, single-flight calls, bounded subprocess output, timeout, and `SOMM_INVENTORY=off`; setup receives an error/empty result and retains the legacy scalar prompt.
- The setup state machine keeps `scrTier`, `updateTier`, and `viewTier` intact as the unavailable-inventory fallback. Successful discovery bypasses that screen on every setup flow and joins identifiers before the existing `saveEnvFile` path.
- The persistence assertion was already supported by the existing string-based `.env` writer; a new `joinSubscriptionIDs` RED/GREEN cycle proves the newly introduced slice-to-comma transformation used by discovery.

## Phase 5: Contract Opening (PR 5)

- [x] 5.1 [RED] `internal/profile/resolve_test.go`: `TestTierCurrency_MultiValueNoFatalError` — `SOMM_OC_TIER=opencode-go,openai` resolves without "unrecognized SOMM_OC_TIER value" (setup-wizard spec, Persistence Scenario "Multi-value tier resolves without a fatal error"; design D-G row 4).
- [x] 5.2 [RED] `TestTierCurrency_UnavailableInventoryFallsBackToScalarGate` — when inventory is unavailable, exactly `""`/`"go"`/`"zen"` are accepted and others rejected, preserving `cmd/somm/main_test.go:95-131`'s fail-loud assertion (design D-G row 3).
- [x] 5.3 [GREEN] `internal/profile/resolve.go` `TierCurrency` (`resolve.go:38-47`): accept a comma-separated list; validate each token against the discovered inventory when available, else fall back to the `""/go/zen` gate.
- [x] 5.4 [RED] `TestListModelsSchema_AcceptsDiscoveredIdentifier` — `subscription: "openai"` succeeds, not rejected as an invalid enum (subscription-inventory spec, MODIFIED Requirement: Open Subscription Domain, Scenario "A discovered identifier outside go/zen/both is accepted").
- [x] 5.5 [GREEN] `cmd/somm/main.go:327`: remove the `enum` constraint from `listModelsSchema`, keep `type: string` + `default: "both"`, document accepted values in `description`.
- [x] 5.6 [RED] `TestBuildModelSummary_BySubscriptionSupersetKeys` — `bySubscription` always has `go`/`zen`/`both` present plus one key per discovered provider (spec Scenario "bySubscription reports counts for discovered identifiers").
- [x] 5.7 [GREEN] `cmd/somm/main.go` `buildModelSummary` (`main.go:400-406`): extend the `bySubscription` map with one entry per discovered provider identifier, keeping `go`/`zen`/`both` always present.
- [x] 5.8 `go build ./... && go test ./... -v` full regression across all 7 slices; confirm every item in proposal.md's Success Criteria.

### Phase 5 — implementation notes

- `TierCurrency` accepts optional discovered provider identifiers from the caller; without a non-empty inventory it preserves the legacy `""`/`go`/`zen` gate. Comma-separated values are trimmed and compared case-insensitively, while unknown identifiers remain fatal.
- `run` obtains the cached subscription inventory before resolving `SOMM_OC_TIER` and passes its provider IDs through both tier validation and profile resolution. Inventory errors remain non-fatal and therefore retain the legacy gate.
- `listModelsSchema` is an open string contract with `both` as the default, and `bySubscription` keeps the legacy keys while adding discovered provider IDs from either `ProviderID` or widened `Subscription` values.
- Focused PR5 tests, `go build ./...`, and `go vet ./...` pass. `go test ./... -short` passes; the normal non-short full suite still has the pre-existing `internal/api.TestExecDiscoverer_RealCLI` failure because the installed `opencode` exits with status 1, unrelated to Phase 5.
