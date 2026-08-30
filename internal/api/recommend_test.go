package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/R0LM0/somm/v2/internal/profile"
	"github.com/R0LM0/somm/v2/internal/profile/plans"
)

// mkModel builds an EnrichedModel for scoring-level unit tests. pricePerM is
// the input price per 1M tokens (matching how prices are quoted elsewhere in
// this package); it is stored internally as a per-token price, mirroring
// EnrichedModel.Pricing.Prompt semantics.
func mkModel(ocID string, intelligence, coding, agentic *float64, pricePerM float64, contextLen int64) EnrichedModel {
	return EnrichedModel{
		OCID:         ocID,
		OCName:       ocID,
		Subscription: "both",
		Pricing: &Money{
			Prompt:     pricePerM / 1_000_000,
			Completion: pricePerM * 2 / 1_000_000,
		},
		ContextLength: int64Ptr(contextLen),
		Benchmarks:    ModelBenchmarks{Intelligence: intelligence, Coding: coding, Agentic: agentic},
	}
}

func mustPreset(t *testing.T) *profile.Profile {
	t.Helper()
	prof, err := profile.Preset()
	if err != nil {
		t.Fatalf("loading embedded gentle-ai preset: %v", err)
	}
	return prof
}

func TestRecommendConfig_MissingOCKey(t *testing.T) {
	client := &Client{OCAPIKey: "", ORAPIKey: ""}
	_, _, err := RecommendConfig(context.Background(), client, mustPreset(t), nil)
	if err == nil || !strings.Contains(err.Error(), "No models fetched") {
		t.Fatalf("expected no-model discovery error, got %v", err)
	}
}

// slowDiscoverer is a ProviderDiscoverer fake that sleeps before returning,
// used to give ListModels a measurable wall-clock cost in the concurrency
// test below.
type slowDiscoverer struct {
	delay time.Duration
}

func (d slowDiscoverer) Discover(ctx context.Context) ([]DiscoveredModel, error) {
	time.Sleep(d.delay)
	return []DiscoveredModel{{ProviderID: "openai", ID: "gpt-5.6", Name: "GPT-5.6", InputPerM: 2, OutputPerM: 6}}, nil
}

// slowUsageReader is a UsageReader fake that sleeps before returning,
// mirroring slowDiscoverer. called records whether Read was actually
// invoked, so a test can prove the concurrent read is wired in at all rather
// than trivially passing a timing bound because nothing called it.
type slowUsageReader struct {
	delay  time.Duration
	called *atomic.Bool
}

func (r slowUsageReader) Read(ctx context.Context) ([]ModelUsage, error) {
	if r.called != nil {
		r.called.Store(true)
	}
	time.Sleep(r.delay)
	return nil, nil
}

// TestRecommendConfig_UsageReadRunsConcurrentWithListModels locks in design
// D-B: the usage read starts alongside ListModels so wall-clock cost is
// max(usageRead, ListModels), not their sum — mirroring the existing
// discovery+fetchOC WaitGroup shape (api.go:212-221). Both the discoverer and
// the usage reader sleep 100ms; a sequential implementation would take
// >=200ms, a concurrent one stays well under that.
func TestRecommendConfig_UsageReadRunsConcurrentWithListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	const delay = 100 * time.Millisecond
	var called atomic.Bool
	client := &Client{
		HTTPClient:  rewriteTransport(srv),
		Discoverer:  slowDiscoverer{delay: delay},
		UsageReader: slowUsageReader{delay: delay, called: &called},
	}

	start := time.Now()
	_, _, err := RecommendConfig(context.Background(), client, mustPreset(t), nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !called.Load() {
		t.Fatal("UsageReader.Read was never invoked by RecommendConfig")
	}
	if elapsed >= 2*delay {
		t.Errorf("RecommendConfig took %v, want well under %v (usage read must run concurrently with ListModels, not sequentially)", elapsed, 2*delay)
	}
}

// TestLoadPlansTableForRoles_MeasuredShapeFeedsPlansTable locks in tasks.md
// 2b.3/2b.4 (design D-D): loadPlansTableForRoles derives the embedded quota
// table via WithMeasuredShapes, fed by usage keyed through usageKey — so a
// model's measured shape is what makes it resolve in the derived table, not
// the old curated per-model shape.
func TestLoadPlansTableForRoles_MeasuredShapeFeedsPlansTable(t *testing.T) {
	roles := []profile.Role{{ID: "r", Selection: &profile.Selection{Currency: profile.CurrencyQuota}}}
	model := EnrichedModel{OCID: "hy3", Subscription: "go", Pricing: &Money{Prompt: 0.00014, Completion: 0.00058}}
	usage := UsageIndex{
		"opencode-go/hy3": {Ref: "opencode-go/hy3", Messages: 100, InputTokens: 83000, CacheRead: 7150000, OutputTokens: 29500},
	}

	table, err := loadPlansTableForRoles(roles, []EnrichedModel{model}, usage)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if table == nil {
		t.Fatal("expected a non-nil plansTable for a quota-currency role")
	}
	if _, ok := table.Models["opencode-go/hy3"]; !ok {
		t.Fatal(`expected "opencode-go/hy3" in table.Models — the measured shape must feed WithMeasuredShapes`)
	}
}

