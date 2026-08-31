# Exploration: first-class-subscriptions

**Change**: first-class-subscriptions
**Phase**: sdd-explore
**Artifact store**: hybrid (Engram topic key `sdd/first-class-subscriptions/explore`)
**Status**: partial — see Persistence Note

## Problem

somm recognizes only the OpenCode Go/Zen subscription pair. The reporting user holds four
paid or entitled plans: OpenCode Go (paid), OpenCode Zen (free tier only), OpenAI Plus
(USD 20/month), and Kimi for Coding (USD 39/month). The two non-OpenCode plans are
discovered by the local CLI but can never win a role, because flat-rate plans report a
zero per-token price and are dropped before ranking.

The user's stated purpose for the quota denominator is to pick the best quality-per-quota
model in order to avoid exhausting a plan's request allowance — not as a ranking
refinement, but as the product's core function.

## Current State: five closure points

The subscription domain is closed to `go|zen|both` at five independent points. There is no
central enum; the domain is held together only by literal-comparison convention.

1. `internal/api/models.go:103` — `EnrichedModel.Subscription string`, a plain string.
2. `cmd/somm/tui.go:626` — `m.tiers = []string{"go", "zen"}`.
3. `internal/profile/resolve.go:38-47` — `TierCurrency` switch, fatal on any other value.
4. `internal/api/api.go` — `ListModels(subscription string, ...)` gates only the OC Go/Zen
   HTTP fetch. CLI discovery (`c.discoverer().Discover`) is unconditional and is NOT gated
   by this domain.
5. `cmd/somm/main.go:304-326` — the `list_available_models` MCP tool input schema
   hard-codes the enum `go`, `zen`, `both`; `buildModelSummary` and `countBySubscription`
   (`main.go:362-421`) report a `bySubscription` breakdown restricted to the same three
   values. This closes the domain at the MCP tool-contract boundary.

Point 5 was not identified in the initial diagnosis and is a public contract surface.

## Confirmed findings

- `internal/api/recommend.go:718` — the zero-price gate drops every zero-priced model at
  the first gate of `collectCandidates`.
- `internal/api/referenceprice.go:16-21` — reference pricing is documented as
  informational-only by explicit design and must never feed ranking.
- `internal/profile/plans/opencode-zen-go.yaml` — a single hand-curated plan table with no
  refresh mechanism.
- Nothing reads `opencode.json` for subscription or provider information; it is read only
  for the somm MCP entry.

## Correction to the initial diagnosis

`internal/api/export.go` and `internal/api/compare.go` do NOT reference `Subscription`
(verified: zero matches in both files). They operate on `Recommendation`, `ExportResult`,
and `ConfigChange`, none of which carry `Subscription`. The real serialization boundary is
the `json:"subscription"` tag on `EnrichedModel`, flowing through `list_available_models`
only.

## Blast radius

| Location | Surface |
| --- | --- |
| `internal/api/api.go:190-280` | `ListModels` fetch-gating and the `both` dedupe merge |
| `internal/api/recommend.go:522-555` | `matchesProviderScope` |
| `internal/api/recommend.go:718` | zero-price candidate gate |
| `internal/api/recommend.go:822-855` | `resolveQuotaDenominators` |
| `internal/api/recommend.go:969-1046` | `buildReason` subscription-label switch |
| `internal/api/validate.go:112-132` | `providerValidationStatus` |
| `cmd/somm/main.go:304-421` | MCP tool schema and `bySubscription` output |
| `cmd/somm/tui.go:612-666`, `cmd/somm/setup.go:161-200` | tier capture and persistence |
| `internal/profile/resolve.go:38-82` | `TierCurrency`, `ApplyTierCurrency`, `ResolveWithTier` |
| `api_test.go`, `match_test.go`, `recommend_test.go`, `validate_test.go` | ~30 literal `Subscription` assertions |

`internal/profile/profile.go:82-100` — `Selection.Providers` plus `matchesProviderScope` is
an existing, generic provider-token extension point. Prefer reusing it over introducing a
parallel mechanism.

## SOMM_OC_TIER end-to-end

