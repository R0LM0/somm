# Measured Usage Shape Specification

## Purpose

Define reading per-model measured consumption (per-request token shape and cost) from the
local `opencode stats` CLI: output parsing, caching/staleness, non-fatal failure posture, and
the cold-start fallback chain for models with no measured history.

## Requirements

### Requirement: Stats Output Parsing

The system MUST parse the boxed, human-formatted table emitted by
`opencode stats --models N --days N` into, per executable `provider/model` reference: Messages,
Input Tokens, Output Tokens, Cache Read, Cache Write, and Cost. Box-drawing border characters
MUST be stripped and MUST NOT affect field extraction. A numeric field MAY carry a `K`/`M`
abbreviation suffix (e.g. `2.1M`, `267.0K`) or a leading `$` (cost); the system MUST expand the
suffix to its multiplied value and MUST treat the result as an approximation bounded by the
abbreviation's displayed decimal precision — never presented downstream with more precision than
the source display carries. The per-request shape for a model MUST be the accumulated total for
each field divided by that model's Messages count.

#### Scenario: A well-formed row is parsed and reduced to per-request shape

- GIVEN a stats row for `opencode-go/mimo-v2.5`: Messages 896, Input Tokens `2.1M`, Output Tokens
  `267.0K`, Cache Read `142.3M`, Cache Write `0`, Cost `$0.7627`
- WHEN the row is parsed
- THEN `2.1M` expands to 2,100,000, `267.0K` to 267,000, `142.3M` to 142,300,000
- AND the per-request shape is approximately input 2,344, cache-read 158,817, output 298

#### Scenario: An unparseable row is dropped, not fatal

- GIVEN one row is missing its Messages field or has a non-numeric token count
- WHEN the output is parsed
- THEN that row MUST be dropped individually and MUST NOT fail parsing of other rows

#### Scenario: Truncated stdout fails the whole parse

- GIVEN stdout is cut off mid-row (a label line with no completed value block after it)
- WHEN parsed
- THEN the system MUST return an error for the whole parse, mirroring `parseDiscoverOutput`'s
  truncation handling (`internal/api/discover.go:91-95`)

#### Scenario: Oversized stdout is rejected before parsing

- GIVEN CLI stdout exceeds the bounded-output guard size
- WHEN it is read
- THEN the system MUST stop at the bound and treat the output as malformed, never buffering it
  in full

### Requirement: Non-Fatal Failure Posture

Consistent with `multi-provider-catalog` "Graceful Degradation"
(`openspec/specs/multi-provider-catalog/spec.md:25`), the system MUST warn once and continue when
`opencode` is absent, `stats` errors, exceeds its timeout, or returns no rows. A recommendation
MUST complete without measured shape for any affected model, using the cold-start chain below.

#### Scenario: `opencode` absent yields a warning, not a failure

- GIVEN `opencode` is not on PATH
- WHEN measured shape is requested for any model
- THEN the call MUST warn once and every candidate MUST fall through to the cold-start chain

### Requirement: Caching and Staleness

The system MUST avoid repeating the full `opencode stats` scan on every request within a bounded
freshness window, and concurrent callers within that window MUST share one underlying invocation
rather than each spawning the subprocess. When a refresh fails after a previously successful
result exists, the system MUST continue serving the last-known-good measured shape rather than
discarding it, and MUST make that result distinguishable as stale to any caller that surfaces
measurement freshness.

#### Scenario: Concurrent callers share one invocation

- GIVEN two concurrent requests for measured shape within the freshness window
- WHEN both are served
- THEN at most one `opencode stats` subprocess MUST be invoked

#### Scenario: A failed refresh serves the last-known-good result, marked stale

- GIVEN a cached measured shape exists and its freshness window has elapsed
- WHEN a refresh attempt errors
- THEN the system MUST keep returning the last successful shape, flagged as stale rather than as
  this request's live measurement

### Requirement: Cold-Start Fallback Chain

For a model absent from the current `stats` window (never run, or run outside the queried
`--days`), the system MUST substitute the per-request shape averaged across that provider's other
measured models, labeled as an estimate. If the provider has no measured models at all, the
system MUST fall through to the already-specified untabulated `price/P_min` bridge
(`plan-quota-currency`, Requirement: Fallback for Untabulated Models). An averaged shape MUST NOT
be presented with the same authority as a direct measurement.

#### Scenario: Never-run model uses a provider-averaged shape

- GIVEN `opencode-go/hy4-preview` has no rows in the current window, and other `opencode-go/*`
  models have measured shapes
- WHEN its shape is resolved
- THEN the system MUST use the average of the other `opencode-go/*` measured shapes, labeled as
  an estimate, not a measurement

#### Scenario: Provider with zero measured models falls to the price bridge

- GIVEN a provider with no measured models in the current window at all
- WHEN a candidate's shape is resolved
- THEN the system MUST fall through to the untabulated `price/P_min` bridge with
  `hasQuota = false`, and MUST NOT invent a third estimation mechanism
