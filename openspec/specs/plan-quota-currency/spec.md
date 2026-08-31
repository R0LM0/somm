# Plan Quota Currency Specification

## Purpose

Define the embedded OpenCode plan quota table, its staleness surfacing, the bounded
per-role frequency weighting, and the `quota` currency denominator consumed by
`weighted-scoring`. The denominator is a saturating **affordability factor**, not a raw
quota-derived value: an unbounded formula is provably order-preserving for `frequency` and
never changes a role's winner (see Requirement: Frequency Weighting), so the factor MUST be
capped at a fixed saturation constant to actually influence ranking.

## Requirements

### Requirement: Embedded Quota Table

The system MUST embed a curated table (mirroring the `presets/` embed pattern) mapping each
subscription **plan** to an included-usage budget ceiling (`tier_usd`), an optional promotional
**multiplier** (default `1`), and a single curation date for the table. It MUST be loadable with
no network/filesystem access outside the binary. The table MUST NOT store a final
requests-per-window number, and MUST NOT store a per-model token **shape**; shape now comes from
`measured-usage-shape` (measured, provider-averaged estimate, or absent) as an external input to
cost-per-request, never from this table.
(Previously: mapped each OpenCode Go `ocId` to a curated per-request shape, cache-read ratio,
tier, and multiplier — a 21-row per-model table.)

#### Scenario: Table resolves a known plan's ceiling

- GIVEN the table has an OpenCode Go entry with `tier_usd: $15` for the included-usage tier, no
  multiplier
- WHEN queried for that plan
- THEN it MUST return the tier ceiling, with multiplier defaulting to `1`

#### Scenario: Table omits a plan with no published ceiling

- GIVEN a plan (e.g. OpenAI Plus, Kimi Allegretto) absent from the table
- WHEN queried
- THEN it MUST report "not found," feeding the new Quota Not Published State — never a
  zero/default ceiling

#### Scenario: Multiplier scales window budget — unchanged arithmetic

- GIVEN a plan with `tier_usd: $60`, multiplier `8`, and a measured shape yielding
  `cost_per_request ≈ $0.0027898`
- WHEN the window quota is resolved
- THEN `effective_budget = $480`, `quota ≈ 172,058` — `Table.Requests` arithmetic
  (`plans.go:143-161`) is unchanged; only the shape input's source changed

### Requirement: Frequency Weighting

The system MUST compute each candidate's quota denominator as
`denominator = H_sat / min(requests_per_5h / frequency_weight(role), H_sat)`, where
`H_sat = 200` is a fixed saturation constant and `frequency_weight` maps the role's
effective `frequency` to a fixed multiplier: `high -> 4`, `medium -> 1`, `low -> 0.25`. The
ranking key remains `Qraw / denominator` (weighted-scoring, Requirement:
Currency-Selected Denominator). The saturation cap is load-bearing: without it,
`frequency_weight` is a per-role constant that cancels out of every `Qraw / denominator`
comparison and never changes the winner within that role — `H_sat` is what makes
`frequency` structurally able to invert a ranking.

#### Scenario: Higher frequency weight favors quota-abundant models

- GIVEN premium candidate P (`Qraw=80, requests_per_5h=110`) and cheap-abundant candidate C
  (`Qraw=50, requests_per_5h=45300`), both under `currency: quota`
- WHEN ranked for a `frequency: high` role (`frequency_weight=4`)
- THEN `denominator_P = 200 / min(110/4, 200) = 200/27.5 = 7.27`, ranking key
  `80/7.27 = 11.00`; `denominator_C = 200 / min(45300/4, 200) = 200/200 = 1.0`, ranking key
  `50/1.0 = 50.00`; C MUST win
- WHEN the same two candidates are ranked for a `frequency: low` role
  (`frequency_weight=0.25`)
- THEN `denominator_P = 200 / min(110/0.25, 200) = 200/200 = 1.0`, ranking key
  `80/1.0 = 80.00`; `denominator_C = 200 / min(45300/0.25, 200) = 200/200 = 1.0`, ranking key
  `50/1.0 = 50.00`; P MUST win, inverting the `high`-frequency winner

### Requirement: Fallback for Untabulated Models

When a candidate's `ocId` is absent from the table, the system MUST substitute
`denominator = price / P_min` (`P_min` = cheapest price in the role's constraint-filtered
set — the `computeNormalized` precedent), keeping it on the same bounded scale as
quota-ranked candidates; a raw `usd` price MUST NOT be mixed in directly. The system MUST
NOT error or panic solely for a missing table entry.

A candidate with no resolvable live price — whether its `ocId` is table-present or
table-absent — MUST be excluded from candidacy before quota resolution runs, the same as
under any other currency (a price is required to rank at all). It therefore never reaches
this fallback and never triggers a panic on that account.
(Previously: triggered only on a missing `ocId`; a table-present candidate with no live
price was undefined behavior, not yet distinguished from the table-absent case.)