Wizard (`tui.go:649-666`) to `.env` via `saveEnvFile` (`setup.go:204`), then `existingTier`
scan (`setup.go:168-180`, returns the first match only), then `main.go:257-260`
(`profile.TierCurrency`, fatal on mismatch), then `ResolveWithTier` and
`ApplyTierCurrency` (`resolve.go:55-82`).

All five steps assume a single scalar. Any multi-value persistence format must change all
five in lockstep.

## Central finding: quota data availability

**No local artifact carries quota or window data for any plan, OpenCode included.**

- `discoverRecord` (`internal/api/discover.go:66-72`) carries only the cost input, output
  and cache fields plus the context limit.
- `referenceCatalog` (`internal/api/referenceprice.go:45-58`) is the same per-token shape.
- `opencode.json` has no plan or quota section that somm reads.
- The `opencode-zen-go.yaml` header states its data is hand-transcribed from OpenCode's
  published documentation (`openspec/changes/live-quota-derivation/reference-data.md`),
  not derived from any API response.

Automatic quota parity with OpenCode Go is therefore NOT implementable for OpenAI or Kimi
from anything somm can already reach. This is a hard feasibility constraint on the chosen
direction, not a design preference.

## Approaches considered

### 1. Per-plan curated tables (mirroring `opencode-zen-go.yaml`)

- Pros: reuses existing machinery unchanged.
- Cons: does not scale; no refresh mechanism; may be impossible if Kimi and OpenAI do not
  publish equivalent per-model documentation.
- Effort: High.

### 2. User-declared quota captured in the wizard or profile YAML — RECOMMENDED

- Pros: works for any plan; keeps the existing saturation math; honest about being
  self-reported.
- Cons: many flat-rate plans have no single documented quota number; the user must know
  and correctly report it.
- Effort: Medium.

### 3. Degraded rankable-but-unquantified tier via the existing price/P_min fallback

- Pros: reuses the already-specified fallback bridge; no new curation or user question.
- Cons: the formula degenerates for a literal zero price and needs new tie-break semantics
  to avoid an always-win or always-lose outcome.
- Effort: Low-Medium. Best used as a complement to approach 2, not a replacement.

**Recommendation**: approach 2, with approach 3 as the explicit fallback for subscriptions
the user does not characterize. Automatic quota parity must not be presented as solved.

## Spec impact and collisions

- `openspec/specs/setup-wizard/` — the Tier Capture requirement is the direct MODIFIED
  target. Its Provider Selection requirement is already stale against code
  (`defaultProviders()` no longer lists OpenCode; discovery replaced it). That drift is
  pre-existing and unrelated to this change, but should be flagged separately.
- `openspec/specs/plan-quota-currency/` — the committed spec.md is stale against code. It
  still describes `requests_per_5h` and `measured_at` directly, while `plans.go` already
  implements the Shape/TierUSD/Multiplier/CuratedAt model from `live-quota-derivation`.
  Any new delta must target current code, not the stale text.
- `openspec/changes/agnostic-role-profiles/` (43/43 tasks, unarchived) — no functional
  overlap; its content is already absorbed by later archived changes. Its
  `verify-report.md` contains placeholder stub text and must not be trusted as real
  verification evidence.
- `openspec/changes/live-quota-derivation/` (34/34 tasks, unarchived) — HIGH overlap. It
  owns the exact quota machinery this change depends on, and its spec delta is unmerged.
  Recommend archiving it before or alongside this change's `plan-quota-currency` delta.

## Risks

1. Quota-data unavailability for OpenAI and Kimi is a hard feasibility constraint, not a
   deferrable decision.
2. The `Subscription` blast radius spans five or more files and roughly 30 test
   assertions, with no central enum to change.
3. The `list_available_models` MCP tool schema is a closed public contract surface.
4. The unarchived state of `live-quota-derivation` means the committed
   `plan-quota-currency` spec is currently wrong.
5. The `buildReason` subscription-label switch defaults unmatched cases to the Zen label,
   a latent mislabeling bug independent of this change.

## Curated table drift versus the published OpenCode Go plan

This section addresses the user's originally reported symptom: the models somm shows do
not match the table the OpenCode Go plan publishes. All line numbers cite
`internal/profile/plans/opencode-zen-go.yaml`.

### Reconciliation

