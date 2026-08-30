package plans

import (
	"math"
	"strings"
	"testing"
)

func float64Ptr(v float64) *float64 { return &v }

// --- Task 3.2: TestParseTable — valid / bad curated_at / malformed YAML ---

func TestParseTable(t *testing.T) {
	const validYAML = `
plan: test-plan
curated_at: "2026-08-01"
tier_usd: 60
cache_read_ratio: 0.1
`
	const badDateYAML = `
plan: test-plan
curated_at: "not-a-date"
`
	const malformedYAML = `plan: [this is not: valid yaml`

	tests := []struct {
		name        string
		data        string
		wantErr     bool
		errContains string
	}{
		{"valid table parses", validYAML, false, ""},
		{"bad curated_at date is rejected", badDateYAML, true, "invalid curated_at"},
		{"malformed YAML is rejected", malformedYAML, true, "parsing plan table YAML"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTable([]byte(tt.data))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseTable() error = nil, want error containing %q", tt.errContains)
				}
				if !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("parseTable() error = %q, want it to contain %q", err.Error(), tt.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTable() unexpected error: %v", err)
			}
			if got.Plan != "test-plan" {
				t.Errorf("Plan = %q, want %q", got.Plan, "test-plan")
			}
			if got.CuratedAt != "2026-08-01" {
				t.Errorf("CuratedAt = %q, want %q", got.CuratedAt, "2026-08-01")
			}
			if got.TierUSD != 60 {
				t.Errorf("TierUSD = %v, want 60", got.TierUSD)
			}
			if got.CacheReadRatio != 0.1 {
				t.Errorf("CacheReadRatio = %v, want 0.1", got.CacheReadRatio)
			}
		})
	}
}

// TestParseTable_ReducedSchema locks in the MODIFIED Embedded Quota Table
// requirement (plan-quota-currency spec): the table now carries per-plan
// tier_usd, cache_read_ratio, and a multipliers map keyed by ocID — never a
// per-model shape. Models stays present as a Go field for the derived
// (WithMeasuredShapes) table, but it is no longer YAML-populated (tasks.md
// 2a.1).
func TestParseTable_ReducedSchema(t *testing.T) {
	const reducedYAML = `
plan: test-plan
curated_at: "2026-08-01"
tier_usd: 60
cache_read_ratio: 0.1
multipliers:
  hy3: 8
`
	got, err := parseTable([]byte(reducedYAML))
	if err != nil {
		t.Fatalf("parseTable() unexpected error: %v", err)
	}
	if got.TierUSD != 60 {
		t.Errorf("TierUSD = %v, want 60", got.TierUSD)
	}
	if got.CacheReadRatio != 0.1 {
		t.Errorf("CacheReadRatio = %v, want 0.1", got.CacheReadRatio)
	}
	if got.Multipliers["hy3"] != 8 {
		t.Errorf("Multipliers[%q] = %v, want 8", "hy3", got.Multipliers["hy3"])
	}
	if len(got.Models) != 0 {
		t.Errorf("Models = %v, want empty — the reduced schema is no longer YAML-populated", got.Models)
	}
}

