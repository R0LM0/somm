# Design: first-class-subscriptions

Two new CLI-reader seams, both copied from `execDiscoverer`, replace curated inputs with
measured ones. Every downstream formula, honesty flag, and public field survives; only the
*construction* of the quota table and the *classification* of candidates changes.

All citations verified against the working tree (uncommitted work included), not HEAD.

## Technical Approach

| Layer | Change |
|---|---|
| New seam A | `UsageReader` → `opencode stats --models` → per-model measured token shape |
| New seam B | `SubscriptionInventory` → `opencode providers list` → configured plan set |
| `plans` | `Table` construction moves from YAML to measurement; `CostPerRequest` (`internal/profile/plans/plans.go:116-132`) and `Requests` (`plans.go:143-161`) stay **byte-for-byte unchanged** |
| `recommend` | zero-price gate split; candidates gain a denominator *class*; class winners compared on quality only |
| Contract | `Subscription` value domain widens; MCP `enum` constraint is **relaxed**, never replaced |

## Architecture Decisions

### D-A — Abbreviated magnitudes are precise enough. Do NOT read `opencode.db`.

**Choice**: parse the human table (`2.1M`, `267.0K`, `$0.7627`) as-is.
**Rejected**: reading `~/.local/share/opencode/opencode.db` directly.
**Rationale**: worst-case quantization for a 2-significant-figure value like `1.0M` is
`[0.95M, 1.05M)` = **±5%**; typical 4-figure values (`267.0K`) are ±0.02%. Message counts are
exact integers, so per-request shape inherits the same ≤5%. The error being corrected is
**180%** (2,344 measured vs 830 curated). A 5% residual is ~2 orders of magnitude smaller than
the defect. Downstream use is a *ranking denominator*: a ≤5% perturbation only reorders
candidates already within 5% of each other, where the choice is near-indifferent. Coupling somm
to an undocumented, unversioned SQLite schema — a real ongoing maintenance liability — buys
5%-vs-180%. Bad trade. **Revisit only if a downstream use becomes an absolute projection rather
than an ordering.**

### D-B — In-process TTL. No durable on-disk snapshot. (Resolves the proposal's open question.)

**Choice**: in-process TTL + single-flight, mirroring `execDiscoverer` (`discover.go:246-283`).
**Rejected**: an on-disk snapshot under the user cache dir.
**Rationale, from the process model rather than an unmeasured number**: somm's
responsiveness-critical surface is the long-lived MCP server (`registerListModels`,
`cmd/somm/main.go:340`), where an in-process TTL amortizes the scan across the entire session
**by construction**. The only path a durable snapshot would help is one-shot CLI invocations,
which the user runs interactively and waits on anyway — low marginal value. Cost asymmetry
decides the rest: somm has **zero** on-disk caching today (`httpModelCache` is
`map[string]httpCacheEntry`, `internal/api/http_cache.go:38-43`; `execDiscoverer` and
`fileReferencePricer` likewise in-process), so a snapshot is a genuinely new mechanism with new
corruption, concurrency, and stale-forever failure modes — and a stale on-disk shape carrying a
freshness claim is precisely the failure the proposal's D1 condemns. Being wrong here is cheap
and reversible: the snapshot would be a decorator behind the same `UsageReader` interface,
purely additive, touching no consumer.
**Latency mitigation instead**: start the usage read concurrently in `RecommendConfig` so its
cost is `max`, not `sum`, with `ListModels` — the same rationale `api.go:212-221` already
documents for discovery.

### D-C — Own constants, generous timeout, long TTL.

| Constant | Value | Versus discovery | Why |
|---|---|---|---|
| `statsTimeout` | 60s | `discoverTimeout` 5s (`discover.go:176`) | 2.7 GB SQLite scan; runs concurrently so it never serializes with HTTP; `exec.CommandContext` still kills and reaps |
| `statsSuccessTTL` | 6h | `discoverSuccessTTL` 5m (`discover.go:187`) | 30-day aggregates move by <0.2% per request; 5m is pure waste |
| `statsFailureTTL` | 60s | same as `discoverFailureTTL` (`discover.go:188`) | unchanged rationale |
| `statsMaxStdout` | 1 MiB | 8 MiB (`discover.go:180`) | a text table is ~20 KB; tighter bound, same guard |
| `statsDisabledEnv` | `SOMM_USAGE=off` | `SOMM_DISCOVERY` (`discover.go:196`) | rollback kill switch, restores curated derivation |

### D-D — Measurement replaces the table's *inputs*, not its arithmetic.