// TestLoadPlansTableForRoles_NoQuotaRoleSkipsLoad locks in the existing
// zero-I/O guarantee (design Decision 1 parity table): the embedded table is
// never loaded when no role needs quota currency.
func TestLoadPlansTableForRoles_NoQuotaRoleSkipsLoad(t *testing.T) {
	roles := []profile.Role{{ID: "r", Selection: &profile.Selection{Currency: profile.CurrencyUSD}}}
	table, err := loadPlansTableForRoles(roles, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if table != nil {
		t.Errorf("table = %+v, want nil when no role needs quota currency", table)
	}
}

func TestRecommendationCarriesExecutableModelRef(t *testing.T) {
	role := profile.Role{ID: "role", Criticidad: "ALTA", Description: "desc"}
	model := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 2)
	model.ModelRef = "openai/gpt-5.6"
	best := scoredModel{model: model, qraw: 80, price: 2}

	rec := recommendationFromScored(role, best, &scoredModel{model: mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2", float64Ptr(70), 1), qraw: 70, price: 1}, nil)
	if rec.ModelRef != "openai/gpt-5.6" || rec.Provider != "OpenAI" {
		t.Fatalf("recommendation = %+v, want executable ref and provider", rec)
	}
	if rec.RunnerUp == nil || rec.RunnerUp.ModelRef != "kimi-for-coding/kimi-k2" {
		t.Fatalf("runner-up = %+v, want executable model ref", rec.RunnerUp)
	}
}

func TestExecutableModelRefNamesHTTPModelsBySubscription(t *testing.T) {
	tests := []struct {
		name         string
		subscription string
		want         string
	}{
		{name: "Go-only catalog", subscription: "go", want: "opencode-go/grok-4.5"},
		{name: "Zen-only catalog", subscription: "zen", want: "opencode-zen/grok-4.5"},
		{name: "shared catalog deterministically exports Go", subscription: "both", want: "opencode-go/grok-4.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			model := EnrichedModel{OCID: "grok-4.5", Subscription: tt.subscription}
			if got := executableModelRef(model); got != tt.want {
				t.Fatalf("executableModelRef(%+v) = %q, want %q", model, got, tt.want)
			}
		})
	}
}

func TestMatchesProviderScopeAliases(t *testing.T) {
	tests := []struct {
		name  string
		model EnrichedModel
		scope []string
		want  bool
	}{
		{name: "OpenCode Go display alias", model: mkProviderModel("opencode-go", "OpenCode Go", "opencode-go/grok-4.5", nil, 1), scope: []string{"OpenCode Go"}, want: true},
		{name: "OpenCode Zen case insensitive", model: mkProviderModel("opencode-zen", "OpenCode Zen", "opencode-zen/grok-4.5", nil, 1), scope: []string{"OPENCODE-ZEN"}, want: true},
		{name: "OpenAI display alias", model: mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", nil, 1), scope: []string{"OpenAI"}, want: true},
		{name: "Kimi display alias", model: mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2", nil, 1), scope: []string{"Kimi For Coding"}, want: true},
		{name: "native Zen model is excluded from Go alias", model: func() EnrichedModel {
			m := mkModel("grok-4.5", nil, nil, nil, 1, 100000)
			m.Subscription = "zen"
			return m
		}(), scope: []string{"OpenCode Go"}, want: false},
		{name: "empty scope includes all", model: mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", nil, 1), scope: nil, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchesProviderScope(tt.model, tt.scope); got != tt.want {
				t.Fatalf("matchesProviderScope(%+v, %v) = %v, want %v", tt.model, tt.scope, got, tt.want)
			}
		})
	}
}

func TestMergeProviderStatusesDeduplicatesCanonicalProviders(t *testing.T) {
	client := &Client{}
	discovered := []ProviderStatus{
		{Name: "OpenCode Go", Configured: true, Ranked: true},
		{Name: "OpenCode Zen", Configured: true, Ranked: true},
		{Name: "OpenAI", Configured: true, Ranked: true},
		{Name: "Kimi For Coding", Configured: true, Ranked: true},
	}

	got := mergeProviderStatuses(client, discovered)
	counts := make(map[string]int, len(got))
	configured := make(map[string]bool, len(got))
	for _, status := range got {
		key := canonicalProviderID(status.Name)
		counts[key]++
		configured[key] = status.Configured
	}
	for _, provider := range []string{"opencode-go", "opencode-zen", "openai", "kimi-for-coding", "openrouter"} {
		if counts[provider] != 1 {
			t.Errorf("provider %q appears %d times, want exactly once", provider, counts[provider])
		}
	}
	if !configured["opencode-go"] {
		t.Error("discovered OpenCode Go must be reported as configured")
	}
}

// TestQuotaRankingUsesExecutableRefNotBareSlug supersedes the pre-2b test of
// the same intent (renamed from
// TestQuotaRankingUsesBareModelSlugForNamespacedModel): tasks.md's "FIRST
// TASK" sibling defect at recommend.go:895 — plansTable is now built via
// WithMeasuredShapes (design D-D), which keys Models by executable ref
// (providerID/slug), never by bare slug. A lookup keyed by bare slug would
// silently miss a real derived table and fall back to the untabulated
// bridge — a wrong quota number with no error. This locks in the corrected
// usageKey-based lookup (tasks.md 2b.5).
func TestQuotaRankingUsesExecutableRefNotBareSlug(t *testing.T) {
	role := profile.Role{ID: "quota", Weights: map[string]float64{profile.MetricIntelligence: 1}, Selection: &profile.Selection{Currency: profile.CurrencyQuota}}
	model := mkProviderModel("opencode-go", "OpenCode Go", "opencode-go/grok-4.5", float64Ptr(80), 2)
	model.ModelSlug = "grok-4.5"
	model.ModelRef = "opencode-go/grok-4.5"
	plansTable := &plans.Table{Models: map[string]plans.ModelPlan{
		"opencode-go/grok-4.5": {Shape: plans.Shape{Input: 1}, TierUSD: 1},
	}}

	candidates := collectCandidates([]EnrichedModel{model}, role, map[string]int{}, 2, map[string]string{}, plansTable)
	if len(candidates) != 1 || !candidates[0].hasQuota {
		t.Fatalf("candidates = %+v, want namespaced model resolved through its executable ref, not its bare slug", candidates)
	}
}

func TestRecommendConfig_WithMockModels(t *testing.T) {
	goBody := `{"data":[
		{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"},
		{"id":"deepseek-v4-flash","object":"model","created":2,"owned_by":"test"},
		{"id":"kimi-k2.6","object":"model","created":3,"owned_by":"test"},
		{"id":"gpt-5.5-pro","object":"model","created":4,"owned_by":"test"}
	]}`
	zenBody := `{"data":[
		{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"},
		{"id":"deepseek-v4-flash","object":"model","created":2,"owned_by":"test"},
		{"id":"kimi-k2.6","object":"model","created":3,"owned_by":"test"},
		{"id":"gpt-5.5-pro","object":"model","created":4,"owned_by":"test"}
	]}`
	orBody := `{"data":[
		{"id":"deepseek/deepseek-v4-pro","name":"DeepSeek V4 Pro","pricing":{"prompt":"0.000000435","completion":"0.000001"},"context_length":1000000,"benchmarks":{"artificial_analysis":{"intelligence_index":44.3,"coding_index":38.2,"agentic_index":41.5}}},
		{"id":"deepseek/deepseek-v4-flash","name":"DeepSeek V4 Flash","pricing":{"prompt":"0.0000001","completion":"0.0000003"},"context_length":1000000,"benchmarks":{"artificial_analysis":{"intelligence_index":39.1,"coding_index":32.0,"agentic_index":35.0}}},
		{"id":"moonshotai/kimi-k2.6","name":"Kimi K2.6","pricing":{"prompt":"0.00000095","completion":"0.000003"},"context_length":256000,"benchmarks":{"artificial_analysis":{"intelligence_index":52.1,"coding_index":58.6,"agentic_index":55.0}}},
		{"id":"openai/gpt-5.5-pro","name":"GPT-5.5 Pro","pricing":{"prompt":"0.00003","completion":"0.00006"},"context_length":1000000,"benchmarks":{"artificial_analysis":{"intelligence_index":72.5,"coding_index":65.0,"agentic_index":60.0}}}
	]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(zenBody))
		case "/api/v1/models":
			w.Write([]byte(orBody))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient: rewriteTransport(srv),
		OCAPIKey:   "test-key",
		ORAPIKey:   "test-or-key",
	}

	providers, recs, err := RecommendConfig(context.Background(), client, mustPreset(t), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify providers.
	if len(providers) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(providers))
	}
	if !providers[0].Configured {
		t.Error("OpenCode Go should be configured")
	}
	if !providers[1].Configured {
		t.Error("OpenRouter should be configured")
	}

	// We have 4 models with 3 uses each = 12 max recommendations.
	// Not all 19 roles can be assigned, but we should get at least 12.
	if len(recs) < 12 {
		t.Errorf("expected at least 12 recommendations, got %d", len(recs))
	}

	// Verify first recommendation is CRÍTICO (sorted by criticidad).
	if len(recs) > 0 && recs[0].Criticidad != "CRÍTICO" {
		t.Errorf("first rec criticidad = %q, want CRÍTICO", recs[0].Criticidad)
	}

	// Count how many have models (some may not when models run out).
	withModel := 0
	for _, r := range recs {
		if r.Model != "" {
			withModel++
		}
	}
	// At least 12 should have models (4 models × 3 uses).
	if withModel < 12 {
		t.Errorf("expected at least 12 recommendations with models, got %d", withModel)
	}

	// Verify CRÍTICO roles get priority (should all have recommendations).
	criticoRecs := 0
	for _, r := range recs {
		if r.Criticidad == "CRÍTICO" {
			criticoRecs++
		}
	}
	// We have 7 CRÍTICO roles, all should be assigned.
	if criticoRecs < 7 {
		t.Errorf("expected at least 7 CRÍTICO recommendations, got %d", criticoRecs)
	}
}

func TestRecommendConfig_FilterRoles(t *testing.T) {
	goBody := `{"data":[{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"}]}`
	zenBody := `{"data":[{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"}]}`
	orBody := `{"data":[{"id":"deepseek/deepseek-v4-pro","name":"DeepSeek V4 Pro","pricing":{"prompt":"0.000000435","completion":"0.000001"},"context_length":1000000,"benchmarks":{"artificial_analysis":{"intelligence_index":44.3,"coding_index":38.2,"agentic_index":41.5}}}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(zenBody))
		case "/api/v1/models":
			w.Write([]byte(orBody))
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient: rewriteTransport(srv),
		OCAPIKey:   "test-key",
		ORAPIKey:   "test-or-key",
	}

	_, recs, err := RecommendConfig(context.Background(), client, mustPreset(t), []string{"sdd-apply", "sdd-verify"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(recs) != 2 {
		t.Fatalf("expected 2 recommendations, got %d", len(recs))
	}

	agents := make(map[string]bool)
	for _, r := range recs {
		agents[r.Agent] = true
	}
	if !agents["sdd-apply"] || !agents["sdd-verify"] {
		t.Errorf("expected sdd-apply and sdd-verify, got %v", agents)
	}
}

func TestRecommendConfig_InvalidFilter(t *testing.T) {
	goBody := `{"data":[{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"}]}`
	zenBody := `{"data":[{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"}]}`
	orBody := `{"data":[]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(zenBody))
		case "/api/v1/models":
			w.Write([]byte(orBody))
		}
	}))
	defer srv.Close()

	client := &Client{
		HTTPClient: rewriteTransport(srv),
		OCAPIKey:   "test-key",
		ORAPIKey:   "test-or-key",
	}

	_, _, err := RecommendConfig(context.Background(), client, mustPreset(t), []string{"nonexistent-role"})
	if err == nil {
		t.Fatal("expected error for invalid filter, got nil")
	}
}

func TestFilterRoles(t *testing.T) {
	all := mustPreset(t).Roles

	// Empty filter returns all.
	result := filterRoles(all, nil)
	if len(result) != len(all) {
		t.Fatalf("expected %d, got %d", len(all), len(result))
	}

	// Specific filter.
	result = filterRoles(all, []string{"sdd-apply", "sdd-verify"})
	if len(result) != 2 {
		t.Fatalf("expected 2, got %d", len(result))
	}
	if result[0].ID != "sdd-apply" || result[1].ID != "sdd-verify" {
		t.Errorf("unexpected IDs: %v, %v", result[0].ID, result[1].ID)
	}
}

func TestFormatRecommendations(t *testing.T) {
	providers := []ProviderStatus{
		{Name: "OpenCode Go", Configured: true},
		{Name: "OpenRouter", Configured: false},
	}
	intelligence := 44.3
	recs := []Recommendation{
		{
			Agent:        "orchestrator",
			Criticidad:   "CRÍTICO",
			Model:        "DeepSeek V4 Pro",
			Provider:     "DeepSeek",
			PriceInput:   0.435,
			PriceOutput:  1.0,
			Intelligence: &intelligence,
			Reason:       "Mejor relación calidad/precio",
		},
	}

	text := FormatRecommendations(providers, recs)

	if !contains(text, "✅ OpenCode Go") {
		t.Errorf("missing OpenCode Go status in output")
	}
	if !contains(text, "❌ OpenRouter") {
		t.Errorf("missing OpenRouter status in output")
	}
	if !contains(text, "orchestrator → DeepSeek V4 Pro") {
		t.Errorf("missing orchestrator recommendation")
	}
	if !contains(text, "0.435/M input") {
		t.Errorf("missing price in output")
	}
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// --- Phase 6: weighted-scoring unit tests ---

// TestFindBestModel_RawRatioOrdering locks in the design's worked example
// (Decision 1): the raw ratio must pick candidate B, not the
// normalize-then-ratio winner A.
func TestFindBestModel_RawRatioOrdering(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	a := mkModel("model-a", float64Ptr(72.5), nil, nil, 30, 200000)
	b := mkModel("model-b", float64Ptr(52.1), nil, nil, 0.95, 200000)

	best := findBestModel([]EnrichedModel{a, b}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "model-b" {
		t.Errorf("winner = %s, want model-b (raw ratio: A=2.417, B=54.8)", best.model.OCID)
	}
}

// TestFindBestModel_DefaultObjectiveMatchesValueRanking is an approval test
// (strict-tdd refactoring pattern) locking in current findBestModel
// behavior before the objective switch is introduced (design Decision 1 &
// 4, task 1.5): a role with no Selection resolved (nil, as when a Role is
// hand-built without going through profile.Load) MUST rank exactly like
// the pre-refactor "value" objective — same worked example as
// TestFindBestModel_RawRatioOrdering.
func TestFindBestModel_DefaultObjectiveMatchesValueRanking(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	if role.Selection != nil {
		t.Fatal("test setup invariant broken: role.Selection must be nil here")
	}
	a := mkModel("model-a", float64Ptr(72.5), nil, nil, 30, 200000)
	b := mkModel("model-b", float64Ptr(52.1), nil, nil, 0.95, 200000)

	best := findBestModel([]EnrichedModel{a, b}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "model-b" {
		t.Errorf("winner = %s, want model-b (raw ratio: A=2.417, B=54.8), unchanged from pre-refactor behavior", best.model.OCID)
	}
}

// TestFindBestModel_QualityObjectivePicksTopQraw locks in the
// weighted-scoring spec scenario "quality objective picks top-Qraw
// candidate over better ratio" (design Decision 4's worked example).
func TestFindBestModel_QualityObjectivePicksTopQraw(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Objective: profile.ObjectiveQuality, Currency: profile.CurrencyUSD},
	}
	a := mkModel("model-a", float64Ptr(90), nil, nil, 50, 200000) // Qraw=90, price=50
	b := mkModel("model-b", float64Ptr(80), nil, nil, 5, 200000)  // Qraw=80, price=5 (better ratio)

	best := findBestModel([]EnrichedModel{a, b}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "model-a" {
		t.Errorf("winner = %s, want model-a (top Qraw=90 despite worse ratio)", best.model.OCID)
	}
}

// TestFindBestModel_QualityObjectiveTiesBrokenByLowerPrice locks in the
// weighted-scoring spec scenario "quality objective ties broken by lower
// denominator".
func TestFindBestModel_QualityObjectiveTiesBrokenByLowerPrice(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Objective: profile.ObjectiveQuality, Currency: profile.CurrencyUSD},
	}
	cheap := mkModel("cheap", float64Ptr(70), nil, nil, 2, 200000)
	pricey := mkModel("pricey", float64Ptr(70), nil, nil, 20, 200000)

	best := findBestModel([]EnrichedModel{pricey, cheap}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "cheap" {
		t.Errorf("winner = %s, want cheap (equal Qraw=70, tie broken by lower price)", best.model.OCID)
	}
}

// TestFindBestModel_QualityObjectiveOCIDTiebreakForFullTie proves the total
// order design Decision 4 requires: when Qraw AND price both tie,
// sort.Slice (unstable) would otherwise make the winner nondeterministic —
// the OCID ascending tiebreak fixes it.
func TestFindBestModel_QualityObjectiveOCIDTiebreakForFullTie(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Objective: profile.ObjectiveQuality, Currency: profile.CurrencyUSD},
	}
	zModel := mkModel("z-model", float64Ptr(70), nil, nil, 5, 200000)
	aModel := mkModel("a-model", float64Ptr(70), nil, nil, 5, 200000)

	best := findBestModel([]EnrichedModel{zModel, aModel}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "a-model" {
		t.Errorf("winner = %s, want a-model (fully tied on Qraw and price, lower OCID wins deterministically)", best.model.OCID)
	}
}

// TestFindBestModel_BudgetObjectiveNeverExceedsCeiling locks in the
// weighted-scoring spec scenario "budget objective never exceeds
// max_input_price": the best-ratio candidate above the ceiling MUST be
// excluded, and the winner MUST be the best value-ranked candidate at or
// below it.
func TestFindBestModel_BudgetObjectiveNeverExceedsCeiling(t *testing.T) {
	ceiling := 5.0
	role := profile.Role{
		ID:            "r",
		Weights:       map[string]float64{profile.MetricIntelligence: 1.0},
		MaxInputPrice: &ceiling,
		Selection:     &profile.Selection{Objective: profile.ObjectiveBudget, Currency: profile.CurrencyUSD},
	}
	// Best Qraw/price ratio (80/1=80) but above the 5.0 ceiling.
	aboveCeiling := mkModel("above-ceiling", float64Ptr(80), nil, nil, 8, 200000)
	// Worse ratio (60/4=15) but at/below the ceiling — must win under budget.
	withinCeiling := mkModel("within-ceiling", float64Ptr(60), nil, nil, 4, 200000)

	best := findBestModel([]EnrichedModel{aboveCeiling, withinCeiling}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected a candidate")
	}
	if best.model.OCID != "within-ceiling" {
		t.Errorf("winner = %s, want within-ceiling (above-ceiling candidate must be excluded despite the better ratio)", best.model.OCID)
	}
}

// TestBuildReason_ValueObjectiveUnchanged is an approval test locking in
// the exact pre-refactor Reason format for the "value" objective (design
// Decision 6: this arm must stay byte-identical).
func TestBuildReason_ValueObjectiveUnchanged(t *testing.T) {
	role := profile.Role{ID: "r", Description: "role desc", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	m := mkModel("model-a", float64Ptr(72.5), nil, nil, 30, 200000)
	best := &scoredModel{model: m, qraw: 72.5, price: 30}

	got := buildReason(role, best, nil)
	want := "Mejor relación calidad/precio: 72.5 intelligence, $30.000/M input, 200K ctx (Go + Zen) — role desc"
	if got != want {
		t.Errorf("buildReason() = %q, want %q", got, want)
	}
}

// TestBuildReason_QualityObjective locks in design Decision 6's quality+usd
// Reason arm.
func TestBuildReason_QualityObjective(t *testing.T) {
	role := profile.Role{
		ID:          "r",
		Description: "role desc",
		Weights:     map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:   &profile.Selection{Objective: profile.ObjectiveQuality, Currency: profile.CurrencyUSD},
	}
	m := mkModel("model-a", float64Ptr(90), nil, nil, 50, 200000)
	best := &scoredModel{model: m, qraw: 90, price: 50}

	got := buildReason(role, best, nil)
	if !strings.Contains(got, "Máxima calidad disponible") {
		t.Errorf("buildReason() = %q, want it to start with the quality-objective prefix", got)
	}
	if !strings.Contains(got, "90.0 intelligence") || !strings.Contains(got, "$50.000/M input") {
		t.Errorf("buildReason() = %q, want it to interpolate metric and price", got)
	}
}

// TestBuildReason_BudgetObjective locks in design Decision 6's budget+usd
// Reason arm, including the effective ceiling in the text.
func TestBuildReason_BudgetObjective(t *testing.T) {
	ceiling := 5.0
	role := profile.Role{
		ID:            "r",
		Description:   "role desc",
		Weights:       map[string]float64{profile.MetricIntelligence: 1.0},
		MaxInputPrice: &ceiling,
		Selection:     &profile.Selection{Objective: profile.ObjectiveBudget, Currency: profile.CurrencyUSD},
	}
	m := mkModel("model-a", float64Ptr(60), nil, nil, 4, 200000)
	best := &scoredModel{model: m, qraw: 60, price: 4}

	got := buildReason(role, best, nil)
	if !strings.Contains(got, "$5.00/M") {
		t.Errorf("buildReason() = %q, want it to contain the effective ceiling $5.00/M", got)
	}
	if !strings.Contains(got, "60.0 intelligence") || !strings.Contains(got, "$4.000/M input") {
		t.Errorf("buildReason() = %q, want it to interpolate metric and price", got)
	}
}

// TestCollectCandidates_ZeroPriceAdmittedWhenPricingPresent locks in
// multi-provider-catalog spec's MODIFIED Requirement: a $0-price discovered
// model with a benchmark signal is now admitted as a candidate, not dropped
// solely for its zero per-token price (design D-E: the gate purpose that
// goes is exactly this one; task 3.1).
func TestCollectCandidates_ZeroPriceAdmittedWhenPricingPresent(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	zeroPrice := mkModel("flat-rate-model", float64Ptr(70), nil, nil, 0, 200000)

	candidates := collectCandidates([]EnrichedModel{zeroPrice}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 1 || candidates[0].model.OCID != "flat-rate-model" {
		t.Fatalf("candidates = %+v, want the $0-price model admitted", candidates)
	}
}

// TestCollectCandidates_NilPricingStillExcluded locks in design D-E: the
// gate's OTHER purpose — a candidate with no pricing data at all is
// genuinely unusable and stays excluded (task 3.2).
func TestCollectCandidates_NilPricingStillExcluded(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	noPrice := EnrichedModel{OCID: "no-price-model", OCName: "no-price-model", Benchmarks: ModelBenchmarks{Intelligence: float64Ptr(70)}}

	candidates := collectCandidates([]EnrichedModel{noPrice}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 0 {
		t.Fatalf("candidates = %+v, want nil-Pricing model excluded", candidates)
	}
}

// TestScoredModel_DenomClass locks in design D-E's denominator-class table:
// quotaTabulated (in the derived table, positive cost i.e. hasQuota==true)
// takes precedence, then flatRate (price==0), then pricedBridge (everything
// else) (task 3.4).
func TestScoredModel_DenomClass(t *testing.T) {
	tests := []struct {
		name     string
		price    float64
		hasQuota bool
		want     denomClass
	}{
		{"tabulated candidate is quotaTabulated regardless of price", 3.0, true, denomQuotaTabulated},
		{"untabulated zero-price candidate is flatRate", 0, false, denomFlatRate},
		{"untabulated priced candidate is pricedBridge", 4.0, false, denomPricedBridge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyDenomClass(tt.price, tt.hasQuota); got != tt.want {
				t.Errorf("classifyDenomClass(%v, %v) = %v, want %v", tt.price, tt.hasQuota, got, tt.want)
			}
		})
	}
}

// TestDenominatorOf_FlatRateBurnBridge locks in design D-E: a flatRate-class
// candidate's denominator is always its precomputed burn/minBurn bridge,
// under BOTH currencies — never a literal price (0, for a genuinely
// flat-rate candidate) or a literal quota (also 0, since resolveQuotaDenominators
// never resolves flatRate candidates as tabulated). This is what makes a
// flat-rate candidate rankable at all rather than always scoring last with a
// non-positive denominator (task 3.6).
func TestDenominatorOf_FlatRateBurnBridge(t *testing.T) {
	c := scoredModel{price: 0, quota: 0, denomClass: denomFlatRate, burnDenom: 2.5}

	if got := denominatorOf(c, profile.CurrencyUSD); got != 2.5 {
		t.Errorf("denominatorOf(usd) = %v, want 2.5 (burn bridge, not literal price 0)", got)
	}
	if got := denominatorOf(c, profile.CurrencyQuota); got != 2.5 {
		t.Errorf("denominatorOf(quota) = %v, want 2.5 (burn bridge, not literal quota 0)", got)
	}
}

// TestCollectCandidates_ClassifiesAndBridgesFlatRateCandidates proves
// collectCandidates itself wires denomClass and the burn bridge for every
// returned candidate (task 3.6/3.7): a priced candidate is pricedBridge; two
// flat-rate candidates with measured burn are flatRate, with burnDenom =
// burn/minBurn computed over the flatRate class only (never across the
// whole candidate set, and never a literal 0).
func TestCollectCandidates_ClassifiesAndBridgesFlatRateCandidates(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	priced := mkModel("priced", float64Ptr(60), nil, nil, 3.0, 200000)

	burnLow, burnHigh := 100.0, 400.0
	flatLow := mkModel("flat-low-burn", float64Ptr(50), nil, nil, 0, 200000)
	flatLow.MeasuredBurnPerRequest = &burnLow
	flatHigh := mkModel("flat-high-burn", float64Ptr(50), nil, nil, 0, 200000)
	flatHigh.MeasuredBurnPerRequest = &burnHigh

	candidates := collectCandidates([]EnrichedModel{priced, flatLow, flatHigh}, role, map[string]int{}, 2, map[string]string{}, nil)
	byID := make(map[string]scoredModel, len(candidates))
	for _, c := range candidates {
		byID[c.model.OCID] = c
	}
	if len(candidates) != 3 {
		t.Fatalf("candidates = %+v, want all 3 admitted", candidates)
	}

	if got := byID["priced"].denomClass; got != denomPricedBridge {
		t.Errorf("priced.denomClass = %v, want denomPricedBridge", got)
	}
	if got := byID["flat-low-burn"].denomClass; got != denomFlatRate {
		t.Errorf("flat-low-burn.denomClass = %v, want denomFlatRate", got)
	}
	if got := byID["flat-high-burn"].denomClass; got != denomFlatRate {
		t.Errorf("flat-high-burn.denomClass = %v, want denomFlatRate", got)
	}

	// minBurn = 100 (flat-low-burn), computed over the flatRate class only.
	if got := byID["flat-low-burn"].burnDenom; got != 1.0 {
		t.Errorf("flat-low-burn.burnDenom = %v, want 1.0 (100/100, the class minimum)", got)
	}
	if got := byID["flat-high-burn"].burnDenom; got != 4.0 {
		t.Errorf("flat-high-burn.burnDenom = %v, want 4.0 (400/100)", got)
	}
}

func TestCollectCandidates_HardConstraints(t *testing.T) {
	minCtx := int64(100000)
	maxPrice := 5.0
	role := profile.Role{
		ID:            "r",
		Weights:       map[string]float64{profile.MetricIntelligence: 1.0},
		MinContext:    &minCtx,
		MaxInputPrice: &maxPrice,
	}
	models := []EnrichedModel{
		mkModel("both-ok", float64Ptr(50), nil, nil, 2.0, 200000),     // passes both bounds
		mkModel("low-ctx", float64Ptr(50), nil, nil, 2.0, 50000),      // fails min_context
		mkModel("high-price", float64Ptr(50), nil, nil, 10.0, 200000), // fails max_input_price
		mkModel("both-fail", float64Ptr(50), nil, nil, 10.0, 50000),   // fails both
	}

	candidates := collectCandidates(models, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 1 || candidates[0].model.OCID != "both-ok" {
		t.Fatalf("expected only both-ok to remain, got %+v", candidates)
	}
}

func TestCollectCandidates_ExcludeFamilyOf(t *testing.T) {
	roleB := profile.Role{ID: "B", Weights: map[string]float64{profile.MetricIntelligence: 1.0}, ExcludeFamilyOf: "A"}
	models := []EnrichedModel{
		mkModel("gpt-5.5-pro", float64Ptr(80), nil, nil, 2.0, 200000),
		mkModel("deepseek-v4-pro", float64Ptr(50), nil, nil, 2.0, 200000),
	}
	assignedFamily := map[string]string{"A": "OpenAI"}

	candidates := collectCandidates(models, roleB, map[string]int{}, 2, assignedFamily, nil)
	for _, c := range candidates {
		if deriveProvider(c.model.OCID) == "OpenAI" {
			t.Errorf("expected OpenAI family excluded, got %s", c.model.OCID)
		}
	}
	if len(candidates) != 1 || candidates[0].model.OCID != "deepseek-v4-pro" {
		t.Fatalf("unexpected candidates: %+v", candidates)
	}
}

// --- Phase 5: multi-subscription-recommendations (provider pre-filter,
// ProviderStatus visibility, buildReason subInfo fix) ---

// mkProviderModel builds an EnrichedModel carrying CLI-discovery provider
// identity (ProviderID/ProviderName), as mergeDiscovered would set on a
// genuinely distinct (non-"opencode") CLI-sourced model. Subscription is
// left unset (""), matching a CLI-only entry never touched by the OC Go/Zen
// HTTP fetch.
func mkProviderModel(providerID, providerName, ocID string, intelligence *float64, pricePerM float64) EnrichedModel {
	m := mkModel(ocID, intelligence, nil, nil, pricePerM, 200000)
	m.Subscription = ""
	m.ProviderID = providerID
	m.ProviderName = providerName
	m.ModelSlug = ocID
	if i := strings.LastIndex(m.ModelSlug, "/"); i >= 0 {
		m.ModelSlug = m.ModelSlug[i+1:]
	}
	return m
}

// TestCollectCandidates_ProviderScopeFiltersToConfiguredSet locks in design
// D10: a role scoped to a single provider only ranks within it, from a pool
// spanning three providers.
func TestCollectCandidates_ProviderScopeFiltersToConfiguredSet(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Providers: []string{"opencode"}},
	}
	ocNative := mkModel("grok-4.5", float64Ptr(70), nil, nil, 2.0, 200000) // ProviderID "" -> implicit "opencode"
	openai := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 5.0)
	kimi := mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2.6", float64Ptr(60), 3.0)

	candidates := collectCandidates([]EnrichedModel{ocNative, openai, kimi}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 1 || candidates[0].model.OCID != "grok-4.5" {
		t.Fatalf("expected only the opencode-scoped candidate, got %+v", candidates)
	}
}

// TestCollectCandidates_ProviderScopeUnsetRanksAllConfiguredProviders locks
// in role-profiles spec, Requirement: Provider Scope Default Is All
// Configured Providers.
func TestCollectCandidates_ProviderScopeUnsetRanksAllConfiguredProviders(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	ocNative := mkModel("grok-4.5", float64Ptr(70), nil, nil, 2.0, 200000)
	openai := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 5.0)
	kimi := mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2.6", float64Ptr(60), 3.0)

	candidates := collectCandidates([]EnrichedModel{ocNative, openai, kimi}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 3 {
		t.Fatalf("expected all 3 candidates when providers scope is unset, got %d: %+v", len(candidates), candidates)
	}
}

// TestCollectCandidates_ProviderScopeSurvivesCapRelaxation locks in design
// D10: provider scope applies unchanged across the max-2 -> max-3
// assignment-cap relaxation. A scoped candidate that only clears the usage
// cap at max-3 must still be included; an out-of-scope candidate must never
// appear at either cap.
func TestCollectCandidates_ProviderScopeSurvivesCapRelaxation(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Providers: []string{"openai"}},
	}
	openai := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 5.0)
	kimi := mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2.6", float64Ptr(60), 3.0)
	used := map[string]int{"openai/gpt-5.6": 2} // already at the max-2 cap
	models := []EnrichedModel{openai, kimi}

	atCapTwo := collectCandidates(models, role, used, 2, map[string]string{}, nil)
	if len(atCapTwo) != 0 {
		t.Fatalf("expected 0 candidates at cap 2 (openai at usage cap, kimi out of scope), got %+v", atCapTwo)
	}
	atCapThree := collectCandidates(models, role, used, 3, map[string]string{}, nil)
	if len(atCapThree) != 1 || atCapThree[0].model.OCID != "openai/gpt-5.6" {
		t.Fatalf("expected only the in-scope openai candidate after cap relaxation, got %+v", atCapThree)
	}
}

// TestRecommendConfig_NoMatchingProviderResolvesToFallbackReason locks in
// design D11: a role scoped to an unconfigured provider resolves through
// the existing nil-findBestModel graceful-degradation path with a
// scope-specific reason, never a panic or a fatal error — and other roles
// stay unaffected (weighted-scoring spec, Requirement: Empty Candidate Set
// Fallback, scenario "No configured provider satisfies the role's scope").
func TestRecommendConfig_NoMatchingProviderResolvesToFallbackReason(t *testing.T) {
	role := profile.Role{
		ID:         "scoped",
		Criticidad: "ALTA",
		Weights:    map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:  &profile.Selection{Providers: []string{"anthropic"}},
	}
	other := profile.Role{ID: "unscoped", Criticidad: "BAJA", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	models := []EnrichedModel{mkModel("grok-4.5", float64Ptr(70), nil, nil, 2.0, 200000)}

	assignmentCount := make(map[string]int)
	assignedFamily := make(map[string]string)

	var reason string
	if best := findBestModel(models, role, assignmentCount, assignedFamily, nil); best != nil {
		t.Fatalf("expected no candidate for the scoped role, got %+v", best)
	} else {
		reason = noModelReason(models, role, assignmentCount, assignedFamily, nil)
	}
	if !strings.Contains(reason, "provider scope") {
		t.Errorf("noModelReason() = %q, want a reason naming the provider scope", reason)
	}

	// The unaffected role still resolves normally.
	if best := findBestModel(models, other, assignmentCount, assignedFamily, nil); best == nil {
		t.Fatal("expected the unscoped role to still find a candidate")
	}
}

// TestRecommendConfig_ZeroPriceModelWithSignalCanWin supersedes the
// pre-Phase-3 test of the same fixture (renamed from
// TestRecommendConfig_ZeroPriceModelNeverWinsSurfacesFlatRateReason): the
// MODIFIED multi-provider-catalog Requirement explicitly reverses the old
// "any $0-price model is unconditionally excluded" rule. A $0-price model
// carrying a benchmark signal is now admitted as a candidate and eligible to
// win, and its provider is Ranked=true with no exclusion reason (design D-E;
// spec Scenario "A flat-rate model with measured usage is rankable, not
// excluded" — benchmark data is the same class of "other ranking signal" the
// scenario names).
func TestRecommendConfig_ZeroPriceModelWithSignalCanWin(t *testing.T) {
	zeroPriceModel := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 0)
	role := profile.Role{ID: "r", Criticidad: "ALTA", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}

	best := findBestModel([]EnrichedModel{zeroPriceModel}, role, map[string]int{}, map[string]string{}, nil)
	if best == nil || best.model.OCID != "openai/gpt-5.6" {
		t.Fatalf("expected the $0-price model with a benchmark signal to win, got %+v", best)
	}

	statuses := discoveredProviderStatuses([]EnrichedModel{zeroPriceModel})
	if len(statuses) != 1 {
		t.Fatalf("expected 1 provider status, got %d: %+v", len(statuses), statuses)
	}
	if !statuses[0].Ranked {
		t.Errorf("provider with a rankable $0-price model must be Ranked=true")
	}
	if statuses[0].ExcludedReason != "" {
		t.Errorf("ExcludedReason = %q, want empty — the model is rankable, not excluded", statuses[0].ExcludedReason)
	}
}

// TestCollectCandidates_ExcludedWithNoSignalAtAll locks in
// multi-provider-catalog spec's ADDED scenario "A flat-rate model with no
// signal at all is still excluded, distinguishably" (task 3.14): a $0-price
// model absent from stats, whose provider has no other measured models and
// no benchmark data, is excluded — the admission gate change does not admit
// a candidate the engine has nothing to rank it by.
func TestCollectCandidates_ExcludedWithNoSignalAtAll(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	noSignal := EnrichedModel{
		OCID:       "no-signal-model",
		OCName:     "no-signal-model",
		Pricing:    &Money{Prompt: 0, Completion: 0},
		Benchmarks: ModelBenchmarks{}, // no benchmark data at all
	}

	candidates := collectCandidates([]EnrichedModel{noSignal}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 0 {
		t.Fatalf("candidates = %+v, want the signal-less $0-price model excluded", candidates)
	}
}

// TestDiscoveredProviderStatuses_NoSignalReasonDistinguishableFromOthers
// locks in the "distinguishable reason" half of the same requirement: a
// provider whose only $0-price model has no signal at all gets a reason
// distinct from BOTH the retired flatRateReason text and the generic
// noPricingReason (task 3.15).
func TestDiscoveredProviderStatuses_NoSignalReasonDistinguishableFromOthers(t *testing.T) {
	noSignal := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", nil, 0)
	noSignal.Benchmarks = ModelBenchmarks{}

	statuses := discoveredProviderStatuses([]EnrichedModel{noSignal})
	if len(statuses) != 1 {
		t.Fatalf("expected 1 provider status, got %d: %+v", len(statuses), statuses)
	}
	if statuses[0].Ranked {
		t.Errorf("provider with only a signal-less $0-price model must be Ranked=false")
	}
	if statuses[0].ExcludedReason == "" || statuses[0].ExcludedReason == flatRateReason || statuses[0].ExcludedReason == noPricingReason {
		t.Errorf("ExcludedReason = %q, want a reason distinct from both flatRateReason (%q) and noPricingReason (%q)", statuses[0].ExcludedReason, flatRateReason, noPricingReason)
	}
}

// TestDiscoveredProviderStatuses_PricedProviderIsRankedNoExclusionReason is
// the counterpart regression lock: a discovered provider with at least one
// usable priced model is Ranked=true and carries no exclusion reason.
func TestDiscoveredProviderStatuses_PricedProviderIsRankedNoExclusionReason(t *testing.T) {
	priced := mkProviderModel("kimi-for-coding", "Kimi For Coding", "kimi-for-coding/kimi-k2.6", float64Ptr(60), 3.0)

	statuses := discoveredProviderStatuses([]EnrichedModel{priced})
	if len(statuses) != 1 {
		t.Fatalf("expected 1 provider status, got %d: %+v", len(statuses), statuses)
	}
	if !statuses[0].Ranked {
		t.Errorf("provider with a usable priced model must be Ranked=true")
	}
	if statuses[0].ExcludedReason != "" {
		t.Errorf("ExcludedReason = %q, want empty", statuses[0].ExcludedReason)
	}
}

// TestDiscoveredProviderStatuses_FlatRateProviderCarriesRepresentativeReferencePrice
// covers the reference-pricing display annotation (design: reference pricing
// for flat-rate/OAuth providers): when at least one $0-price model for a
// flat-rate provider carries a reference price, discoveredProviderStatuses
// picks ONE representative (the cheapest) rather than trying to average a
// heterogeneous set.
func TestDiscoveredProviderStatuses_FlatRateProviderCarriesRepresentativeReferencePrice(t *testing.T) {
	cheap := mkProviderModel("openai", "OpenAI", "openai/gpt-5-mini", nil, 0)
	cheap.ReferenceInputPerM, cheap.ReferenceOutputPerM = float64Ptr(0.15), float64Ptr(0.6)
	pricey := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", nil, 0)
	pricey.ReferenceInputPerM, pricey.ReferenceOutputPerM = float64Ptr(2.5), float64Ptr(10)

	statuses := discoveredProviderStatuses([]EnrichedModel{pricey, cheap})
	if len(statuses) != 1 {
		t.Fatalf("expected 1 provider status, got %d: %+v", len(statuses), statuses)
	}
	st := statuses[0]
	// Neither fixture carries a benchmark or measured-usage signal (design
	// D-E), so both are genuinely signal-less and stay excluded — via the
	// NEW distinguishable reason, not the retired flatRateReason (task 3.15).
	if st.ExcludedReason == "" || st.ExcludedReason == flatRateReason {
		t.Fatalf("ExcludedReason = %q, want the new no-signal reason, not empty or the retired flatRateReason (%q)", st.ExcludedReason, flatRateReason)
	}
	if st.ReferenceInputPerM == nil || st.ReferenceOutputPerM == nil {
		t.Fatalf("ReferenceInputPerM/OutputPerM = %v/%v, want both set", st.ReferenceInputPerM, st.ReferenceOutputPerM)
	}
	if *st.ReferenceInputPerM != 0.15 || *st.ReferenceOutputPerM != 0.6 {
		t.Errorf("representative reference price = %v/%v, want the cheapest (0.15/0.6)", *st.ReferenceInputPerM, *st.ReferenceOutputPerM)
	}
}

// TestDiscoveredProviderStatuses_FlatRateProviderNoReferenceMatchStaysNil is
// the graceful-degradation counterpart: no reference match for any model of
// a flat-rate provider leaves ProviderStatus's reference fields nil, exactly
// as before this feature existed.
func TestDiscoveredProviderStatuses_FlatRateProviderNoReferenceMatchStaysNil(t *testing.T) {
	zeroPriceModel := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(80), 0)

	statuses := discoveredProviderStatuses([]EnrichedModel{zeroPriceModel})
	if len(statuses) != 1 {
		t.Fatalf("expected 1 provider status, got %d: %+v", len(statuses), statuses)
	}
	if statuses[0].ReferenceInputPerM != nil || statuses[0].ReferenceOutputPerM != nil {
		t.Errorf("ReferenceInputPerM/OutputPerM = %v/%v, want nil/nil (no reference match)", statuses[0].ReferenceInputPerM, statuses[0].ReferenceOutputPerM)
	}
}

// TestBuildReason_NonOCProviderSubInfoUsesProviderName is the regression
// lock for the subInfo fix: a non-OC provider winner (e.g. a CLI-discovered
// "openai" model) must show its own provider name, never the "(Zen)"
// fallback it used to get for anything not "go"/"both".
func TestBuildReason_NonOCProviderSubInfoUsesProviderName(t *testing.T) {
	role := profile.Role{ID: "r", Description: "role desc", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	m := mkProviderModel("openai", "OpenAI", "openai/gpt-5.6", float64Ptr(72.5), 30)
	best := &scoredModel{model: m, qraw: 72.5, price: 30}

	got := buildReason(role, best, nil)
	if !strings.Contains(got, "(OpenAI)") {
		t.Errorf("buildReason() = %q, want it to contain the provider name (OpenAI), not a Zen fallback", got)
	}
	if strings.Contains(got, "(Zen)") {
		t.Errorf("buildReason() = %q, must not mislabel a non-OC provider as (Zen)", got)
	}
}

// TestFormatRecommendations_RendersProviderExclusionReason locks in the
// FormatRecommendations rendering of ProviderStatus.ExcludedReason, stated
// once per provider (design D12).
func TestFormatRecommendations_RendersProviderExclusionReason(t *testing.T) {
	providers := []ProviderStatus{
		{Name: "OpenCode Go", Configured: true, Ranked: true},
		{Name: "OpenAI", Configured: true, Ranked: false, ExcludedReason: flatRateReason},
	}

	text := FormatRecommendations(providers, nil)

	if !contains(text, "OpenAI: "+flatRateReason) {
		t.Errorf("expected the flat-rate exclusion reason rendered once for OpenAI, got:\n%s", text)
	}
	if strings.Count(text, flatRateReason) != 1 {
		t.Errorf("expected the exclusion reason stated exactly once, got:\n%s", text)
	}
}

// TestFormatRecommendations_RendersReferencePriceSuffixWhenPresent covers
// the reference-pricing display annotation: a flat-rate provider line whose
// ProviderStatus carries a representative reference price must append it,
// clearly labeled, to the existing ⚠️ warning line.
func TestFormatRecommendations_RendersReferencePriceSuffixWhenPresent(t *testing.T) {
	providers := []ProviderStatus{
		{
			Name: "OpenAI", Configured: true, Ranked: false, ExcludedReason: flatRateReason,
			ReferenceInputPerM: float64Ptr(2.5), ReferenceOutputPerM: float64Ptr(10),
		},
	}

	text := FormatRecommendations(providers, nil)

	if !contains(text, "OpenAI: "+flatRateReason) {
		t.Errorf("expected the flat-rate exclusion reason rendered for OpenAI, got:\n%s", text)
	}
	if !contains(text, "$2.50") || !contains(text, "$10.00") {
		t.Errorf("expected the reference price suffix with both figures, got:\n%s", text)
	}
}

// TestFormatRecommendations_OmitsReferencePriceSuffixWhenAbsent is the
// byte-identical guard: a flat-rate provider with no reference price set
// (the pre-existing shape, ReferenceInputPerM/OutputPerM nil) renders
// exactly like today — this is the same assertion as
// TestFormatRecommendations_RendersProviderExclusionReason, restated here to
// pin the no-regression contract explicitly for this feature.
func TestFormatRecommendations_OmitsReferencePriceSuffixWhenAbsent(t *testing.T) {
	providers := []ProviderStatus{
		{Name: "OpenAI", Configured: true, Ranked: false, ExcludedReason: flatRateReason},
	}

	text := FormatRecommendations(providers, nil)

	want := "Tu configuración actual:\n✅ OpenAI (API key configurada)\n  ⚠️  OpenAI: " + flatRateReason + "\n\nRecomendación por agente (ordenada por prioridad):\n\n"
	if text != want {
		t.Fatalf("FormatRecommendations() =\n%q\nwant\n%q", text, want)
	}
}

func TestComputeNormalized_SingleCandidateIsNeutral(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 0.6, profile.MetricCoding: 0.4}}
	candidates := []scoredModel{
		{model: mkModel("only", float64Ptr(70), float64Ptr(60), nil, 1, 100000)},
	}

	computeNormalized(role, candidates)

	want := 0.6*1.0 + 0.4*1.0
	if diff := candidates[0].qnorm - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("single-candidate qnorm = %v, want %v (neutral 1.0 on every metric)", candidates[0].qnorm, want)
	}
}

func TestComputeNormalized_AllEqualIsNeutral(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 0.6, profile.MetricCoding: 0.4}}
	candidates := []scoredModel{
		{model: mkModel("m1", float64Ptr(70), float64Ptr(50), nil, 1, 100000)},
		{model: mkModel("m2", float64Ptr(70), float64Ptr(80), nil, 1, 100000)},
		{model: mkModel("m3", float64Ptr(70), float64Ptr(30), nil, 1, 100000)},
	}

	computeNormalized(role, candidates)

	// intelligence is identical (70) across all three candidates, so it must
	// normalize to 1.0 (neutral, no division by zero) and contribute exactly
	// 0.6 to every candidate's qnorm regardless of the varying coding metric.
	for _, c := range candidates {
		if c.qnorm < 0.6-1e-9 {
			t.Errorf("%s: qnorm = %v, expected >= 0.6 (equal-metric contributes neutral 0.6)", c.model.OCID, c.qnorm)
		}
	}
}

func TestFindBestModel_CapRelaxationRecoversCandidate(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	models := []EnrichedModel{mkModel("m1", float64Ptr(50), nil, nil, 1, 100000)}
	used := map[string]int{"m1": 2} // already at cap-2

	best := findBestModel(models, role, used, map[string]string{}, nil)
	if best == nil {
		t.Fatal("expected relaxation to cap-3 to recover the candidate")
	}
	if best.model.OCID != "m1" {
		t.Errorf("got %s, want m1", best.model.OCID)
	}
}

func TestFindBestModel_ConstraintsAloneNeverRelax(t *testing.T) {
	minCtx := int64(1_000_000)
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}, MinContext: &minCtx}
	models := []EnrichedModel{mkModel("m1", float64Ptr(50), nil, nil, 1, 100000)}

	best := findBestModel(models, role, map[string]int{}, map[string]string{}, nil)
	if best != nil {
		t.Errorf("expected no candidate (hard constraint unmet even after relaxation), got %+v", best)
	}
}

func TestRecommendConfig_AssignmentCapAtThree(t *testing.T) {
	goBody := `{"data":[{"id":"deepseek-v4-pro","object":"model","created":1,"owned_by":"test"}]}`
	orBody := `{"data":[{"id":"deepseek/deepseek-v4-pro","name":"DeepSeek V4 Pro","pricing":{"prompt":"0.000000435","completion":"0.000001"},"context_length":1000000,"benchmarks":{"artificial_analysis":{"intelligence_index":44.3,"coding_index":38.2,"agentic_index":41.5}}}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models", "/zen/v1/models":
			w.Write([]byte(goBody))
		case "/api/v1/models":
			w.Write([]byte(orBody))
		}
	}))
	defer srv.Close()

	client := &Client{HTTPClient: rewriteTransport(srv), OCAPIKey: "test-key", ORAPIKey: "test-or-key"}

	_, recs, err := RecommendConfig(context.Background(), client, mustPreset(t), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	counts := map[string]int{}
	for _, r := range recs {
		if r.OCID != "" {
			counts[r.OCID]++
		}
	}
	for id, c := range counts {
		if c > 3 {
			t.Errorf("model %s assigned %d times, want <=3", id, c)
		}
	}
	if counts["deepseek-v4-pro"] != 3 {
		t.Errorf("expected exactly 3 assignments (cap after relaxation), got %d", counts["deepseek-v4-pro"])
	}
}

func TestFindBestModel_EmptyWeightsSortsByPriceAscending(t *testing.T) {
	role := profile.Role{ID: "cheap", Weights: map[string]float64{}}
	models := []EnrichedModel{
		mkModel("expensive", float64Ptr(90), nil, nil, 10, 100000),
		mkModel("cheap-model", float64Ptr(30), nil, nil, 1, 100000),
	}

	best := findBestModel(models, role, map[string]int{}, map[string]string{}, nil)
	if best == nil || best.model.OCID != "cheap-model" {
		t.Fatalf("expected cheapest model to win, got %+v", best)
	}
}

func TestFindBestModel_EmptyWeightsNullIntelligenceFallsBackTo50(t *testing.T) {
	role := profile.Role{ID: "cheap", Weights: map[string]float64{}}
	models := []EnrichedModel{
		// Tied on price; null intelligence resolves to 50.0 and must beat 40.0.
		mkModel("null-intel", nil, nil, nil, 1, 100000),
		mkModel("forty-intel", float64Ptr(40), nil, nil, 1, 100000),
	}

	best := findBestModel(models, role, map[string]int{}, map[string]string{}, nil)
	if best == nil || best.model.OCID != "null-intel" {
		t.Fatalf("expected null-intelligence (50.0 fallback) to win the tiebreak, got %+v", best)
	}
}

// --- Phase 4 (PR2a): plans, quota, frequency unit tests ---

// TestFindBestModel_QuotaCurrencyRanksHighQuotaAboveLowQuotaWinner locks in
// design Decision 2/3's exact P/C worked example: at frequency: high, C
// (cheap-abundant) wins; at frequency: low, the SAME two candidates invert
// so P (premium) wins. This inversion is the load-bearing proof that the
// saturation cap (H_sat=200) makes frequency actually reorder candidates
// (weighted-scoring spec, "quota currency ranks high-quota cheap model
// above low-quota premium model"; plan-quota-currency spec, "Higher
// frequency weight favors quota-abundant models").
func TestFindBestModel_QuotaCurrencyRanksHighQuotaAboveLowQuotaWinner(t *testing.T) {
	// ModelPlan.Shape{Input: 1} makes cost_per_request == price/1e6, so
	// TierUSD = wantRp5h * price / 200000 reproduces the original
	// map[string]int{"cand-p": 110, "cand-c": 45300} derived requests/5h
	// under each candidate's mkModel price (design: price-aware Requests
	// replaces the old static-int schema; task 3.15).
	plansTable := &plans.Table{
		Plan:      "test",
		CuratedAt: "2026-01-01",
		Models: map[string]plans.ModelPlan{
			// Keyed by executable ref (design D-D) — mkModel candidates
			// default to the "opencode-go/" provider via usageKey.
			"opencode-go/cand-p": {Shape: plans.Shape{Input: 1}, TierUSD: 110 * 3.00 / 200000},
			"opencode-go/cand-c": {Shape: plans.Shape{Input: 1}, TierUSD: 45300 * 0.15 / 200000},
		},
	}
	p := mkModel("cand-p", float64Ptr(80), nil, nil, 3.00, 200000)
	c := mkModel("cand-c", float64Ptr(50), nil, nil, 0.15, 200000)

	t.Run("frequency: high -> C wins (cheap-abundant beats premium low-quota)", func(t *testing.T) {
		role := profile.Role{
			ID:        "r",
			Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
			Selection: &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
			Frequency: profile.FrequencyHigh,
		}
		best := findBestModel([]EnrichedModel{p, c}, role, map[string]int{}, map[string]string{}, plansTable)
		if best == nil {
			t.Fatal("expected a candidate")
		}
		if best.model.OCID != "cand-c" {
			t.Errorf("winner = %s, want cand-c (score ~50.00 vs cand-p ~11.00 at frequency: high)", best.model.OCID)
		}
	})

	t.Run("frequency: low -> P wins, inverting the high-frequency winner", func(t *testing.T) {
		role := profile.Role{
			ID:        "r",
			Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
			Selection: &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
			Frequency: profile.FrequencyLow,
		}
		best := findBestModel([]EnrichedModel{p, c}, role, map[string]int{}, map[string]string{}, plansTable)
		if best == nil {
			t.Fatal("expected a candidate")
		}
		if best.model.OCID != "cand-p" {
			t.Errorf("winner = %s, want cand-p (score 80.00 vs cand-c 50.00 at frequency: low)", best.model.OCID)
		}
	})
}

// TestCollectCandidates_QuotaUntabulatedFallbackUsesPriceOverPMinBridge
// locks in plan-quota-currency spec's "Untabulated model still receives a
// comparable rank" scenario: P_min=2.0 over the constraint-filtered set,
// untabulated candidate priced 4.0 -> denominator = 4.0/2.0 = 2.0, not the
// raw usd price.
func TestCollectCandidates_QuotaUntabulatedFallbackUsesPriceOverPMinBridge(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-01-01", Models: map[string]plans.ModelPlan{}}
	cheapest := mkModel("cheapest", float64Ptr(40), nil, nil, 2.0, 200000) // P_min = 2.0
	untabulated := mkModel("untabulated", float64Ptr(65), nil, nil, 4.0, 200000)

	candidates := collectCandidates([]EnrichedModel{cheapest, untabulated}, role, map[string]int{}, 2, map[string]string{}, plansTable)

	byID := make(map[string]scoredModel, len(candidates))
	for _, c := range candidates {
		byID[c.model.OCID] = c
	}

	u, ok := byID["untabulated"]
	if !ok {
		t.Fatal("expected untabulated candidate to be present, not excluded")
	}
	if u.hasQuota {
		t.Error("expected hasQuota=false for a candidate absent from the quota table")
	}
	if u.quota != 2.0 {
		t.Errorf("untabulated denominator = %v, want 2.0 (price 4.0 / P_min 2.0)", u.quota)
	}
}

// TestPriceOf_MapsEnrichedModelPricing locks in priceOf's projection from
// EnrichedModel.Pricing into plans.Price (design: plans never imports api;
// Price is the seam), including the D5 nil-vs-present distinction for
// InputCacheRead.
func TestPriceOf_MapsEnrichedModelPricing(t *testing.T) {
	t.Run("cache-read price present -> copied, scaled to per-1M", func(t *testing.T) {
		m := EnrichedModel{
			Pricing: &Money{
				Prompt:         0.000002,
				Completion:     0.000006,
				InputCacheRead: float64Ptr(0.0000003),
			},
		}
		got := priceOf(m)
		if got.InputPerM != 2.0 {
			t.Errorf("InputPerM = %v, want 2.0", got.InputPerM)
		}
		if got.OutputPerM != 6.0 {
			t.Errorf("OutputPerM = %v, want 6.0", got.OutputPerM)
		}
		if got.CacheReadPerM == nil || *got.CacheReadPerM != 0.3 {
			t.Errorf("CacheReadPerM = %v, want 0.3", got.CacheReadPerM)
		}
	})

	t.Run("cache-read price absent -> nil, never a zero-as-default", func(t *testing.T) {
		m := EnrichedModel{
			Pricing: &Money{Prompt: 0.000002, Completion: 0.000006},
		}
		got := priceOf(m)
		if got.CacheReadPerM != nil {
			t.Errorf("CacheReadPerM = %v, want nil", got.CacheReadPerM)
		}
	})

	t.Run("nil Pricing -> zero Price, no panic", func(t *testing.T) {
		got := priceOf(EnrichedModel{})
		if got.InputPerM != 0 || got.OutputPerM != 0 || got.CacheReadPerM != nil {
			t.Errorf("priceOf(nil Pricing) = %+v, want zero Price", got)
		}
	})
}

// TestCollectCandidates_CuratedNilPriceExcludedNoPanic locks in design D3:
// a candidate curated in the plans table but with a nil Pricing never
// reaches resolveQuotaDenominators or the price/P_min fallback bridge — the
// existing nil-price hard-constraint gate in collectCandidates excludes it
// before any quota-currency logic runs, so it never panics and never
// silently appears in the candidate set.
func TestCollectCandidates_CuratedNilPriceExcludedNoPanic(t *testing.T) {
	role := profile.Role{
		ID:        "r",
		Weights:   map[string]float64{profile.MetricIntelligence: 1.0},
		Selection: &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	plansTable := &plans.Table{
		Plan:      "test",
		CuratedAt: "2026-01-01",
		Models: map[string]plans.ModelPlan{
			"muse-spark-1.2-contributor": {Shape: plans.Shape{Input: 620, Cached: 71400, Output: 300}, CacheReadRatio: 0.02, TierUSD: 60},
		},
	}
	noPriceModel := EnrichedModel{
		OCID:       "muse-spark-1.2-contributor",
		OCName:     "muse-spark-1.2-contributor",
		Pricing:    nil, // curated in the table, but no live price source match (design D3)
		Benchmarks: ModelBenchmarks{Intelligence: float64Ptr(50)},
	}
	priced := mkModel("priced-model", float64Ptr(60), nil, nil, 3.0, 200000)

	var candidates []scoredModel
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("collectCandidates panicked on a curated-but-nil-price model: %v", r)
			}
		}()
		candidates = collectCandidates([]EnrichedModel{noPriceModel, priced}, role, map[string]int{}, 2, map[string]string{}, plansTable)
	}()

	for _, c := range candidates {
		if c.model.OCID == "muse-spark-1.2-contributor" {
			t.Fatal("expected curated-but-nil-price model to be absent from candidates, found it")
		}
	}
	if len(candidates) != 1 || candidates[0].model.OCID != "priced-model" {
		t.Fatalf("expected exactly the priced model to remain a candidate, got %+v", candidates)
	}
}

// TestFindBestModel_FrequencyHasNoEffectUnderUSDCurrency locks in
// role-profiles spec's "Frequency ignored under usd currency" scenario:
// changing frequency must not change the winner (or anything) when the
// effective currency is usd.
func TestFindBestModel_FrequencyHasNoEffectUnderUSDCurrency(t *testing.T) {
	a := mkModel("model-a", float64Ptr(72.5), nil, nil, 30, 200000)
	b := mkModel("model-b", float64Ptr(52.1), nil, nil, 0.95, 200000)

	roleHigh := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}, Frequency: profile.FrequencyHigh}
	roleLow := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}, Frequency: profile.FrequencyLow}

	bestHigh := findBestModel([]EnrichedModel{a, b}, roleHigh, map[string]int{}, map[string]string{}, nil)
	bestLow := findBestModel([]EnrichedModel{a, b}, roleLow, map[string]int{}, map[string]string{}, nil)

	if bestHigh == nil || bestLow == nil {
		t.Fatal("expected candidates in both cases")
	}
	if bestHigh.model.OCID != bestLow.model.OCID {
		t.Errorf("frequency changed the winner under usd currency: high=%s low=%s", bestHigh.model.OCID, bestLow.model.OCID)
	}
	if bestHigh.model.OCID != "model-b" {
		t.Errorf("winner = %s, want model-b (raw ratio unaffected by frequency under usd)", bestHigh.model.OCID)
	}
}

