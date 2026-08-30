# Proposal: first-class-subscriptions

## Intent

somm exists so the user never hand-edits configuration as models rotate weekly. Today it
contradicts that: `internal/profile/plans/opencode-zen-go.yaml` hand-curates 21 model shapes,
and the subscription domain is a closed `go|zen` scalar. Two failures follow.

1. **Curated shape is measurably wrong.** For `opencode-go/mimo-v2.5` over 896 real messages,
   per request: input 2,344 measured vs 830 curated (2.8x), cache read 158,817 vs 71,500 (2.2x),
   output 298 vs 295 (1.0x). Output matching validates the shape *model*; input and cache
   running 2-3x high make `CostPerRequest` (`internal/profile/plans/plans.go:116-132`, linear in
   those counts) **overestimate** affordable requests by 2-3x — the exhaustion direction.
2. **Flat-rate plans cannot win a role.** `collectCandidates`
   (`internal/api/recommend.go:776`) drops every `Pricing.Prompt == 0` candidate. The user's
   single most-used model, `openai/gpt-5.6-luna` at 1,641 messages, is never ranked.

Two local commands supply this live. `opencode providers list` returns the real credential set
(OpenAI, Kimi For Coding, OpenCode Go, GitHub Copilot). `opencode stats --models N --days N`
returns per-request tokens and cost per executable `provider/model`. somm already shells out to
`opencode models --verbose` via `execDiscoverer` (`internal/api/discover.go:209-283`) — no new
trust boundary.

## Scope

### In Scope

- Read measured per-model consumption from `opencode stats`; feed it into quota derivation.
- Read the configured subscription set from `opencode providers list`; open the closed domain.
- Rank flat-rate models by measured cost efficiency (removes the zero-price gate).
- An explicit **"quota not published"** state for plans with no budget ceiling.
- Reduce `opencode-zen-go.yaml` to per-plan budget ceilings plus promotional multipliers.
- Open the `list_available_models` MCP enum (`cmd/somm/main.go:327`) and `bySubscription`
  (`main.go:402-405`).

### Out of Scope

- Re-curating the drifted model table (see Decision 1).
- Any cross-window or cross-plan quota conversion (see Constraints).
- Reference pricing feeding ranking — stays informational (`internal/api/referenceprice.go:16-21`).
- Detailed architecture, seam shapes, and task breakdown — `sdd-design` and `sdd-tasks`.

## Decisions

### D1 — Skip the curated-table drift fix. Do not ship it.

The drift slice (`grok-4.5` vs Grok 4.6, missing Hy4/LongCat-2.0, absent `glm-5.3` multiplier)
is **obsoleted, not merely deprioritized**. Correcting model *names* on a table whose *shape*
values are 2.8x wrong polishes the wrong number. Its most dangerous failure — a stale key hit
producing a wrong quota carrying a `curated_at` freshness claim — is eliminated by measurement,
not patched by re-curation. It costs recomputing goldens across 24 occurrences in
`plans_test.go` and 28 in `recommend_test.go`, which the measured path invalidates again
immediately. And re-curation has no shelf life: it is the exact hand-maintenance the product
exists to remove.

One residual survives: the **multiplier is not measurable.** A promotional "2x usage" grant is a
plan-level allowance, not a per-request quantity `opencode stats` can observe. It stays curated
alongside the budget ceiling. The missing `glm-5.3` multiplier errs conservative (it
*underestimates* allowance, per research finding 6), so it is not urgent — it is carried into
the reduced ceiling file, not shipped as an interim patch.

### D2 — The derivation machinery survives; its inputs are replaced.

The formula is right and the inputs are wrong. The measurement's 1.0x output match is direct
evidence that the `(input, cached, output) x price` model in `CostPerRequest`
(`plans.go:116-132`) is structurally sound. `Requests` (`plans.go:143-161`,
`multiplier * budget / cost`) is likewise correct and its direction must not be inverted.

Therefore:

| Element | Fate |
|---|---|
| `Table.CostPerRequest`, `Table.Requests` arithmetic | **Survives unchanged** |
| `ModelPlan.Shape`, `CacheReadRatio` (21 curated rows) | **Replaced** by measured shape |
| `ModelPlan.TierUSD`, `Multiplier` | **Survives as curated**, reduced to per-plan scalars |
| `opencode-zen-go.yaml` | **Shrinks** from a 21-model table to a per-plan ceiling file |
| `plans` package | **Kept.** Do not replace it |

