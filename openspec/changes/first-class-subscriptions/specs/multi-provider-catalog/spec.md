# Delta for Multi-Provider Catalog

## MODIFIED Requirements

### Requirement: Zero-Price Discovered Models Are Excluded With a Distinguishable Reason

A discovered model whose `cost.input == 0` and `cost.output == 0` (flat-rate,
OAuth-subscription-gated, no per-token billing) MUST NOT be excluded from candidacy solely
because of its zero per-token price. If measured usage exists for the model, or a
provider-averaged estimate resolves via `measured-usage-shape`'s cold-start chain, it MUST be
admitted as a candidate and ranked using that cost-efficiency or quality signal, within its own
subscription. A quota-currency role won by such a model MUST report `plan-quota-currency`'s
"quota not published" state rather than a projected request count. A discovered model with
neither measured usage, a provider-averaged estimate, nor any other ranking signal (e.g.
benchmark data) available MUST still be excluded, with a reason distinguishable from both the
previous flat-rate reason and the generic no-pricing-data reason.
(Previously: any `cost.input == 0 && cost.output == 0` model was unconditionally excluded from
ranking with the reason "flat-rate subscription, no usage-cap ranking available".)

#### Scenario: A flat-rate model with measured usage is rankable, not excluded

- GIVEN `opencode models --verbose` reports `cost.input: 0, cost.output: 0` for
  `openai/gpt-5.6-luna`, and `opencode stats` shows 1,641 measured messages for it
- WHEN candidates are collected for a role it satisfies
- THEN it MUST be included as a candidate and MUST be eligible to win the role

#### Scenario: Its winning reason states "quota not published," not a fabricated count

- GIVEN `openai/gpt-5.6-luna` wins a role under `currency: quota` on OpenAI Plus (no published
  ceiling)
- WHEN `Reason` is built
- THEN it MUST state "quota not published" and MUST NOT display a projected request count

#### Scenario: A flat-rate model with no signal at all is still excluded, distinguishably

- GIVEN a discovered `$0`-price model absent from `opencode stats` for the whole window, whose
  provider has no other measured models and no benchmark data
- WHEN candidates are collected
- THEN it MUST be excluded with a reason distinguishable from both
  "flat-rate subscription, no usage-cap ranking available" and the generic no-pricing-data reason
