# Subscription Inventory Specification

## Purpose

Define discovering the host's configured subscription/credential set from the local
`opencode providers list` CLI, replacing the closed `go|zen|both` domain with an open,
discovery-derived set of subscription identifiers.

## Requirements

### Requirement: Providers List Parsing

The system MUST parse `opencode providers list` output into one entry per credential line, each
carrying a display name and an auth kind (`oauth` or `api`), in the form `<Name> (<kind>)`. A
trailing summary line (e.g. `4 credentials`) MUST be recognized as a footer, not a credential
entry, and MUST be ignored. A line that does not match the `<name> (<kind>)` shape MUST be
dropped individually (per-entry drop), never failing the whole parse.

#### Scenario: Four credentials are parsed into four entries

- GIVEN output listing `OpenAI (oauth)`, `Kimi For Coding (api)`, `OpenCode Go (api)`,
  `GitHub Copilot (oauth)`, followed by `4 credentials`
- WHEN parsed
- THEN the system MUST return exactly four entries with their name and auth kind, and MUST NOT
  count the footer line as a fifth malformed entry

#### Scenario: A malformed credential line is dropped, not fatal

- GIVEN one line does not match `<name> (<kind>)`
- WHEN parsed
- THEN that line MUST be dropped and MUST NOT fail parsing of the remaining entries

### Requirement: Open Subscription Domain

The subscription identifier domain MUST NOT be limited to `go`, `zen`, and `both`. Every
discovered credential MUST be representable as a distinct subscription identifier. The
`list_available_models` MCP tool input schema enum (`cmd/somm/main.go:327`) and its
`bySubscription` breakdown (`main.go:402-405`) MUST accept and report on the actual discovered
identifier set, not a fixed three-value enum, without rejecting a valid discovered identifier as
a schema validation error.

#### Scenario: A discovered identifier outside go/zen/both is accepted

- GIVEN discovery reports `OpenAI`, `Kimi For Coding`, `OpenCode Go`, and `GitHub Copilot`
- WHEN `list_available_models` is called with `subscription: "openai"`
- THEN the call MUST succeed and MUST NOT be rejected as an invalid enum value

#### Scenario: `bySubscription` reports counts for discovered identifiers

- GIVEN the same four discovered providers, each with at least one catalog model
- WHEN `list_available_models` returns its summary
- THEN `bySubscription` MUST include a count for each discovered identifier, not only
  `go`/`zen`/`both`

### Requirement: Non-Fatal Failure Posture

Consistent with `multi-provider-catalog` "Graceful Degradation," when `opencode providers list`
is absent, errors, times out, or returns zero credentials, the system MUST warn once and fall
back to today's `go|zen|both` scalar behavior rather than failing setup or catalog resolution.

#### Scenario: Providers list unavailable falls back to legacy scalar behavior

- GIVEN `opencode providers list` is absent or returns no credentials
- WHEN subscription inventory is requested
- THEN the system MUST warn once and the caller MUST receive the legacy `go|zen|both` behavior
  unchanged

### Requirement: Caching

The system MUST avoid re-invoking `opencode providers list` on every call within a bounded
freshness window, mirroring the caching mechanism used by provider/model discovery
(`internal/api/discover.go:209-283`) and by measured-usage-shape.

#### Scenario: Repeated calls within the freshness window reuse the cached inventory

- GIVEN a successful inventory result was cached
- WHEN inventory is requested again before its freshness window elapses
- THEN no new `opencode providers list` subprocess MUST be invoked