`resolveQuotaDenominators` (`recommend.go:880-914`) keeps its `slugOf`-keyed lookup and its
`hasQuota` honesty flag unchanged.

### D3 — Caching and staleness reuse the existing conventions.

`opencode stats` reads a 2.7 GB SQLite database and took noticeable wall-clock time. Mirror
`execDiscoverer` exactly (`discover.go:209-283`): in-process TTL cache, single-flight, bounded
timeout, non-cached failures, plus an `SOMM_DISCOVERY`-style disable env
(`discover.go:196, 247-249`). Reuse the *mechanism*, not the constants:
`discoverTimeout = 5s` (`discover.go:176`) is likely too tight for this query, and
`discoverSuccessTTL = 5m` (`discover.go:187`) is wastefully short for usage history, which
churns far more slowly than prices. Own constants; values chosen in `sdd-design`.

**Uncertain:** whether an in-process TTL suffices, or a durable on-disk snapshot is needed so a
restarted MCP server does not repay the scan. Explicit design input, not decided here.

### D4 — Failure posture stays non-fatal.

Consistent with design D4 and `multi-provider-catalog` "Graceful Degradation"
(`openspec/specs/multi-provider-catalog/spec.md:25`). `opencode` absent, erroring, or empty →
warn once and continue. Missing stats degrade a candidate to the cold-start fallback (D5); they
never abort a recommendation and never fabricate a number. Missing `providers list` falls back
to today's scalar behavior.

### D5 — Cold start: provider-averaged measured shape, then the existing bridge.

For a model the user has never run, use a shape averaged across that provider's other measured
models; if the provider has no measured models at all, fall through to the already-specified
untabulated `price/P_min` bridge (`recommend.go:906-912`;
`openspec/specs/plan-quota-currency/spec.md:71`).

**Why averaging beats the bridge as first choice:** the curated table's error was not random per
model. Output matched at 1.0x while input and cache were *uniformly* 2.8x/2.2x high. That
uniformity is a property of how this user works — long context, heavy cache reuse — not of
`mimo-v2.5`. A provider-averaged shape transfers exactly that user-specific signal, which is the
signal curation structurally cannot carry. The bridge stays terminal because it is already
specified and already sets `hasQuota = false`, so it is honestly labeled. No third mechanism.

An averaged shape is an estimate and MUST be labeled distinctly from a measurement, so
`buildReason` never presents it with measured authority.

## Accepted gaps — stated plainly

| # | Gap | Consequence |
|---|---|---|
| 1 | **The plan budget ceiling stays hardcoded.** OpenCode Go publishes $12/5h, $30/week, $60/month in docs only. OpenAI Plus and Kimi "Allegretto" ($39) publish no numeric quota at all — confirmed absence, not a research failure. | One scalar set per plan instead of a 21-model table. A far smaller surface, but still hardcoded. This proposal does not claim to eliminate hardcoding, only to reduce it to the irreducible. |
| 2 | **Flat plans can be ranked but not projected.** | Measured cost-per-request orders OpenAI and Kimi models by real efficiency. It does not support "you have N requests left." Those plans surface an explicit "quota not published" state. Never substitute a third-party estimate. |
| 3 | **Never-run models have no history.** | Resolved by D5. |

## Constraints

- **Cross-window normalization is provably invalid.** $12/5h extrapolated linearly implies
  ~$403/week against a published $30 cap — about 7%. Never convert a quota between windows by
  multiplication; never display a cross-plan quota score.
- **Multiplier direction is already correct** (`plans.go:143-161`). Do not invert it.
- Rank only *within* a subscription, using that provider's own unit and window untouched.

## Capabilities

### New Capabilities

- `measured-usage-shape`: reading per-model measured consumption from the local `opencode` CLI —
  parse, cache, staleness, cold-start fallback, and failure posture.
- `subscription-inventory`: discovering the host's configured subscription set from the local
  CLI, replacing the closed `go|zen|both` domain.

### Modified Capabilities

- `plan-quota-currency`: cost-per-request derives from measured shape, not curated shape; the
  embedded table reduces to per-plan budget ceilings; adds the "quota not published" state.
- `multi-provider-catalog`: "Zero-Price Discovered Models Are Excluded With a Distinguishable
  Reason" (`spec.md:86`) must change — flat-rate models become rankable.
