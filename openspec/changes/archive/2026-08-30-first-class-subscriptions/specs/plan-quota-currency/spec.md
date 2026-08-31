# Delta for Plan Quota Currency

## MODIFIED Requirements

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

## ADDED Requirements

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