| Published (Go plan) | YAML entry | Verdict |
| --- | --- | --- |
| Kimi K3 — 110 req/5h | `kimi-k3` (51-54, tier 15) | Genuine match |
| Grok 4.6 — 169 | `grok-4.5` (31-34, tier 15) | **Version drift** — a live model reporting `grok-4.6` will not match this key |
| Hy4 preview — 1350 | none | **Missing** — no `hy4*` key in the file |
| GPT 5.6 Luna — 2050 | `gpt-5.6-luna` (35-38, tier 15) | Genuine match |
| GLM-5.3-Flash — 3160 (2x usage) | `glm-5.3` (39-42, tier 15, no multiplier) | **Variant mismatch plus multiplier mismatch** |
| MiniMax M3 — 3200 | `minimax-m3` (71-74, tier 60) | Genuine match |
| Qwen3.7 Plus — 4300 | `qwen3.7-plus` (91-94, tier 60) | Genuine match |
| Hy3 — 4300 | `hy3` (111-115, tier 60, multiplier 8) | Match on the base (1x) figure |
| Qwen3.8 Flash — 5400 | `qwen3.8-max` (83-86, tier 15) | **Likely variant swap** — Max to Flash is a tier change, not a relabel |
| DeepSeek V4 Flash — 7600 | `deepseek-v4-flash` (103-106, tier 30) | Genuine match |
| LongCat-2.0 — 11400 | none | **Missing** — no `longcat*` key in the file |
| MiMo-V2.5 — 30100 | `mimo-v2.5` (63-66, tier 60) | Genuine match |
| Muse Spark 1.2 Contributor — 45300 | `muse-spark-1.2-contributor` (79-82, tier 60) | Genuine match, but moot for ranking (see below) |

Ten YAML entries have no counterpart on the published thirteen-row chart: `glm-5.2`
(43-46), `glm-5.1` (47-50), `kimi-k2.7-code` (55-58), `kimi-k2.6` (59-62), `mimo-v2.5-pro`
(67-70), `minimax-m2.7` (75-78), `qwen3.7-max` (87-90), `qwen3.6-plus` (95-98),
`deepseek-v4-pro` (99-102), `deepseek-v4-flash-vision-exp` (107-110). Whether these are
retired from the Go plan or merely outside the captured chart range is not established.

### Multiplier fidelity

Only one of the 21 YAML entries carries an explicit `multiplier`: `hy3` at line 115
(`multiplier: 8`). Every other entry resolves to 1 via `plans.go:154-157`. The published
chart annotates GLM-5.3-Flash as "2x usage", while `glm-5.3` (39-42) carries no multiplier
and is therefore treated as 1x. That is a confirmed multiplier mismatch on that row.

### Ranking consequence

Under `currency: quota`, `resolveQuotaDenominators` (`internal/api/recommend.go:822-855`)
calls `plans.Table.Requests` (`internal/profile/plans/plans.go:143-161`), which performs an
**exact string-key lookup** at `plans.go:144`.

- **Grok 4.6, Hy4 preview, LongCat-2.0** — if the live model id carries the published
  name, the lookup misses and the candidate falls to the untabulated `price/P_min` bridge
  (`recommend.go:850-854`) with `hasQuota = false`. Honestly labeled, but with no quota
  protection at all. Grok 4.6 has the second-scarcest quota on the entire chart at 169
  requests per 5 hours, so this is precisely the model quota-aware ranking exists to
  protect.
- **GLM-5.3-Flash and Qwen3.8 Flash** — two sub-cases, not separable from static source
  alone. If the live id changed, the lookup misses and degrades honestly. If the live id
  stayed `glm-5.3` / `qwen3.8-max` while only the published label moved, the lookup
  **hits a stale entry**, computes a quota from the wrong shape, tier and multiplier, and
  `buildReason` (`recommend.go:1026-1030`) presents it tagged with the curation date as
  though current. **A wrong number carrying a freshness claim is the most dangerous
  outcome in this whole set** — worse than an honest gap.
- **The ten YAML-only entries** — if still priceable they rank against 2026-08-21 data with
  no visible symptom; if retired they are excluded earlier at the zero-price gate
  (`recommend.go:718`) and are inert dead data.
- **Muse Spark 1.2 Contributor** — never reaches the quota lookup; filtered upstream by the
  nil-price gate per `live-quota-derivation/design.md:52-62` (D3).