// TestWithMeasuredShapes locks in design D-D: WithMeasuredShapes returns a
// NEW Table whose Models map has one ModelPlan per input ref — Shape comes
// from the measured input, CacheReadRatio/TierUSD come from the plan's own
// defaults, and Multiplier resolves to Multipliers[ref] or 1 when absent
// (tasks.md 2a.3). It must not mutate the receiver (design D-D; hard
// constraint: CostPerRequest/Requests stay byte-for-byte unchanged).
func TestWithMeasuredShapes(t *testing.T) {
	base := &Table{
		Plan:           "test-plan",
		CuratedAt:      "2026-08-01",
		TierUSD:        60,
		CacheReadRatio: 0.1,
		Multipliers:    map[string]float64{"opencode-go/hy3": 8},
	}

	shapes := map[string]Shape{
		"opencode-go/hy3":      {Input: 830, Cached: 71500, Output: 295},
		"opencode-go/grok-4.5": {Input: 1100, Cached: 71500, Output: 220},
	}

	derived := base.WithMeasuredShapes(shapes)

	if derived == base {
		t.Fatal("WithMeasuredShapes() returned the receiver, want a new *Table")
	}
	if len(base.Models) != 0 {
		t.Errorf("receiver Models = %v, want unchanged (empty) — WithMeasuredShapes must not mutate the receiver", base.Models)
	}

	hy3, ok := derived.Models["opencode-go/hy3"]
	if !ok {
		t.Fatal(`expected "opencode-go/hy3" in derived.Models`)
	}
	if hy3.Shape != shapes["opencode-go/hy3"] {
		t.Errorf("hy3.Shape = %+v, want %+v (measured input)", hy3.Shape, shapes["opencode-go/hy3"])
	}
	if hy3.CacheReadRatio != 0.1 {
		t.Errorf("hy3.CacheReadRatio = %v, want plan default 0.1", hy3.CacheReadRatio)
	}
	if hy3.TierUSD != 60 {
		t.Errorf("hy3.TierUSD = %v, want plan default 60", hy3.TierUSD)
	}
	if hy3.Multiplier != 8 {
		t.Errorf("hy3.Multiplier = %v, want 8 (from Multipliers map)", hy3.Multiplier)
	}

	grok, ok := derived.Models["opencode-go/grok-4.5"]
	if !ok {
		t.Fatal(`expected "opencode-go/grok-4.5" in derived.Models`)
	}
	if grok.Multiplier != 1 {
		t.Errorf("grok.Multiplier = %v, want 1 (absent from Multipliers defaults to 1)", grok.Multiplier)
	}
	if grok.CacheReadRatio != 0.1 || grok.TierUSD != 60 {
		t.Errorf("grok CacheReadRatio/TierUSD = %v/%v, want plan defaults 0.1/60", grok.CacheReadRatio, grok.TierUSD)
	}

	if len(derived.Models) != 2 {
		t.Errorf("len(derived.Models) = %d, want 2 (one entry per input ref)", len(derived.Models))
	}
}

// TestWithMeasuredShapes_MultiplierKeyedByBareOCID locks in the FIRST TASK
// defect fix carried in from PR 2a's deviation note 3: the embedded
// opencode-zen-go.yaml curates `multipliers` by bare ocID (`hy3: 8`, matching
// the Multipliers field's own doc comment, "Keyed by ocID"), but the shapes
// map WithMeasuredShapes is fed at runtime is keyed by the executable
// "providerID/slug" ref (design D-D's key-space fix for Models). Before this
// fix, WithMeasuredShapes looked up Multipliers[ref] directly, so a real
// candidate ref like "opencode-go/hy3" never matched the bare "hy3" key and
// silently fell back to multiplier 1 — a wrong quota number with no error.
//
// Decision (recorded in tasks.md): Multipliers stays keyed by bare ocID, not
// executable ref. It is the sole per-model curated input in a table that is
// already scoped to one plan (this file), and the shipped YAML plus this
// field's own doc comment already committed to that convention in PR 2a.
// The fix is on the read side: WithMeasuredShapes now tries the ref verbatim
// first (so a caller who intentionally curates Multipliers by full ref, as
// the pre-existing TestWithMeasuredShapes case below does, keeps working),
// then falls back to the ref's bare trailing path segment.
func TestWithMeasuredShapes_MultiplierKeyedByBareOCID(t *testing.T) {
	table, err := OpenCodeZenGo()
	if err != nil {
		t.Fatalf("OpenCodeZenGo() error: %v", err)
	}

	derived := table.WithMeasuredShapes(map[string]Shape{
		"opencode-go/hy3": {Input: 830, Cached: 71500, Output: 295},
	})

	hy3, ok := derived.Models["opencode-go/hy3"]
	if !ok {
		t.Fatal(`expected "opencode-go/hy3" in derived.Models`)
	}
	if hy3.Multiplier != 8 {
		t.Errorf("hy3.Multiplier = %v, want 8 (bare-ocID Multipliers[%q] entry in the embedded YAML)", hy3.Multiplier, "hy3")
	}
}

