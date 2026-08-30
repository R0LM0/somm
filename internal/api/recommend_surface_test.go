package api

import (
	"math"
	"strings"
	"testing"

	"github.com/R0LM0/somm/v2/internal/profile"
	"github.com/R0LM0/somm/v2/internal/profile/plans"
)

func TestScoreBreakdown_WeightedContributionsAndUSDScore(t *testing.T) {
	role := profile.Role{
		ID: "scored",
		Weights: map[string]float64{
			profile.MetricIntelligence: 0.5,
			profile.MetricCoding:       0.3,
			profile.MetricAgentic:      0.2,
		},
		Selection: &profile.Selection{Objective: profile.ObjectiveValue, Currency: profile.CurrencyUSD},
	}
	model := mkModel("model-a", float64Ptr(80), float64Ptr(60), float64Ptr(40), 2.5, 200000)
	candidates := collectCandidates([]EnrichedModel{model}, role, map[string]int{}, 2, map[string]string{}, nil)
	if len(candidates) != 1 {
		t.Fatalf("expected one candidate, got %d", len(candidates))
	}

	breakdown := buildScoreBreakdown(role, candidates[0])
	if len(breakdown.MetricValues) != 3 {
		t.Fatalf("metricValues = %d, want 3", len(breakdown.MetricValues))
	}
	wantContributions := map[string]float64{
		profile.MetricIntelligence: 40,
		profile.MetricCoding:       18,
		profile.MetricAgentic:      8,
	}
	var contributionTotal float64
	for _, metric := range breakdown.MetricValues {
		want := wantContributions[metric.Metric]
		if metric.Contribution != want {
			t.Errorf("%s contribution = %v, want %v", metric.Metric, metric.Contribution, want)
		}
		if metric.Contribution != metric.Weight*metric.RawValue {
			t.Errorf("%s contribution = %v, want weight*raw = %v", metric.Metric, metric.Contribution, metric.Weight*metric.RawValue)
		}
		contributionTotal += metric.Contribution
	}
	if math.Abs(contributionTotal-breakdown.QRaw) > 1e-9 || math.Abs(breakdown.QRaw-66) > 1e-9 {
		t.Errorf("contribution total/Qraw = %v/%v, want 66/66", contributionTotal, breakdown.QRaw)
	}
	if breakdown.Denominator.Currency != profile.CurrencyUSD || breakdown.Denominator.Value != 2.5 {
		t.Errorf("denominator = %+v, want usd price 2.5", breakdown.Denominator)
	}
	if breakdown.FinalScore != 26.4 {
		t.Errorf("final score = %v, want 26.4", breakdown.FinalScore)
	}
}

func TestScoreBreakdown_QuotaDerivationAndQualityScore(t *testing.T) {
	role := profile.Role{
		ID:        "quota",
		Weights:   map[string]float64{profile.MetricIntelligence: 1},
		Frequency: profile.FrequencyHigh,
		Selection: &profile.Selection{Objective: profile.ObjectiveQuality, Currency: profile.CurrencyQuota},
	}
	tabulated := mkModel("tabulated", float64Ptr(80), nil, nil, 2, 200000)
	untabulated := mkModel("untabulated", float64Ptr(70), nil, nil, 4, 200000)
	plansTable := &plans.Table{
		Plan:      "test",
		CuratedAt: "2026-01-01",
		Models: map[string]plans.ModelPlan{
			// Keyed by executable ref (design D-D), matching usageKey's
			// default "opencode-go/" prefix for a mkModel-built candidate
			// (Subscription "both", no explicit ProviderID/ModelRef).
			"opencode-go/tabulated": {Shape: plans.Shape{Input: 1}, TierUSD: 0.001}, // 100 req/5h
		},
	}
	candidates := collectCandidates([]EnrichedModel{tabulated, untabulated}, role, map[string]int{}, 2, map[string]string{}, plansTable)
	if len(candidates) != 2 {
		t.Fatalf("expected two candidates, got %d", len(candidates))
	}
	for _, candidate := range candidates {
		breakdown := buildScoreBreakdown(role, candidate)
		if breakdown.Denominator.Currency != profile.CurrencyQuota || breakdown.Denominator.Objective != profile.ObjectiveQuality {
			t.Errorf("denominator identity = %+v", breakdown.Denominator)
		}
		if breakdown.FinalScore != breakdown.QRaw {
			t.Errorf("quality final score = %v, want Qraw %v", breakdown.FinalScore, breakdown.QRaw)
		}
		if candidate.model.OCID == "tabulated" {
			if !breakdown.Denominator.Tabulated || math.Abs(breakdown.Denominator.ReqPer5H-100) > 1e-9 || breakdown.Denominator.FrequencyWeight != 4 || breakdown.Denominator.HSat != hSat {
				t.Errorf("tabulated quota derivation = %+v", breakdown.Denominator)
			}
			if math.Abs(breakdown.Denominator.Value-8) > 1e-9 {
				t.Errorf("tabulated denominator = %v, want 8", breakdown.Denominator.Value)
			}
		} else {
			if breakdown.Denominator.Tabulated || math.Abs(breakdown.Denominator.PMin-2) > 1e-9 || math.Abs(breakdown.Denominator.Value-2) > 1e-9 {
				t.Errorf("untabulated quota derivation = %+v, want price/P_min = 4/2", breakdown.Denominator)
			}
		}
	}
}

func TestFormatRecommendations_IncludesChosenAndRunnerUpBreakdowns(t *testing.T) {
	chosen := ScoreBreakdown{
		MetricValues: []MetricScore{{Metric: profile.MetricIntelligence, RawValue: 80, Weight: 1, Contribution: 80}},
		QRaw:         80,
		Denominator:  DenominatorBreakdown{Currency: profile.CurrencyUSD, Objective: profile.ObjectiveValue, Value: 2, Derivation: "input price per 1M tokens"},
		FinalScore:   40,
	}
	runnerUp := RecommendationCandidate{
		Model: "Runner Model",
		OCID:  "runner",
		ScoreBreakdown: ScoreBreakdown{
			MetricValues: []MetricScore{{Metric: profile.MetricIntelligence, RawValue: 70, Weight: 1, Contribution: 70}},
			QRaw:         70,
			Denominator:  DenominatorBreakdown{Currency: profile.CurrencyUSD, Objective: profile.ObjectiveValue, Value: 2, Derivation: "input price per 1M tokens"},
			FinalScore:   35,
		},
	}
	text := FormatRecommendations(nil, []Recommendation{{Agent: "role", Model: "Chosen Model", PriceInput: 2, Provider: "test", ScoreBreakdown: &chosen, RunnerUp: &runnerUp}})
	for _, want := range []string{"Score breakdown:", "intelligence: 80.000 × 1.000 = 80.000", "Runner-up: Runner Model", "final score 35.000"} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
}
