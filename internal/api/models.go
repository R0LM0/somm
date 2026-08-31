package api

import (
	"net/http"
	"strings"
	"sync"
	"time"
)

// OCModel is an OpenCode model entry as returned by the OpenCode API.
type OCModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

// Pricing describes per-token costs from OpenRouter as decimal strings.
type Pricing struct {
	Prompt         string  `json:"prompt"`
	Completion     string  `json:"completion"`
	InputCacheRead *string `json:"input_cache_read,omitempty"`
}

// Architecture describes model architecture metadata from OpenRouter.
type Architecture struct {
	Modality     *string `json:"modality,omitempty"`
	Tokenizer    *string `json:"tokenizer,omitempty"`
	InstructType *string `json:"instruct_type,omitempty"`
}

// TopProvider describes the hosting provider's limits from OpenRouter.
type TopProvider struct {
	ContextLength       *int64 `json:"context_length,omitempty"`
	MaxCompletionTokens *int64 `json:"max_completion_tokens,omitempty"`
	IsModerated         *bool  `json:"is_moderated,omitempty"`
}

// ArtificialAnalysis holds benchmark scores from OpenRouter.
type ArtificialAnalysis struct {
	IntelligenceIndex *float64 `json:"intelligence_index,omitempty"`
	CodingIndex       *float64 `json:"coding_index,omitempty"`
	AgenticIndex      *float64 `json:"agentic_index,omitempty"`
}

// Benchmarks groups the benchmark sources available on OpenRouter.
type Benchmarks struct {
	ArtificialAnalysis *ArtificialAnalysis `json:"artificial_analysis,omitempty"`
}

// Reasoning describes reasoning-effort support from OpenRouter.
type Reasoning struct {
	SupportedEfforts []string `json:"supported_efforts,omitempty"`
	DefaultEffort    *string  `json:"default_effort,omitempty"`
	DefaultEnabled   *bool    `json:"default_enabled,omitempty"`
	Mandatory        *bool    `json:"mandatory,omitempty"`
}

// ORModel is an OpenRouter model entry as returned by the OpenRouter API.
type ORModel struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Description   *string       `json:"description,omitempty"`
	Pricing       *Pricing      `json:"pricing,omitempty"`
	ContextLength *int64        `json:"context_length,omitempty"`
	Architecture  *Architecture `json:"architecture,omitempty"`
	TopProvider   *TopProvider  `json:"top_provider,omitempty"`
	Benchmarks    *Benchmarks   `json:"benchmarks,omitempty"`
	Reasoning     *Reasoning    `json:"reasoning,omitempty"`
}

// Money is a parsed pricing pair used in the enriched model view.
type Money struct {
	Prompt         float64  `json:"prompt"`
	Completion     float64  `json:"completion"`
	InputCacheRead *float64 `json:"input_cache_read,omitempty"`
}

// ModelBenchmarks is the internal benchmark view for an enriched model.
type ModelBenchmarks struct {
	Intelligence *float64 `json:"intelligence"`
	Coding       *float64 `json:"coding"`
	Agentic      *float64 `json:"agentic"`
}

// ModelReasoning is the internal reasoning view for an enriched model.
type ModelReasoning struct {
	SupportedEfforts []string `json:"supportedEfforts"`
	DefaultEffort    *string  `json:"defaultEffort"`
	Mandatory        bool     `json:"mandatory"`
	DefaultEnabled   bool     `json:"defaultEnabled"`
}