#### Scenario: Untabulated model still receives a comparable rank

- GIVEN `currency: quota`, role `P_min = 2.0`, candidate absent from the table priced `4.0`
- WHEN its denominator is resolved
- THEN `denominator = 4.0/2.0 = 2.0`, used in the same `Qraw/denominator` key — not a raw
  `usd` price

#### Scenario: Curated model with no resolvable live price is excluded from candidacy

- GIVEN `currency: quota` and a table model with resolvable shape/tier but no live price —
  either `muse-spark-1.2-contributor` (shape `620/71400/300`, tier `$60`, no price-source
  match) or any table model whose price fetch failed/returned nil this request
- WHEN candidates are collected
- THEN the system MUST exclude it from the candidate set before quota resolution runs,
  MUST NOT crash or panic, and MUST NOT reach the `price/P_min` fallback — that fallback
  itself requires a price the model does not have

### Requirement: Staleness Surfacing

Every recommendation whose denominator was resolved via the table and a live price (not the
fallback) MUST include the table's curation date in its `Reason` text, described as when the
shape/multiplier/tier data was curated — never as when the shown request count was measured,
since that count is now computed at request time.
(Previously: claimed the shown request count itself was "measured" on the table's date.)

#### Scenario: Quota-ranked reason carries curation date, not a measurement claim

- GIVEN a `currency: quota` role whose winner resolved via the table and a live price
  (e.g. `grok-4.5`)
- WHEN `Reason` is built
- THEN it MUST contain the curation date, phrased as when the inputs were curated, and MUST
  NOT assert the request count itself was measured

#### Scenario: Price-fallback reason omits quota staleness claim

- GIVEN a `currency: quota` role whose winner fell back to `price/P_min`
- WHEN `Reason` is built
- THEN it MUST NOT reference the curation date or claim any curated/measured quota basis

### Requirement: Cache-Read Price Included in Cost Calculation

The system MUST include the model's live cache-read price (`input_cache_read`) as a term in
cost-per-request, weighted by the shape's cached-token count like input/output prices. The
table MUST also curate a per-model `cache_read_ratio` (cache-read price ÷ input price). When
the live cache-read price is nil but input/output resolve, the system MUST substitute
`cache_read_ratio * live_input_price` as the cache-read term instead of failing the
calculation or triggering the untabulated-model fallback — never a hard `0` unless the
curated ratio itself is unset.

#### Scenario: Cache-read price contributes to cost — Grok 4.5

- GIVEN `grok-4.5` (shape `1100/71500/220`, tier `$15`), price input `$2.00`, output `$6.00`,
  cache-read `$0.30` (per 1M)
- WHEN cost-per-request is computed
- THEN `cost = (1100*2.00 + 71500*0.30 + 220*6.00)/1e6 = $0.02497`
- AND window quota `≈ 600.7`, matching OpenCode's published month estimate `600` within
  validated tolerance

#### Scenario: Missing live cache-read price falls back to curated ratio

- GIVEN a table model with a curated `cache_read_ratio`, resolvable input/output prices, but
  no live cache-read price from the price source this request
- WHEN cost-per-request is computed
- THEN the cache-read term MUST be `cache_read_ratio * live_input_price`, not a literal
  zero, and the quota MUST resolve without error or fallback trigger

### Requirement: Quota Not Published State

When a candidate's subscription plan has no ceiling entry in the table, the system MUST report
an explicit "quota not published" state instead of a projected request count, and MUST NOT
substitute a third-party or estimated ceiling. The candidate MAY still be ranked using a
comparable cost-efficiency signal (e.g. the untabulated `price/P_min` bridge), but that ranking
MUST NOT be presented as a quota projection.

#### Scenario: A plan with no ceiling reports "quota not published"

- GIVEN `currency: quota` and a candidate on OpenAI Plus, which has no ceiling entry
- WHEN its Reason is built
- THEN it MUST state "quota not published" and MUST NOT show any projected request count

### Requirement: No Cross-Window or Cross-Plan Quota Conversion

The system MUST NOT convert a quota figure between windows (5h/week/month) by linear
multiplication, and MUST NOT compute or display a single quota score comparing candidates across
different subscription plans. Ranking under `currency: quota` MUST occur only within one
subscription, using that plan's own unit and window untouched.

#### Scenario: A 5h ceiling is never extrapolated to a weekly figure

- GIVEN a plan with a $12/5h ceiling and a separately published $30/week ceiling
- WHEN the weekly quota is resolved
- THEN the system MUST use the published $30/week value directly and MUST NOT derive it as
  `$12 * (7*24/5)`

#### Scenario: Two different plans' candidates are never compared on one quota score

- GIVEN two candidates on different subscription plans, each with a resolvable quota
- WHEN a role is ranked under `currency: quota`
- THEN the two candidates MUST only be compared if constrained to the same subscription; the
  system MUST NOT emit a single cross-plan quota score