// --- Task 3.4/3.5: TestCostPerRequest golden values + D5 fallback ---

func TestCostPerRequest(t *testing.T) {
	table := &Table{
		Plan:      "test",
		CuratedAt: "2026-08-01",
		Models: map[string]ModelPlan{
			"grok-4.5":         {Shape: Shape{Input: 1100, Cached: 71500, Output: 220}, CacheReadRatio: 0.15, TierUSD: 15},
			"hy3":              {Shape: Shape{Input: 830, Cached: 71500, Output: 295}, CacheReadRatio: 0.25, TierUSD: 60, Multiplier: 8},
			"deepseek-v4-pro":  {Shape: Shape{Input: 750, Cached: 82000, Output: 290}, CacheReadRatio: 0.033333, TierUSD: 15},
			"zero-price-model": {Shape: Shape{Input: 100, Cached: 1000, Output: 50}, TierUSD: 15},
		},
	}

	tests := []struct {
		name     string
		ocID     string
		price    Price
		wantCost float64
		wantOK   bool
	}{
		{
			name:     "Grok 4.5 — golden $0.02497",
			ocID:     "grok-4.5",
			price:    Price{InputPerM: 2.00, OutputPerM: 6.00, CacheReadPerM: float64Ptr(0.30)},
			wantCost: 0.02497,
			wantOK:   true,
		},
		{
			name:     "Hy3 — golden $0.0027898",
			ocID:     "hy3",
			price:    Price{InputPerM: 0.14, OutputPerM: 0.58, CacheReadPerM: float64Ptr(0.035)},
			wantCost: 0.0027898,
			wantOK:   true,
		},
		{
			name:     "DeepSeek V4 Pro off-peak — golden $0.0028732",
			ocID:     "deepseek-v4-pro",
			price:    Price{InputPerM: 0.66, OutputPerM: 1.98, CacheReadPerM: float64Ptr(0.022)},
			wantCost: 0.0028732,
			wantOK:   true,
		},
		{
			name:   "untabulated ocID -> ok=false",
			ocID:   "does-not-exist",
			price:  Price{InputPerM: 1, OutputPerM: 1, CacheReadPerM: float64Ptr(1)},
			wantOK: false,
		},
		{
			name:   "zero price throughout -> non-positive cost -> ok=false",
			ocID:   "zero-price-model",
			price:  Price{InputPerM: 0, OutputPerM: 0, CacheReadPerM: float64Ptr(0)},
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCost, gotOK := table.CostPerRequest(tt.ocID, tt.price)
			if gotOK != tt.wantOK {
				t.Fatalf("CostPerRequest() ok = %v, want %v", gotOK, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if math.Abs(gotCost-tt.wantCost) > 1e-6 {
				t.Errorf("CostPerRequest() = %v, want %v", gotCost, tt.wantCost)
			}
		})
	}
}

// TestCostPerRequest_CacheReadFallback locks in design D5: a live
// CacheReadPerM is used verbatim when the price source reports one; when it
// is nil, InputPerM*CacheReadRatio is used instead; an explicit 0 is honored
// (never overridden by the ratio).
func TestCostPerRequest_CacheReadFallback(t *testing.T) {
	table := &Table{
		Plan:      "test",
		CuratedAt: "2026-08-01",
		Models: map[string]ModelPlan{
			"model-x": {Shape: Shape{Input: 100, Cached: 1000, Output: 50}, CacheReadRatio: 0.2, TierUSD: 15},
		},
	}

	tests := []struct {
		name          string
		cacheReadPerM *float64
		wantCost      float64
	}{
		{
			name:          "live cache-read price present -> used directly",
			cacheReadPerM: float64Ptr(0.5),
			// cost = (100*1 + 1000*0.5 + 50*2)/1e6 = (100+500+100)/1e6 = 0.0007
			wantCost: 0.0007,
		},
		{
			name:          "nil cache-read price -> input*ratio fallback",
			cacheReadPerM: nil,
			// cacheReadPerM = 1*0.2 = 0.2; cost = (100*1 + 1000*0.2 + 50*2)/1e6 = (100+200+100)/1e6 = 0.0004
			wantCost: 0.0004,
		},
		{
			name:          "explicit 0 cache-read price is honored, not overridden by ratio",
			cacheReadPerM: float64Ptr(0),
			// cost = (100*1 + 1000*0 + 50*2)/1e6 = (100+0+100)/1e6 = 0.0002
			wantCost: 0.0002,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			price := Price{InputPerM: 1, OutputPerM: 2, CacheReadPerM: tt.cacheReadPerM}
			gotCost, ok := table.CostPerRequest("model-x", price)
			if !ok {
				t.Fatal("CostPerRequest() ok = false, want true")
			}
			if math.Abs(gotCost-tt.wantCost) > 1e-9 {
				t.Errorf("CostPerRequest() = %v, want %v", gotCost, tt.wantCost)
			}
		})
	}
}