// TestBuildReason_QuotaTabulatedContainsCuratedDate locks in
// plan-quota-derivation's Staleness Surfacing requirement: the reason
// carries the table's curation date, phrased as when the shape/tier inputs
// were curated (never as a measurement of the shown request count, since
// that count is now derived at request time from live pricing).
func TestBuildReason_QuotaTabulatedContainsCuratedDate(t *testing.T) {
	role := profile.Role{
		ID:          "r",
		Description: "role desc",
		Weights:     map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:   &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	// buildReason now reads best.reqPer5H directly (cached by
	// resolveQuotaDenominators) instead of re-deriving via
	// plansTable.Requests, so the table itself no longer needs a "model-a"
	// entry — only CuratedAt and a non-nil table matter here (task 3.17).
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-08-01", Models: map[string]plans.ModelPlan{}}
	m := mkModel("model-a", float64Ptr(80), nil, nil, 3.0, 200000)
	best := &scoredModel{model: m, qraw: 80, price: 3.0, quota: 7.27, hasQuota: true, reqPer5H: 110}

	got := buildReason(role, best, plansTable)
	if !strings.Contains(got, "2026-08-01") {
		t.Errorf("buildReason() = %q, want it to contain the curation date 2026-08-01", got)
	}
	if !strings.Contains(got, "110 req/5h") {
		t.Errorf("buildReason() = %q, want it to contain the requests_per_5h quota", got)
	}
	if !strings.Contains(got, "derivado del precio actual") {
		t.Errorf("buildReason() = %q, want it to state the quota was derived from the current price", got)
	}
	if strings.Contains(got, "medido") {
		t.Errorf("buildReason() = %q, must NOT claim the request count was measured", got)
	}
}

// TestBuildReason_QuotaFallbackOmitsCuratedDate locks in
// plan-quota-derivation's Staleness Surfacing requirement: a price-fallback
// winner's reason omits the curation date and any curated/measured quota
// claim entirely. The "quota not published" wording (task 3.10/3.11) is the
// ADDED Requirement's exact phrase, in Spanish matching this function's
// existing user-facing text — superseding this branch's pre-Phase-3
// "sin datos de cuota" text.
func TestBuildReason_QuotaFallbackOmitsCuratedDate(t *testing.T) {
	role := profile.Role{
		ID:          "r",
		Description: "role desc",
		Weights:     map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:   &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-08-01", Models: map[string]plans.ModelPlan{}}
	m := mkModel("model-untabulated", float64Ptr(65), nil, nil, 4.0, 200000)
	best := &scoredModel{model: m, qraw: 65, price: 4.0, quota: 2.0, hasQuota: false}

	got := buildReason(role, best, plansTable)
	if strings.Contains(got, "2026-08-01") {
		t.Errorf("buildReason() = %q, must NOT contain a curation date for a fallback winner", got)
	}
	if !strings.Contains(got, "cuota no publicada") {
		t.Errorf("buildReason() = %q, want it to state \"cuota no publicada\" (quota not published)", got)
	}
	if strings.Contains(got, "req/5h") {
		t.Errorf("buildReason() = %q, must NOT show a projected request count (plan-quota-currency spec, ADDED Requirement: Quota Not Published State)", got)
	}
	if strings.Contains(got, "medido") {
		t.Errorf("buildReason() = %q, must NOT use \"medido\" wording", got)
	}
}

// TestBuildReason_MeasuredFreshnessNotCuratedAt locks in design D-F's
// correction: a measured/averaged-shape winner's freshness claim cites the
// measurement window, never plansTable.CuratedAt — attributing a measured
// shape to a curation date is the "wrong number carrying a freshness claim"
// the proposal rejects (task 3.12/3.13).
func TestBuildReason_MeasuredFreshnessNotCuratedAt(t *testing.T) {
	role := profile.Role{
		ID:          "r",
		Description: "role desc",
		Weights:     map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:   &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-08-01", Models: map[string]plans.ModelPlan{}}
	m := mkModel("model-a", float64Ptr(80), nil, nil, 3.0, 200000)
	m.MeasuredShapeSource = ShapeMeasured.String()
	best := &scoredModel{model: m, qraw: 80, price: 3.0, quota: 7.27, hasQuota: true, reqPer5H: 110}

	got := buildReason(role, best, plansTable)
	if strings.Contains(got, "2026-08-01") {
		t.Errorf("buildReason() = %q, must NOT cite plansTable.CuratedAt for a measured-shape winner", got)
	}
	if !strings.Contains(got, "110 req/5h") {
		t.Errorf("buildReason() = %q, want it to still contain the requests_per_5h quota", got)
	}
	if !strings.Contains(got, "medid") {
		t.Errorf("buildReason() = %q, want it to state the shape was measured", got)
	}
}

// TestBuildReason_ProviderAverageFreshnessLabelledEstimate triangulates
// TestBuildReason_MeasuredFreshnessNotCuratedAt with the OTHER ShapeSource
// (design D-F's table): a provider-averaged shape must never be presented
// as measured — its reason text says "estimado" and never "medido", and
// still never cites plansTable.CuratedAt.
func TestBuildReason_ProviderAverageFreshnessLabelledEstimate(t *testing.T) {
	role := profile.Role{
		ID:          "r",
		Description: "role desc",
		Weights:     map[string]float64{profile.MetricIntelligence: 1.0},
		Selection:   &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyQuota},
	}
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-08-01", Models: map[string]plans.ModelPlan{}}
	m := mkModel("model-a", float64Ptr(80), nil, nil, 3.0, 200000)
	m.MeasuredShapeSource = ShapeProviderAverage.String()
	best := &scoredModel{model: m, qraw: 80, price: 3.0, quota: 7.27, hasQuota: true, reqPer5H: 110}

	got := buildReason(role, best, plansTable)
	if strings.Contains(got, "2026-08-01") {
		t.Errorf("buildReason() = %q, must NOT cite plansTable.CuratedAt for a provider-averaged winner", got)
	}
	if !strings.Contains(got, "estimad") {
		t.Errorf("buildReason() = %q, want it to state the shape is an estimate", got)
	}
	if strings.Contains(got, "medid") {
		t.Errorf("buildReason() = %q, must NOT present a provider average as measured", got)
	}
}

// --- Phase 2 (live-quota-derivation): characterization tests pinning
// resolveQuotaDenominators' current behavior against the still-static
// map[string]int table, as a RED safety net ahead of Phase 3's price-aware
// rewrite. These are approval tests: they describe today's reality, not a
// new requirement, so they must PASS immediately (strict-tdd.md, "Approval
// Testing").

// TestResolveQuotaDenominators_SaturationCapAndHeadroom locks in the
// saturating affordability formula
// H_sat / min(requests_per_5h / frequency_weight, H_sat) directly, isolating
// the saturation-cap boundary and the frequency-weighted threshold crossing
// that the 5 existing indirect quota tests (via findBestModel/buildReason)
// don't exercise in isolation.
func TestResolveQuotaDenominators_SaturationCapAndHeadroom(t *testing.T) {
	tests := []struct {
		name          string
		frequency     string
		requestsPer5h int
		wantQuota     float64
	}{
		{"saturating: requests well above H_sat cap yields quota 1", "", 300, 1.0},
		{"exactly at H_sat boundary: cap does not engage but quota is still 1", "", 200, 1.0},
		{"scarce: headroom below H_sat yields quota above 1", "", 50, 4.0},
		{"high frequency weight pushes rp5h above threshold: saturates", profile.FrequencyHigh, 1000, 1.0},
		{"high frequency weight keeps rp5h below threshold: scarce", profile.FrequencyHigh, 400, 2.0},
		{"low frequency weight amplifies scarce headroom", profile.FrequencyLow, 40, 1.25},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ocID := "model-x"
			// Shape{Input: 200000} against the model's price 5.0 makes
			// cost_per_request == 200000*5.0/1e6 == 1.0 exactly, so
			// TierUSD == requestsPer5h*5 reproduces the exact
			// requestsPer5h value the old static-int table stored (task
			// 2.1's schema is now price-derived, same scenario intent).
			// Keyed by executable ref (design D-D) — mkModel candidates
			// default to the "opencode-go/" provider via usageKey.
			plansTable := &plans.Table{
				Plan:      "test",
				CuratedAt: "2026-01-01",
				Models: map[string]plans.ModelPlan{
					"opencode-go/" + ocID: {Shape: plans.Shape{Input: 200000}, TierUSD: float64(tt.requestsPer5h) * 5},
				},
			}
			model := mkModel(ocID, float64Ptr(70), nil, nil, 5.0, 200000)
			role := profile.Role{ID: "r", Frequency: tt.frequency}
			candidates := []scoredModel{{model: model, qraw: 70, price: 5.0}}

			resolveQuotaDenominators(candidates, role, plansTable)

			if !candidates[0].hasQuota {
				t.Errorf("hasQuota = false, want true for a tabulated model")
			}
			if candidates[0].quota != tt.wantQuota {
				t.Errorf("quota = %v, want %v", candidates[0].quota, tt.wantQuota)
			}
		})
	}
}