**Choice**: `Table.WithMeasuredShapes(...)` returns a **new** `Table` whose `Models` map is built
from measured shapes. `CostPerRequest` and `Requests` are not edited at all — same lookup, same
formula, same `ok` semantics, so `hasQuota` keeps its documented meaning (`recommend.go:272-275`).
**Rejected**: adding a `Shape` parameter to `CostPerRequest`/`Requests` (edits the exact
arithmetic proposal D2 protects); mutating the embedded singleton (global state).
**Key-space fix**: the derived map is keyed by executable ref (`providerID/slug`,
`internal/api/models.go:117`), not bare slug, so `openai/gpt-5.6` and `opencode-go/gpt-5.6` never
collide — the collision `mergeKey` (`api.go:311-313`) already exists to prevent. This changes
**one line** at `recommend.go:895` (`slugOf(...)` → `usageKey(...)`); `resolveQuotaDenominators`
is otherwise untouched, including the `price/P_min` bridge at `recommend.go:906-912`.

### D-E — Removing the zero-price gate is safe; ranking flat-rate models is the real work.

Verified fact that de-risks slice 3: `qualityPriceRatio` returns **0** when the denominator is
`<= 0` (`recommend.go:691-697`). So a zero-price candidate admitted today would **always rank
last**, not divide by zero and not always win. Removing the gate alone is therefore harmless but
also useless.

The gate at `recommend.go:776` serves two purposes; exactly one goes:

| Purpose | Fate |
|---|---|
| `m.Pricing == nil` — no pricing data at all | **Stays.** Genuinely unusable candidate |
| `m.Pricing.Prompt == 0` — flat-rate | **Goes.** Replaced by a denominator class |

**Denominator classes** (new `scoredModel.denomClass`, `recommend.go:280-289`):

| Class | Condition | Denominator |
|---|---|---|
| `quotaTabulated` | in derived table, positive cost | unchanged `hSat / min(rp5h/fw, hSat)` |
| `flatRate` | `price == 0` | `burnPerRequest / minBurn` within the class — a burn bridge, exactly the shape of the existing `price/P_min` bridge |
| `pricedBridge` | everything else | unchanged `price / P_min` |

`burnPerRequest` = measured `input + cached + output` tokens per request. It is a price-free
scarcity proxy, which is the only honest one available: `opencode stats` reports `Cost $0.0000`
for these models, and reference pricing must never feed ranking
(`internal/api/referenceprice.go:19-21`).

**Cross-class comparison** — the constraint "never a cross-plan quota score" forbids comparing a
token burn against a dollar. So: rank **within** each class using the existing comparators
(`sortByValue`/`sortByQuality`, unchanged), then compare only the class winners on the one
commensurable axis — benchmark quality (`qraw`/`qnorm`) — with a stated tiebreak precedence
`flatRate > quotaTabulated > pricedBridge` (at equal quality a flat request has zero marginal
cost and burns no metered budget). No fabricated cross-class number exists anywhere.
`denominatorOf` (`recommend.go:645-650`) returns the class denominator under **both** currencies
so a flat candidate is never scored against a literal `0`.

### D-F — Cold start averages inside the usage index, not in `plans` or `recommend`.

`UsageIndex.Shape(ref)` returns `(Shape, ShapeSource, ok)`:

| Case | `ShapeSource` | `hasQuota` | Reason label |
|---|---|---|---|
| exact ref measured | `Measured` | `true` | "medido: N mensajes / 30d" |
| provider has other measured models | `ProviderAverage` | `true` | "estimado (promedio del proveedor)" — never presented as measured |
| provider has none | — (`ok=false`) | `false` | existing `price/P_min` bridge text |
| flat-rate, no published ceiling | — | `false` | **new** "cuota no publicada" — never a projected count |

`hasQuota` semantics are unchanged: the averaged path *is* the tabulated formula. Honesty is
carried by the new `shapeSource` field, which is additive.
**`buildReason` correction**: for a measured or averaged shape the freshness claim must be the
measurement window, **not** `plansTable.CuratedAt` (`recommend.go:1086`). Attributing a measured
shape to a curation date is exactly the "wrong number carrying a freshness claim" the proposal
rejects. `CuratedAt` now describes only the ceiling and multipliers and is cited only as such.

### D-G — The MCP contract is *relaxed*, never replaced.