- `setup-wizard`: "Tier Capture" (`spec.md:51`) is replaced by inventory-derived subscriptions;
  "Persistence" (`spec.md:83`) changes because `SOMM_OC_TIER` stops being a scalar.

## Approach

Replace curated inputs with measured ones behind two new CLI-reader seams modelled on
`ProviderDiscoverer` (`discover.go:36`), keeping every downstream formula and honesty flag
intact. The subscription domain opens to whatever the host actually has configured.

### Chained PR slices (400-line review budget)

| # | Slice | Rationale |
|---|---|---|
| **1** | **`opencode stats` reader** — new seam, parser, TTL/single-flight, failure posture, table-driven tests. No consumer yet. | **First and justified**: every other slice depends on it; it is pure addition with zero regression surface and zero golden churn; and it is the cheapest kill-switch — if measured shape proves unreadable, the change stops here having cost one reviewable PR. |
| 2 | Measured shape feeds `plans` derivation; `opencode-zen-go.yaml` reduced to ceilings. | Golden recomputation is concentrated here, isolated from new I/O. |
| 3 | Zero-price gate removed; flat-rate ranking; "quota not published" state. | Delivers the user's core blocker. |
| 4 | `opencode providers list` inventory; wizard tier question replaced. | Independent of ranking math. |
| 5 | `Subscription` domain and the `list_available_models` MCP schema opened. | Public contract surface; last and alone. |

## Affected Areas

| Area | Impact | Description |
|---|---|---|
| `internal/api/` (new usage reader) | New | `opencode stats` seam, parse, cache |
| `internal/api/` (new inventory reader) | New | `opencode providers list` seam |
| `internal/api/recommend.go:776` | Modified | Zero-price gate removed |
| `internal/api/recommend.go:880-914` | Modified | Measured shape feeds the denominator |
| `internal/profile/plans/plans.go` | Modified | Shape becomes an injected input |
| `internal/profile/plans/opencode-zen-go.yaml` | Modified | Reduced to per-plan ceilings |
| `internal/profile/resolve.go:38-47` | Modified | `TierCurrency` generalized |
| `cmd/somm/main.go:327, 402-405` | Modified | MCP enum and breakdown opened |
| `cmd/somm/tui.go`, `cmd/somm/setup.go` | Modified | Tier capture replaced |

## Risks

| Risk | Likelihood | Mitigation |
|---|---|---|
| `opencode stats` wall-clock cost degrades MCP responsiveness | High | D3 caching; timeout/TTL sized in design; durable snapshot as an option |
| Uncommitted working-tree work (~442 lines, 10 files) has no commit boundary to roll back to | High | Flagged; user chose to keep it. Slice 1 touches no existing file |
| Measured shape is user-specific, so goldens become host-dependent | Medium | Tests inject fixed fixtures; never invoke the real CLI in unit tests |
| Stats output format is unversioned and may change | Medium | Per-entry drop on malformed records, mirroring `parseDiscoverOutput` (`discover.go:91-128`) |
| `hSat = 200.0` (`recommend.go:22`) was calibrated on OpenCode magnitudes | Medium | Flat plans take the no-projection path, so they never reach saturation math |
| MCP enum change breaks existing tool consumers | Low | Slice 5 alone; superset, not replacement |

## Rollback Plan

Each slice is an independent revert. Slice 1 adds files only. Slices 2-3 are guarded by an
`SOMM_DISCOVERY`-style env kill switch that restores curated-shape derivation. Slices 4-5 revert
to the `go|zen` scalar. No data migration; no persisted state changes shape irreversibly.

## Dependencies

- A local `opencode` CLI supporting `providers list` and `stats --models --days`. Absence is
  non-fatal by D4.
- `openspec/changes/live-quota-derivation/` was archived this session;
  `openspec/specs/plan-quota-currency/spec.md` now reflects shipped code and is the correct
  delta target.

## Success Criteria

- [ ] Quota derivation for a measured model uses that model's measured shape, not curated shape.
- [ ] `openai/gpt-5.6-luna` and `kimi-for-coding/*` are ranked rather than dropped.
- [ ] Plans with no published ceiling report "quota not published" and never a projected count.
- [ ] `opencode-zen-go.yaml` carries no per-model token shapes.
- [ ] `opencode` absent or failing yields a warning and a complete recommendation.
- [ ] No cross-window or cross-plan quota conversion exists anywhere in the code.
- [ ] Each shipped slice is under 400 changed lines.