// TestResolveQuotaDenominators_UntabulatedFallback locks in the price/P_min
// bridge directly, over a candidate set that mixes a tabulated model with
// two untabulated ones, proving P_min is computed once over the whole set
// (not just the untabulated candidates).
func TestResolveQuotaDenominators_UntabulatedFallback(t *testing.T) {
	role := profile.Role{ID: "r"}
	// Shape{Input: 1000000} against the model's price 1.0 makes
	// cost_per_request == 1000000*1.0/1e6 == 1.0 exactly, so TierUSD == 500
	// reproduces the old table's exact "tabulated-model": 100 value.
	// Keyed by executable ref (design D-D) — mkModel candidates default to
	// the "opencode-go/" provider via usageKey.
	plansTable := &plans.Table{
		Plan:      "test",
		CuratedAt: "2026-01-01",
		Models: map[string]plans.ModelPlan{
			"opencode-go/tabulated-model": {Shape: plans.Shape{Input: 1000000}, TierUSD: 500},
		},
	}

	tabulated := mkModel("tabulated-model", float64Ptr(80), nil, nil, 1.0, 200000) // cheapest -> P_min = 1.0
	untabulatedMid := mkModel("untabulated-mid", float64Ptr(60), nil, nil, 3.0, 200000)
	untabulatedExpensive := mkModel("untabulated-expensive", float64Ptr(50), nil, nil, 5.0, 200000)

	candidates := []scoredModel{
		{model: tabulated, qraw: 80, price: 1.0},
		{model: untabulatedMid, qraw: 60, price: 3.0},
		{model: untabulatedExpensive, qraw: 50, price: 5.0},
	}

	resolveQuotaDenominators(candidates, role, plansTable)

	byID := make(map[string]scoredModel, len(candidates))
	for _, c := range candidates {
		byID[c.model.OCID] = c
	}

	if tab := byID["tabulated-model"]; !tab.hasQuota {
		t.Error("hasQuota = false for a tabulated model, want true")
	}

	mid := byID["untabulated-mid"]
	if mid.hasQuota {
		t.Error("hasQuota = true for an untabulated model, want false")
	}
	if mid.quota != 3.0 {
		t.Errorf("quota = %v, want 3.0 (price 3.0 / P_min 1.0)", mid.quota)
	}

	expensive := byID["untabulated-expensive"]
	if expensive.hasQuota {
		t.Error("hasQuota = true for an untabulated model, want false")
	}
	if expensive.quota != 5.0 {
		t.Errorf("quota = %v, want 5.0 (price 5.0 / P_min 1.0)", expensive.quota)
	}
}