| Surface | Migration |
|---|---|
| `listModelsSchema` `enum` (`cmd/somm/main.go:327`) | **Removed**, `type: string` + `default: "both"` kept, accepted values documented in `description`. Removing a constraint is strictly backward compatible; every existing caller value stays valid. A static enum cannot enumerate a host-dependent inventory, and an enum the server accepts values outside of is a lie |
| `bySubscription` (`main.go:402-405`) | Superset: `go`/`zen`/`both` keys **always present** (never a missing key for existing consumers) plus one key per discovered provider |
| `EnrichedModel.Subscription` (`models.go:104`) | Stays `string`. Only the value domain widens. No type change, no JSON break |
| `TierCurrency` (`internal/profile/resolve.go:38-47`) | Validates against the discovered inventory; when inventory is unavailable (D4) falls back to accepting exactly `""`/`go`/`zen` and rejecting others, preserving the fail-loud behavior `cmd/somm/main_test.go:95-131` asserts |
| `SOMM_OC_TIER` | Comma-separated list; a single legacy value stays valid, so existing `.env` files keep working |

## Data Flow

    RecommendConfig (recommend.go:295)
      ├─go─→ UsageReader.Read ──→ UsageIndex ──┐   (concurrent: max, not sum)
      └────→ ListModels (api.go:191)           │
               ├─ fetchOC ─┐                   │
               ├─ Discover ┤ (existing WaitGroup)
               └─ merge → applyReferencePricing → enrichWithOpenRouter
                              │                │
                              ▼                ▼
                        collectCandidates ← plans.Table.WithMeasuredShapes
                              │                (YAML ceiling + measured shape)
                    ┌─────────┴─────────┐
              class partition      resolveQuotaDenominators (1 line changed)
                    └─────────┬─────────┘
                     cross-class winner (quality only) → buildReason / breakdown

## Interfaces / Contracts

```go
// internal/api/usage.go — mirrors ProviderDiscoverer (discover.go:36) exactly.
type ModelUsage struct {
    ProviderID, Slug string  // ref == ProviderID + "/" + Slug
    Messages         float64
    InputTokens, OutputTokens, CacheRead, CacheWrite float64
    CostUSD          float64 // 0 for flat-rate plans — not a missing value
}
type UsageReader interface{ Read(ctx context.Context) ([]ModelUsage, error) }

type ShapeSource int // ShapeMeasured | ShapeProviderAverage
type UsageIndex map[string]ModelUsage
func (ix UsageIndex) Shape(ref string) (plans.Shape, ShapeSource, bool)
func (ix UsageIndex) BurnPerRequest(ref string) (float64, bool)

// internal/api/inventory.go
type Subscription struct{ ProviderID, DisplayName, AuthKind string }
type SubscriptionInventory interface{ List(ctx context.Context) ([]Subscription, error) }

// internal/profile/plans — construction changes; arithmetic does not.
func (t *Table) WithMeasuredShapes(shapes map[string]Shape) *Table
```

`opencode-zen-go.yaml` becomes:

```yaml
plan: opencode-zen-go
curated_at: "2026-08-21"
tier_usd: 60            # per-plan ceiling (the irreducible hardcoding, accepted gap 1)
cache_read_ratio: 0.1   # price fallback only; unused when the CLI reports cost.cache.read
multipliers:            # irreducibly curated: a promotional grant is not observable
  hy3: 8
```

All 21 `shape:` blocks (`opencode-zen-go.yaml:31-115`) are deleted.

**Parse strategy** (`parseStatsOutput`): strip ANSI escapes → locate the header row → map column
*names* to indices (robust to column reordering) → split data rows on the box vertical `│` →
trim → `parseMagnitude` each cell (`$`, `,`, `K`/`M`/`B` suffixes, `-`/empty → 0). Failure
posture mirrors `parseDiscoverOutput` (`discover.go:91-128`): **per-row drop** on a malformed
record, whole-parse error only when the header is absent or the table is structurally truncated.

## Testing Strategy (strict TDD — the real CLI is never invoked from a unit test)

| Layer | What | Approach |
|---|---|---|
| Unit | `parseMagnitude`, `parseStatsOutput`, `parseProvidersOutput` | Table-driven `t.Run`; fixtures in `internal/api/testdata/` (verbatim capture + malformed / truncated / empty / ANSI / reordered-columns variants) |
| Unit | `UsageIndex.Shape` averaging + `BurnPerRequest` | Pure, table-driven; explicit measured / averaged / absent cases |
| Unit | `Table.WithMeasuredShapes` | Pure; asserts `CostPerRequest`/`Requests` outputs against hand-computed goldens |
| Unit (subprocess) | TTL, single-flight, timeout, oversize stdout, non-zero exit, `SOMM_USAGE=off` | Inject `runner func(ctx) ([]byte, error)` — the seam `execDiscoverer.runner` (`discover.go:218`) already establishes |
| Unit | class partition + cross-class winner + `buildReason` labels | Fixed `UsageIndex` fixtures; one case per class and per `ShapeSource` |
| Hermeticity | **`noopUsageReader` / `noopInventoryReader` resolved under `testing.Testing()`** | Mandatory, mirroring `noopDiscoverer` (`discover.go:396-414`) and `noopReferencePricer` (`referenceprice.go:269-288`). Without it the ~30 existing bare `Client{}` literals would shell out to the host's real CLI and become host-dependent |
| Integration | real `opencode stats` | Skipped under `testing.Short()` |

