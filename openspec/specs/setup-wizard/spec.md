# Setup Wizard Specification

## Purpose

Define the interactive setup flow for first-time and reconfiguration runs, including provider selection, key prompts, tier capture, and persistence.

## Requirements

### Requirement: Status Mode

If the system detects that `.env` contains the required `OPENCODE_API_KEY` and `opencode.json` already contains a valid `somm` MCP entry, the wizard MUST enter status mode and skip key entry, unless `--force` is passed.

#### Scenario: Already configured wizard shows status

- GIVEN `.env` contains a non-empty `OPENCODE_API_KEY`
- AND `opencode.json` contains a `somm` MCP entry with a non-empty command
- WHEN `somm setup` runs without `--force`
- THEN the wizard MUST print the current status and exit without prompting

### Requirement: Provider Selection

When not in status mode, the wizard MUST ask the user which providers they have using a multi-select. The options MUST be:

- OpenCode Go/Zen (required and pre-selected)
- OpenRouter (optional)

The user MUST NOT be able to deselect OpenCode.

#### Scenario: User selects all providers

- GIVEN the wizard is not in status mode
- WHEN the user selects OpenCode and OpenRouter
- THEN the system MUST prompt for an API key for each selected provider

#### Scenario: OpenCode is required

- GIVEN the user deselects every provider including OpenCode
- WHEN the selection is submitted
- THEN the system MUST reject the submission and require OpenCode

### Requirement: Key Prompts

For each selected provider, the wizard MUST prompt for the API key. The OpenCode key MUST be non-empty. The OpenRouter key MAY be empty if the user leaves it blank.

#### Scenario: Required OpenCode key rejected if empty

- GIVEN the wizard prompts for the OpenCode API key
- WHEN the user submits an empty value
- THEN the system MUST re-prompt or prevent submission

### Requirement: Tier Capture

The wizard MUST derive the user's configured subscription set automatically via
`subscription-inventory` (`opencode providers list`) instead of asking a blocking `go`/`zen`
question, and MUST persist the full discovered identifier set as `SOMM_OC_TIER` in `.env` via
the existing `saveEnvFile` path. Discovery MUST re-run on every `somm setup` invocation (not
gated by `.env` already containing `SOMM_OC_TIER`), so a newly configured provider is picked up
without `--force`. When discovery is unavailable, errors, or returns zero providers, the wizard
MUST fall back to the original blocking `go`/`zen` prompt, which retains its once-only,
`--force`-gated re-ask behavior.
(Previously: always asked a blocking `go`/`zen` question once, persisted a single scalar, and
only re-asked with `--force`.)

#### Scenario: Discovery replaces the blocking question

- GIVEN `opencode providers list` reports OpenAI, Kimi For Coding, OpenCode Go, and GitHub
  Copilot
- WHEN `somm setup` runs through the key-prompt step
- THEN the wizard MUST NOT show a blocking `go`/`zen` prompt and MUST persist all four
  discovered identifiers without asking the user to choose

#### Scenario: Discovery re-runs on every setup call, without `--force`

- GIVEN `.env` already contains `SOMM_OC_TIER=opencode-go,opencode-zen` from a previous run, and
  `opencode providers list` now additionally reports OpenAI
- WHEN `somm setup` runs again without `--force`
- THEN the wizard MUST update `SOMM_OC_TIER` to include `openai` without requiring `--force`

#### Scenario: Discovery unavailable falls back to the legacy prompt, once-only

- GIVEN `opencode providers list` is absent or returns zero providers, and `.env` does not yet
  contain `SOMM_OC_TIER`
- WHEN `somm setup` runs
- THEN the wizard MUST show the legacy blocking `go`/`zen` prompt and MUST NOT re-ask it on a
  later run without `--force`

### Requirement: Persistence

After collecting keys and, per decision D1, the subscription set (see Requirement: Tier
Capture), the wizard MUST write a `.env` file next to the resolved binary and update
`opencode.json` with the `somm` MCP entry.
(Previously: `.env` persisted only `OPENCODE_API_KEY` and `OPENROUTER_API_KEY`; there was no
tier capture step and no `SOMM_OC_TIER` key. A later revision added a single-value
`SOMM_OC_TIER`.)

#### Scenario: Save writes keys and config

- GIVEN keys are collected for OpenCode and OpenRouter
- WHEN the wizard saves
- THEN `.env` MUST contain `OPENCODE_API_KEY` and `OPENROUTER_API_KEY`
- AND `opencode.json` MCP.somm MUST contain `command` equal to the binary path, `enabled` true,
  and `type` `local`

#### Scenario: Save writes the discovered subscription set, not a single scalar

- GIVEN discovery (Requirement: Tier Capture) resolved
  `opencode-go, openai, kimi-for-coding, github-copilot`
- WHEN the wizard saves
- THEN `.env` MUST contain `SOMM_OC_TIER=opencode-go,openai,kimi-for-coding,github-copilot`, not
  a single value

#### Scenario: Multi-value tier resolves without a fatal error

- GIVEN `SOMM_OC_TIER=opencode-go,openai`
- WHEN the profile resolves the tier's effective currency
- THEN it MUST NOT fail with "unrecognized SOMM_OC_TIER value" for a multi-value tier containing
  at least one recognized identifier

### Requirement: Reconfiguration with `--force`

Passing `--force` to `somm setup` MUST bypass status mode and run the full provider/key flow, including the tier-capture screen.

#### Scenario: `--force` reconfigures existing installation

- GIVEN `.env` and `opencode.json` are already configured
- WHEN `somm setup --force` runs
- THEN the wizard MUST prompt for providers, keys, and tier again