// TestResolveQuotaDenominators_NilTableAllFallback locks in that a nil
// plansTable degrades every candidate to the price/P_min fallback, without
// consulting any table (the caller-facing contract collectCandidates
// depends on for a role that never resolved a table).
func TestResolveQuotaDenominators_NilTableAllFallback(t *testing.T) {
	role := profile.Role{ID: "r"}
	a := mkModel("model-a", float64Ptr(80), nil, nil, 2.0, 200000) // P_min = 2.0
	b := mkModel("model-b", float64Ptr(60), nil, nil, 6.0, 200000)

	candidates := []scoredModel{
		{model: a, qraw: 80, price: 2.0},
		{model: b, qraw: 60, price: 6.0},
	}

	resolveQuotaDenominators(candidates, role, nil)

	for _, c := range candidates {
		if c.hasQuota {
			t.Errorf("candidate %s: hasQuota = true with a nil plansTable, want false", c.model.OCID)
		}
	}
	if candidates[0].quota != 1.0 {
		t.Errorf("candidates[0].quota = %v, want 1.0 (price 2.0 / P_min 2.0)", candidates[0].quota)
	}
	if candidates[1].quota != 3.0 {
		t.Errorf("candidates[1].quota = %v, want 3.0 (price 6.0 / P_min 2.0)", candidates[1].quota)
	}
}