## Threat Matrix

New subprocess boundary → applicable. Rows follow this repo's established subprocess matrix
(`discover.go:171-198, 315-375`), which is the project's actual convention.

| Boundary | Applicability | Design response | Planned RED test |
|---|---|---|---|
| Binary resolution / PATH hijack | Applicable | `exec.LookPath("opencode")` only; never a shell, never a user-supplied path | Runner rejects a non-`LookPath` invocation form |
| Argument composition | Applicable | Fixed argv literals `stats --models N --days N`; **no value is ever interpolated**, including from env | Argv builder returns fixed tokens under hostile env |
| Unbounded stdout | Applicable | `io.LimitReader(·, statsMaxStdout+1)`; over-limit = malformed, never buffered in full | Oversize stdout returns non-fatal error |
| Hang / no exit | Applicable | `exec.CommandContext` with `statsTimeout`; kills and reaps | Runner blocks past deadline → bounded error |
| stderr propagation | Applicable | `truncateStderr(·, discoverMaxStderr)` reused; never logged in full | Long stderr is truncated in the logged message |
| Concurrent tool calls | Applicable | Single-flight: at most one subprocess per window | N concurrent `Read` calls spawn exactly 1 |
| Documentation-like paths | N/A | No file is classified or executed |
| Git repository selection / commit state / push state / PR commands | N/A | No VCS or PR automation in this change |

## Review budget: two slices do not fit

| Slice | Estimate | Risk | Action |
|---|---|---|---|
| 1 — usage reader | ~450 | **Medium-High** | Split if it lands over: **1a** parser + fixtures, **1b** exec/TTL/single-flight seam |
| 2 — measured shape into `plans` | **~700** | **High — does not fit** | **Must split**: **2a** `plans` package + YAML reduction + `plans_test.go` goldens (24 affected ids); **2b** `recommend` wiring + `recommend_test.go` goldens (28) |
| 3 — gate split + classes | ~300 | Medium | Fits |
| 4 — inventory + wizard | ~350 | Medium | Fits; keep `.env` format change with the wizard |
| 5 — contract opening | ~150 | Low | Fits |

## Migration / Rollout

No data migration. `SOMM_USAGE=off` and `SOMM_INVENTORY=off` restore curated-shape derivation and
the `go|zen` scalar respectively. Each slice reverts independently; slice 1 adds files only.

## D-H — The measurement window is user-configurable, defaulting to 30 days

*Added 2026-08-30, after PR 1b, by maintainer decision. Every earlier artifact wrote the command
as `opencode stats --models N --days N` and never fixed `N`; PR 1b introduced 30 and 200 as named
constants, and verification correctly flagged that as a product decision taken in code.*

The window is not an implementation detail. It decides which version of the user's own behaviour
the measured shape represents. A long window is a stable average but lags a genuine change in how
someone works; a short one tracks current behaviour but yields a noisy shape for any model with
few messages in the period — and that shape feeds the remaining-requests estimate directly.

No single value is correct for every user, so somm does not assert one. The window is read from
the environment and defaults to 30 days. The model cap stays a fixed constant: it bounds a cold-
start provider average rather than expressing a preference about the user's own history.

Rejected: hardcoding 30 (imposes an assumption about how the user works, which is the same class
of error as the curated shape table this change exists to remove) and a profile-YAML field
(the window governs a host-local measurement, not a role's ranking policy, so it does not belong
in the profile schema).

## Open Questions

- [ ] **Cross-class precedence is the weakest point in this design.** Comparing class winners on
      quality alone is honest but discards quota protection at exactly the moment classes mix.
      The intended mitigation is role-level `Selection.Providers` scoping
      (`internal/profile/profile.go:82-100`), which makes every comparison single-plan. Whether
      an unscoped role should instead *warn* rather than silently cross classes needs a product
      decision.
- [ ] `burnPerRequest` weights cached tokens equally with input tokens because no price exists to
      weight them. This overstates the burn of cache-heavy models within the flat class. No
      price-free correction is available; flagged rather than fabricated.
- [ ] `opencode stats` wall-clock is unmeasured. D-B does not depend on the number, but
      `statsTimeout = 60s` is a guess sized for safety. Slice 1 should record one cold-run
      observation.