// TestCostPerRequest_ByteIdenticalArithmetic and
// TestRequests_ByteIdenticalArithmetic are the mandated golden-value
// regression for the central constraint of this slice (design D-D; hard
// constraint from tasks.md 2a.5): CostPerRequest (plans.go:116-132) and
// Requests (plans.go:143-161) must be byte-for-byte unchanged whether a
// ModelPlan comes from a hand-built Table (pre-change construction) or from
// a WithMeasuredShapes-derived Table fed the identical shape/tier/ratio
// inputs. Both paths must produce the exact same float64 bit pattern —
// WithMeasuredShapes must not perturb the arithmetic in any way.
func TestCostPerRequest_ByteIdenticalArithmetic(t *testing.T) {
	shape := Shape{Input: 1100, Cached: 71500, Output: 220}
	price := Price{InputPerM: 2.00, OutputPerM: 6.00, CacheReadPerM: float64Ptr(0.30)}

	direct := &Table{
		Plan:      "test",
		CuratedAt: "2026-08-01",
		Models: map[string]ModelPlan{
			"grok-4.5": {Shape: shape, CacheReadRatio: 0.15, TierUSD: 15},
		},
	}
	measured := (&Table{
		Plan:           "test",
		CuratedAt:      "2026-08-01",
		TierUSD:        15,
		CacheReadRatio: 0.15,
	}).WithMeasuredShapes(map[string]Shape{"grok-4.5": shape})

	directCost, directOK := direct.CostPerRequest("grok-4.5", price)
	measuredCost, measuredOK := measured.CostPerRequest("grok-4.5", price)

	if directOK != measuredOK {
		t.Fatalf("CostPerRequest() ok mismatch: direct=%v measured=%v", directOK, measuredOK)
	}
	if directCost != measuredCost {
		t.Errorf("CostPerRequest() byte-identical mismatch: direct=%v measured=%v", directCost, measuredCost)
	}
	if math.Abs(directCost-0.02497) > 1e-6 {
		t.Errorf("CostPerRequest() golden = %v, want ~0.02497", directCost)
	}
}