### Independent shippability

Separable from the multi-subscription redesign — it touches none of the `Subscription`,
wizard, or `SOMM_OC_TIER` surface. It is not a pure data edit, however: `plans_test.go`
carries 24 occurrences of the affected model ids and `recommend_test.go` carries 28, so
renaming, adding or removing keys requires recomputing golden values per
`reference-data.md:66-83`. No new types or logic paths are needed; the `Table`/`ModelPlan`
schema is unchanged.

**Recommended as the cheapest first chained-PR slice**, shippable ahead of the flat-rate
and multi-subscription work. An exact line estimate requires opening `plans_test.go` and
`recommend_test.go` in full during `sdd-tasks`.

### Design question this raises

OpenCode publishes exact requests-per-5h figures. `live-quota-derivation` derives that
number instead, from curated shape plus live price. Since both paths require the same
manual transcription from published documentation, whether the derivation formula still
earns its complexity is an open design decision for the proposal phase.

## IMPORTANT: this exploration analyzed HEAD, not the working tree

The exploration above was performed against committed code at `96a7540`. The working tree
carries substantial uncommitted work (10 Go files, ~442 insertions) that the user has
confirmed is their own in-progress work and asked to leave in place. **Any proposal, design,
or task breakdown MUST be written against the working tree, not against HEAD.** Several
blast-radius findings above are already stale.

### Already solved by the uncommitted work

- `internal/api/api.go` — `ListModels` no longer requires `OPENCODE_API_KEY`; a
  discovery-only catalog now works. The `ErrOCKeyMissing` preflight in `RecommendConfig` is
  gone.
- `internal/api/api.go` — `normalizeDiscoveredProviderID` no longer collapses
  `opencode-go` / `opencode-zen` into `opencode`; distinct provider identities are preserved.
- `internal/api/api.go` — `deriveDiscoveredProviderName` now carries explicit display names
  for `openai` and `kimi-for-coding`.
- `internal/api/models.go` — new `ModelRef` field plus `executableModelRef`, giving an
  executable `provider/model` reference distinct from the legacy `OCID`.
- `internal/api/recommend.go` — new `canonicalProviderID` normalizes display aliases
  ("OpenCode Go", "Kimi For Coding") to canonical provider IDs, and `matchesProviderScope`
  now uses it. `mergeProviderStatuses` makes discovery authoritative over the hardcoded
  seed statuses.
- `internal/api/export.go` — writes OpenCode's real singular `agent` key with an `agents`
  compatibility fallback, and emits `ModelRef` rather than `OCID` as the model value.
- `internal/api/recommend.go` — `resolveQuotaDenominators` now looks the quota table up by
  `slugOf(...)` instead of `.OCID`, so a namespaced CLI-discovered id resolves correctly.

### Still open — the actual remaining scope of this change

1. **The zero-price gate is UNTOUCHED.** `collectCandidates` still drops every candidate
   with `Pricing == nil || Pricing.Prompt == 0`. This remains the single reason flat-rate
   OpenAI and Kimi models can never win a role. It is the core of this change.
2. **No quota denominator exists for a flat-rate plan.** Blocked on the quota-data research
   lane; see the pending-decisions record.
3. **Subscription capture is still a `go|zen` scalar** across the wizard, `.env`
   persistence, and `TierCurrency`.
4. **The MCP tool schema enum is still closed.** `cmd/somm/main.go` still declares
   `"enum": ["go","zen","both"]`; the uncommitted work changed only the surrounding
   description text.
5. **Curated-table drift is unfixed.** The `slugOf` lookup change fixes namespacing, not
   drift: `grok-4.5` still does not match a live `grok-4.6`.

### Risk introduced by this state

The uncommitted work lives on `main` and touches the same files this change will modify.
Implementation will therefore build on top of uncommitted work with no commit boundary to
roll back to. Flagged for the user; they chose to leave the tree as is.

## Persistence Note

The `sdd-explore` executor's toolset has no Write or Edit capability, so this file could
not be created by the phase agent. The orchestrator persisted it from the phase's returned
content to satisfy the hybrid artifact-store contract. The Engram artifact
(`sdd/first-class-subscriptions/explore`) was written by the phase agent directly.