// EnrichedModel combines an OpenCode model with optional OpenRouter data.
type EnrichedModel struct {
	OCID          string          `json:"ocId"`
	OCName        string          `json:"ocName"`
	OCProvider    string          `json:"ocProvider"`
	ORID          *string         `json:"orId"`
	ORName        *string         `json:"orName"`
	Pricing       *Money          `json:"pricing"`
	ContextLength *int64          `json:"contextLength"`
	Benchmarks    ModelBenchmarks `json:"benchmarks"`
	Subscription  string          `json:"subscription"`
	Reasoning     *ModelReasoning `json:"reasoning"`

	// ProviderID, ProviderName, ModelSlug, ModelRef, and PriceSource are populated only
	// for models touched by local `opencode` CLI discovery (design D5/D6/D7).
	// All five are omitempty so output stays byte-identical to today's shape
	// when discovery is absent (design Migration/Rollout).
	ProviderID   string `json:"providerId,omitempty"`
	ProviderName string `json:"providerName,omitempty"`
	ModelSlug    string `json:"modelSlug,omitempty"`
	// ModelRef is the executable OpenCode reference (provider/model) for a
	// model reported by local CLI discovery. It is separate from OCID so
	// existing consumers can keep using the legacy identifier.
	ModelRef string `json:"modelRef,omitempty"`
	// PriceSource is "opencode-cli" once a CLI-sourced price has been applied;
	// enrichWithOpenRouter MUST NOT overwrite Pricing while this is set
	// (design D6 — the CLI's first-party price wins over the OpenRouter proxy
	// price).
	PriceSource string `json:"priceSource,omitempty"`

	// ReferenceInputPerM/ReferenceOutputPerM are the models.dev-style list
	// price (USD per 1M tokens, D7 *PerM convention) OpenCode's own static
	// reference-pricing cache reports for this provider+model, populated only
	// when the live discovered price is exactly $0 (flat-rate/OAuth
	// subscription, PriceSource=="opencode-cli") and a reference match is
	// found (design: reference pricing for flat-rate/OAuth providers). Purely
	// an additive display annotation — it MUST NEVER feed ranking, scoring,
	// or which model wins a role; only Pricing does that. Both omitempty so
	// output stays byte-identical when nothing is discovered/no reference
	// match (same guarantee as ProviderID/ProviderName/ModelSlug/PriceSource
	// above).
	ReferenceInputPerM  *float64 `json:"referenceInputPerM,omitempty"`
	ReferenceOutputPerM *float64 `json:"referenceOutputPerM,omitempty"`

	// MeasuredBurnPerRequest/MeasuredShapeSource carry this model's resolved
	// measured-usage signal (measured-usage-shape spec; design D-E/D-F),
	// attached once per RecommendConfig call so the ranking/reason code below
	// never needs to thread a UsageIndex through collectCandidates/
	// findTopModels/buildReason — mirrors ReferenceInputPerM/OutputPerM's
	// established pattern of attaching externally-resolved per-model data
	// onto EnrichedModel before ranking. MeasuredBurnPerRequest is nil unless
	// this exact ref was measured (never a provider average — burn is this
	// model's own measurement or nothing, matching UsageIndex.BurnPerRequest's
	// own documented policy). MeasuredShapeSource is "" (unresolved),
	// "measured", or "provider-average" (ShapeSource.String()). Both
	// omitempty so output stays byte-identical when usage reading is
	// disabled/unavailable (design Migration/Rollout).
	MeasuredBurnPerRequest *float64 `json:"measuredBurnPerRequest,omitempty"`
	MeasuredShapeSource    string   `json:"measuredShapeSource,omitempty"`
}

func executableModelRef(m EnrichedModel) string {
	if m.ModelRef != "" {
		return m.ModelRef
	}

	slug := m.ModelSlug
	if slug == "" {
		slug = m.OCID
		if i := strings.LastIndex(slug, "/"); i >= 0 {
			slug = slug[i+1:]
		}
	}
	if slug == "" {
		return ""
	}

	providerID := m.ProviderID
	if providerID == "" {
		// HTTP catalog entries do not carry a provider ID. For a shared model,
		// choose OpenCode Go deterministically so exports remain executable;
		// callers that need Zen-only references receive opencode-zen.
		if m.Subscription == "zen" {
			providerID = "opencode-zen"
		} else {
			providerID = "opencode-go"
		}
	}
	return providerID + "/" + slug
}

// Client is the HTTP client for OpenCode and OpenRouter APIs.
// A nil HTTPClient is interpreted as http.DefaultClient at request time.
type Client struct {
	HTTPClient *http.Client
	OCAPIKey   string
	ORAPIKey   string
	// OpenCodeConfigPath optionally overrides the standard opencode.json path.
	// It is primarily useful for validation and isolated tests.
	OpenCodeConfigPath string
	// Discoverer reports models served by providers configured on this host
	// (design D1/D2). nil means the default execDiscoverer (production
	// behavior, per Requirement: Discovery Is On By Default); tests inject a
	// fake or a no-op (design Interfaces/Contracts comment).
	Discoverer ProviderDiscoverer
	// ReferencePricer looks up models.dev-style list pricing for a $0-price
	// (flat-rate/OAuth) discovered model (design: reference pricing for
	// flat-rate/OAuth providers). nil means the default fileReferencePricer,
	// reading OpenCode's own ~/.cache/opencode/models.json cache (production
	// behavior); tests inject a fake or a no-op, mirroring Discoverer above.
	ReferencePricer ReferencePricer
	// UsageReader reports per-model measured consumption from the local
	// `opencode stats` CLI (measured-usage-shape spec; design D-A..D-C).
	// nil means the default execUsageReader (production behavior); tests
	// inject a fake or a no-op, mirroring Discoverer above.
	UsageReader UsageReader
	// InventoryReader reports credentials configured in the local `opencode`
	// CLI. nil means the default cached subprocess reader; tests inject a fake
	// or a no-op, mirroring Discoverer and UsageReader above.
	InventoryReader SubscriptionInventory

	httpCacheMu sync.Mutex
	httpCache   *httpModelCache
	httpNow     func() time.Time
}