func TestRequests_ByteIdenticalArithmetic(t *testing.T) {
	shape := Shape{Input: 830, Cached: 71500, Output: 295}
	price := Price{InputPerM: 0.14, OutputPerM: 0.58, CacheReadPerM: float64Ptr(0.035)}

	direct := &Table{
		Plan:      "test",
		CuratedAt: "2026-08-01",
		Models: map[string]ModelPlan{
			"hy3": {Shape: shape, CacheReadRatio: 0.25, TierUSD: 60, Multiplier: 8},
		},
	}
	measured := (&Table{
		Plan:           "test",
		CuratedAt:      "2026-08-01",
		TierUSD:        60,
		CacheReadRatio: 0.25,
		Multipliers:    map[string]float64{"hy3": 8},
	}).WithMeasuredShapes(map[string]Shape{"hy3": shape})

	directReq, directOK := direct.Requests("hy3", price, WindowMonth)
	measuredReq, measuredOK := measured.Requests("hy3", price, WindowMonth)

	if directOK != measuredOK {
		t.Fatalf("Requests() ok mismatch: direct=%v measured=%v", directOK, measuredOK)
	}
	if directReq != measuredReq {
		t.Errorf("Requests() byte-identical mismatch: direct=%v measured=%v", directReq, measuredReq)
	}
	if math.Abs(directReq-172058) > 50 {
		t.Errorf("Requests() golden = %v, want ~172058", directReq)
	}
}

// --- Task 3.7: TestRequests_AllWindows ---

func TestRequests_AllWindows(t *testing.T) {
	table := &Table{
		Plan:      "test",
		CuratedAt: "2026-08-01",
		Models: map[string]ModelPlan{
			"grok-4.5": {Shape: Shape{Input: 1100, Cached: 71500, Output: 220}, CacheReadRatio: 0.15, TierUSD: 15},
			"hy3":      {Shape: Shape{Input: 830, Cached: 71500, Output: 295}, CacheReadRatio: 0.25, TierUSD: 60, Multiplier: 8},
		},
	}

	t.Run("month == 5h * 5, month == week * 2 (design D1 validated ratios, Grok)", func(t *testing.T) {
		price := Price{InputPerM: 2.00, OutputPerM: 6.00, CacheReadPerM: float64Ptr(0.30)}
		r5h, ok := table.Requests("grok-4.5", price, Window5H)
		if !ok {
			t.Fatal("Requests(Window5H) ok = false")
		}
		rWeek, ok := table.Requests("grok-4.5", price, WindowWeek)
		if !ok {
			t.Fatal("Requests(WindowWeek) ok = false")
		}
		rMonth, ok := table.Requests("grok-4.5", price, WindowMonth)
		if !ok {
			t.Fatal("Requests(WindowMonth) ok = false")
		}
		if math.Abs(rMonth-r5h*5) > 1e-6 {
			t.Errorf("month = %v, want 5h*5 = %v", rMonth, r5h*5)
		}
		if math.Abs(rMonth-rWeek*2) > 1e-6 {
			t.Errorf("month = %v, want week*2 = %v", rMonth, rWeek*2)
		}
	})

	t.Run("Hy3 multiplier 8x — month budget $480, quota ~172058", func(t *testing.T) {
		price := Price{InputPerM: 0.14, OutputPerM: 0.58, CacheReadPerM: float64Ptr(0.035)}
		rMonth, ok := table.Requests("hy3", price, WindowMonth)
		if !ok {
			t.Fatal("Requests(WindowMonth) ok = false")
		}
		if math.Abs(rMonth-172058) > 50 {
			t.Errorf("Hy3 month quota = %v, want ~172058 (budget=$480, 8x multiplier)", rMonth)
		}

		r5hBase, ok := table.Requests("hy3", price, Window5H)
		if !ok {
			t.Fatal("Requests(Window5H) ok = false")
		}
		// 5h quota already carries the 8x multiplier: base (multiplier-1)
		// would be ~4301, so 8x should land near 34400 (OpenCode's published
		// "8x usage" bar chart value).
		if math.Abs(r5hBase-34400) > 100 {
			t.Errorf("Hy3 5h quota (multiplier 8x applied) = %v, want ~34400", r5hBase)
		}
	})
}