// TestResolveQuotaDenominators_EmptySliceNoPanic locks in that an empty
// candidate slice returns immediately without panicking (e.g. dividing by
// an infinite P_min) — collectCandidates can call this with zero
// constraint-surviving candidates.
func TestResolveQuotaDenominators_EmptySliceNoPanic(t *testing.T) {
	role := profile.Role{ID: "r"}
	plansTable := &plans.Table{Plan: "test", CuratedAt: "2026-01-01", Models: map[string]plans.ModelPlan{}}

	candidates := []scoredModel{}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("resolveQuotaDenominators panicked on an empty candidate slice: %v", r)
		}
	}()
	resolveQuotaDenominators(candidates, role, plansTable)

	if len(candidates) != 0 {
		t.Errorf("candidates length = %d, want 0 (unchanged)", len(candidates))
	}
}

// TestRecommendConfig_GoldenParity re-runs the Phase 3 fixed mock models
// through the refactored (Profile-driven) engine and asserts the output is
// byte-for-byte identical to the pre-refactor golden captured in
// testdata/gentle-ai.golden. This is the KEY parity guard for the whole
// change.
func TestRecommendConfig_GoldenParity(t *testing.T) {
	ocBody, err := os.ReadFile("testdata/gentle_ai_mock_oc.json")
	if err != nil {
		t.Fatalf("reading oc fixture: %v", err)
	}
	orBody, err := os.ReadFile("testdata/gentle_ai_mock_or.json")
	if err != nil {
		t.Fatalf("reading or fixture: %v", err)
	}
	want, err := os.ReadFile("testdata/gentle-ai.golden")
	if err != nil {
		t.Fatalf("reading golden: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models", "/zen/v1/models":
			w.Write(ocBody)
		case "/api/v1/models":
			w.Write(orBody)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := &Client{HTTPClient: rewriteTransport(srv), OCAPIKey: "test-key", ORAPIKey: "test-or-key"}

	providers, recs, err := RecommendConfig(context.Background(), client, mustPreset(t), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := FormatRecommendations(providers, recs)
	if got != string(want) {
		t.Fatalf("golden parity mismatch (byte-for-byte required):\n--- got ---\n%s\n--- want ---\n%s", got, string(want))
	}
}

// TestGentleAIPreset_SingleWeightBypassesNormalization asserts every
// gentle-ai preset role has exactly one weight at 1.0 (or is a
// price-minimizing empty-weights role) and that Qraw equals the raw
// benchmark value, with normalization never engaging.
func TestGentleAIPreset_SingleWeightBypassesNormalization(t *testing.T) {
	prof := mustPreset(t)

	for _, role := range prof.Roles {
		if len(role.Weights) == 0 {
			continue // price-minimizing roles (former "cheapest") carry no weights.
		}
		if len(role.Weights) != 1 {
			t.Errorf("role %q: expected exactly 1 weight, got %d", role.ID, len(role.Weights))
			continue
		}
		for metric, w := range role.Weights {
			if w != 1.0 {
				t.Errorf("role %q: weight for %s = %v, want 1.0", role.ID, metric, w)
			}
		}
	}

	role := profile.Role{ID: "orchestrator", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}
	models := []EnrichedModel{mkModel("m1", float64Ptr(72.5), nil, nil, 5, 100000)}

	candidates := collectCandidates(models, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(candidates))
	}
	if candidates[0].qraw != 72.5 {
		t.Errorf("qraw = %v, want 72.5 (raw benchmark value)", candidates[0].qraw)
	}

	computeNormalized(role, candidates)
	if candidates[0].qnorm != 0 {
		t.Errorf("qnorm = %v, want 0 (normalization never engages for single-weight roles)", candidates[0].qnorm)
	}
}

// TestCrossClassWinner_QualityOnlyTiebreak locks in design D-E: class
// winners rank within class using the unchanged comparators, then the
// overall winner is picked by comparing ONLY the class winners on qraw — the
// one commensurable axis across a token-burn ratio and a dollar-price ratio.
// A naive single sort across all candidates' ratios would pick the
// pricedBridge candidate here (ratio 1000 vs 90); the cross-class algorithm
// must pick the flatRate candidate instead (qraw 90 vs 10), proving the two
// algorithms genuinely diverge (task 3.8/3.9).
func TestCrossClassWinner_QualityOnlyTiebreak(t *testing.T) {
	role := profile.Role{ID: "r", Weights: map[string]float64{profile.MetricIntelligence: 1.0}}

	cheapPriced := mkModel("cheap-priced", float64Ptr(10), nil, nil, 0.01, 200000) // ratio 10/0.01 = 1000
	burn := 50.0
	flatRate := mkModel("flat-rate", float64Ptr(90), nil, nil, 0, 200000) // ratio 90/1.0 = 90 (sole flatRate candidate, minBurn=burn itself)
	flatRate.MeasuredBurnPerRequest = &burn

	top := findTopModels([]EnrichedModel{cheapPriced, flatRate}, role, map[string]int{}, map[string]string{}, nil)
	if len(top) != 2 {
		t.Fatalf("top = %+v, want 2 candidates", top)
	}
	if top[0].model.OCID != "flat-rate" {
		t.Fatalf("winner = %s, want flat-rate (qraw 90 beats cheap-priced's qraw 10 in the cross-class comparison, despite cheap-priced's much higher within-class ratio)", top[0].model.OCID)
	}
}

func TestFindTopModels_SingleCandidateDegradesGracefully(t *testing.T) {
	role := profile.Role{ID: "single", Weights: map[string]float64{profile.MetricIntelligence: 1}}
	models := []EnrichedModel{mkModel("only", float64Ptr(70), nil, nil, 1, 100000)}
	top := findTopModels(models, role, map[string]int{}, map[string]string{}, nil)
	if len(top) != 1 {
		t.Fatalf("top candidates = %d, want 1", len(top))
	}
	rec := recommendationFromScored(role, top[0], nil, nil)
	if rec.RunnerUp != nil || rec.ScoreBreakdown == nil {
		t.Fatalf("single-candidate recommendation = %+v, want breakdown and no runner-up", rec)
	}
}

func TestNoModelReason_NilSelectionDegradesGracefully(t *testing.T) {
	role := profile.Role{ID: "empty", Weights: map[string]float64{profile.MetricIntelligence: 1}}
	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("noModelReason panicked for a role without candidates or Selection: %v", recovered)
		}
	}()
	if got := noModelReason(nil, role, map[string]int{}, map[string]string{}, nil); got != genericNoModelReason {
		t.Errorf("noModelReason() = %q, want %q", got, genericNoModelReason)
	}
}