// --- Task 2a.7: TestReferenceDataFixture, recomputed for the reduced schema ---
//
// Exercises the full pipeline (embedded YAML -> WithMeasuredShapes ->
// Requests) for the 21 model ids the pre-change table curated, plus the two
// deliberately table-absent ids (23 total distinguishable model-id
// assertions in this test, alongside TestParseTable's "test-model" —
// tasks.md's "24 affected model-id goldens" for PR 2a). The previously
// curated per-model shapes stand in for a measured shape input here: PR 2a
// is a pure package change with no consumer wired yet (Suggested Work
// Units table), so there is no real UsageIndex to source shapes from — that
// wiring is PR 2b's job.
//
// The pre-change test's "within 40% of OpenCode's published estimate"
// check is intentionally dropped, not merely relaxed. That check validated
// the OLD per-model tier_usd/cache_read_ratio against OpenCode's published
// per-model figures. The reduced schema collapses tier_usd (previously $15,
// $30, or $60 depending on model) and cache_read_ratio (previously
// 0.02-0.257) to single plan-level values (design.md, "accepted gap 1") —
// several models' derived quota now legitimately diverges from their own
// published figure by far more than 40%, which is the accepted cost of the
// collapse the design records, not a regression this test should chase.
// What remains provable, and is proven here, is that the derivation
// pipeline itself is wired correctly and stable: an exact recomputed golden
// per model, obtained by running the real derivation (never hand-computed).
func TestReferenceDataFixture(t *testing.T) {
	table, err := OpenCodeZenGo()
	if err != nil {
		t.Fatalf("OpenCodeZenGo() error: %v", err)
	}

	// The previously curated per-model shapes (opencode-zen-go.yaml's old
	// 21 shape: blocks), now standing in for a measured-shape input.
	shapes := map[string]Shape{
		"grok-4.5":                     {Input: 1100, Cached: 71500, Output: 220},
		"gpt-5.6-luna":                 {Input: 1000, Cached: 50000, Output: 220},
		"glm-5.3":                      {Input: 700, Cached: 52000, Output: 150},
		"glm-5.2":                      {Input: 700, Cached: 52000, Output: 150},
		"glm-5.1":                      {Input: 700, Cached: 52000, Output: 150},
		"kimi-k3":                      {Input: 1050, Cached: 76500, Output: 300},
		"kimi-k2.7-code":               {Input: 870, Cached: 55000, Output: 200},
		"kimi-k2.6":                    {Input: 870, Cached: 55000, Output: 200},
		"mimo-v2.5":                    {Input: 830, Cached: 71500, Output: 295},
		"mimo-v2.5-pro":                {Input: 790, Cached: 86000, Output: 305},
		"minimax-m3":                   {Input: 510, Cached: 56000, Output: 190},
		"minimax-m2.7":                 {Input: 300, Cached: 55000, Output: 125},
		"muse-spark-1.2-contributor":   {Input: 620, Cached: 71400, Output: 300},
		"qwen3.8-max":                  {Input: 420, Cached: 66000, Output: 200},
		"qwen3.7-max":                  {Input: 420, Cached: 66000, Output: 200},
		"qwen3.7-plus":                 {Input: 500, Cached: 57000, Output: 190},
		"qwen3.6-plus":                 {Input: 500, Cached: 57000, Output: 190},
		"deepseek-v4-pro":              {Input: 750, Cached: 82000, Output: 290},
		"deepseek-v4-flash":            {Input: 410, Cached: 71300, Output: 310},
		"deepseek-v4-flash-vision-exp": {Input: 410, Cached: 71300, Output: 310},
		"hy3":                          {Input: 830, Cached: 71500, Output: 295},
	}
	if len(shapes) != 21 {
		t.Fatalf("fixture shape table has %d entries, want 21 (matches the pre-change table's 21 curated models)", len(shapes))
	}

	derived := table.WithMeasuredShapes(shapes)

	tests := []struct {
		ocID          string
		price         Price
		wantDerived5h float64
	}{
		{"grok-4.5", Price{2.00, 6.00, float64Ptr(0.30)}, 480.55},
		{"gpt-5.6-luna", Price{0.20, 1.20, float64Ptr(0.02)}, 8196.72},
		{"glm-5.3", Price{1.40, 4.40, float64Ptr(0.26)}, 791.56},
		{"glm-5.2", Price{1.40, 4.40, float64Ptr(0.26)}, 791.56},
		{"glm-5.1", Price{1.40, 4.40, float64Ptr(0.26)}, 791.56},
		{"kimi-k3", Price{3.00, 15.00, float64Ptr(0.30)}, 392.16},
		{"kimi-k2.7-code", Price{0.95, 4.00, float64Ptr(0.19)}, 993.66},
		{"kimi-k2.6", Price{0.95, 4.00, float64Ptr(0.16)}, 1150.83},
		{"mimo-v2.5", Price{0.14, 0.28, float64Ptr(0.0028)}, 30075.19},
		{"mimo-v2.5-pro", Price{0.435, 0.87, float64Ptr(0.003625)}, 13032.83},
		{"minimax-m3", Price{0.30, 1.20, float64Ptr(0.06)}, 3207.70},
		{"minimax-m2.7", Price{0.30, 1.20, float64Ptr(0.06)}, 3389.83},
		{"muse-spark-1.2-contributor", Price{0.10, 0.20, float64Ptr(0.002)}, 45317.20},
		{"qwen3.8-max", Price{2.00, 6.00, float64Ptr(0.25)}, 647.25},
		{"qwen3.7-max", Price{2.50, 7.50, float64Ptr(0.50)}, 337.55},
		{"qwen3.7-plus", Price{0.40, 1.60, float64Ptr(0.04)}, 4310.34},
		{"qwen3.6-plus", Price{0.50, 3.00, float64Ptr(0.05)}, 3269.75},
		{"deepseek-v4-pro", Price{0.66, 1.98, float64Ptr(0.022)}, 4176.53},
		{"deepseek-v4-flash", Price{0.22, 0.66, float64Ptr(0.007)}, 15115.25},
		{"deepseek-v4-flash-vision-exp", Price{0.22, 0.66, float64Ptr(0.007)}, 15115.20},
		{"hy3", Price{0.14, 0.58, float64Ptr(0.035)}, 34411.07},
	}

	if len(tests) != 21 {
		t.Fatalf("fixture table has %d rows, want 21 (matches the pre-change table's 21 curated models)", len(tests))
	}

	for _, tt := range tests {
		t.Run(tt.ocID, func(t *testing.T) {
			got, ok := derived.Requests(tt.ocID, tt.price, Window5H)
			if !ok {
				t.Fatalf("Requests(%q, Window5H) ok = false, want true", tt.ocID)
			}

			// Exact recomputed golden (HARD CONSTRAINT: run the real
			// derivation to obtain this value, never hand-compute it) —
			// proves the derivation pipeline (embedded YAML plan defaults +
			// WithMeasuredShapes + Requests) is wired correctly and stable.
			if math.Abs(got-tt.wantDerived5h) > 0.5 {
				t.Errorf("%s: derived 5h = %v, want golden %v", tt.ocID, got, tt.wantDerived5h)
			}
		})
	}

	// MiniMax M2.5 is deliberately absent from the shapes input (design
	// D3): resolvable price but no published shape to curate/measure. Locks
	// the fallback path stays reachable rather than silently inheriting
	// M2.7's shape.
	t.Run("minimax-m2.5 is table-absent (D3 — no fabricated shape)", func(t *testing.T) {
		_, ok := derived.Requests("minimax-m2.5", Price{InputPerM: 0.30, OutputPerM: 1.20, CacheReadPerM: float64Ptr(0.06)}, Window5H)
		if ok {
			t.Error("minimax-m2.5 unexpectedly resolved via the table — expected table-absent per design D3")
		}
	})

	// Ox Alpha Free: no shape, no price, excluded entirely.
	t.Run("ox-alpha-free is table-absent (no shape, no price)", func(t *testing.T) {
		_, ok := derived.Requests("ox-alpha-free", Price{}, Window5H)
		if ok {
			t.Error("ox-alpha-free unexpectedly resolved via the table")
		}
	})
}
