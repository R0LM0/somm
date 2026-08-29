package api

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/R0LM0/somm/v2/internal/profile"
)

// ValidationResult contains the full validation output.
type ValidationResult struct {
	Providers      []ProviderStatusDetail `json:"providers"`
	AgentChecks    []AgentCheck           `json:"agentChecks"`
	Score          int                    `json:"score"`
	ScoreEvaluated bool                   `json:"scoreEvaluated"`
	Improvements   []string               `json:"improvements"`
}

// ProviderStatusDetail extends ProviderStatus with model count.
type ProviderStatusDetail struct {
	Name       string `json:"name"`
	Configured bool   `json:"configured"`
	Models     int    `json:"models"`
}

// AgentCheck reports validation status for a single agent role.
type AgentCheck struct {
	Agent           string                   `json:"agent"`
	CurrentModel    string                   `json:"currentModel"`
	Status          string                   `json:"status"` // "optimal", "warning", "error"
	Suggestion      string                   `json:"suggestion"`
	ImprovementNote string                   `json:"improvementNote,omitempty"`
	ScoreBreakdown  *ScoreBreakdown          `json:"scoreBreakdown,omitempty"`
	RunnerUp        *RecommendationCandidate `json:"runnerUp,omitempty"`
}

// ValidateConfig analyzes the current configuration and returns a validation result.
func ValidateConfig(ctx context.Context, client *Client, prof *profile.Profile) (*ValidationResult, error) {
	result := &ValidationResult{}

	var models []EnrichedModel
	if client.OCAPIKey != "" {
		var err error
		models, err = client.ListModels(ctx, "both", true)
		if err != nil {
			return nil, fmt.Errorf("fetching models: %w", err)
		}
	}

	// Provider status and recommendations consume the same catalog. OpenRouter
	// remains an enrichment source and is never treated as execution access.
	result.Providers = providerValidationStatus(client, prof, models)
	_, recs, err := RecommendConfig(ctx, client, prof, nil)
	if err != nil {
		return nil, fmt.Errorf("generating recommendations: %w", err)
	}

	modelIndex := make(map[string]EnrichedModel, len(models))
	for _, m := range models {
		modelIndex[m.OCID] = m
	}
	assignments, assignmentSourceAvailable := readCurrentAssignments(client)
	maxScore := len(recs)
	score := 0

	for _, rec := range recs {
		assigned, hasAssignment := assignments[rec.Agent]
		check := AgentCheck{
			Agent:          rec.Agent,
			CurrentModel:   assigned,
			ScoreBreakdown: rec.ScoreBreakdown,
			RunnerUp:       rec.RunnerUp,
		}
		m, available := modelIndex[rec.OCID]
		switch {
		case rec.Model == "":
			check.Status = "error"
			check.Suggestion = "No hay modelo disponible con benchmarks para este agente"
		case !available:
			check.Status = "warning"
			check.Suggestion = fmt.Sprintf("Modelo %s recomendado pero no elegible para los providers configurados", rec.Model)
		case !assignmentSourceAvailable || !hasAssignment:
			check.Status = "warning"
			check.Suggestion = "No se pudo verificar el modelo actualmente asignado"
		default:
			check.Status = "warning"
			check.Suggestion = fmt.Sprintf("Modelo recomendado: %s", rec.Model)
			if assigned == rec.OCID || assigned == rec.Model {
				check.Status = "optimal"
				check.Suggestion = rec.Reason
				score++
			}
		}
		if rec.Criticidad == "CRÍTICO" && available {
			if bestAlt := findBestAlternative(models, m, rec); bestAlt != nil {
				check.ImprovementNote = fmt.Sprintf("Alternativa: %s (mejor relación calidad/precio)", bestAlt.OCName)
			}
		}
		result.AgentChecks = append(result.AgentChecks, check)
	}

	result.ScoreEvaluated = assignmentSourceAvailable && maxScore > 0
	if result.ScoreEvaluated {
		result.Score = score * maxScorePoints / maxScore
	}
	result.Improvements = generateImprovements(result.Providers, models, recs)
	return result, nil
}

func providerValidationStatus(client *Client, prof *profile.Profile, models []EnrichedModel) []ProviderStatusDetail {
	counts := make(map[string]int)
	configured := make(map[string]bool)
	for _, model := range models {
		provider := model.ProviderID
		if provider == "" {
			switch model.Subscription {
			case "go":
				provider = "opencode-go"
			case "zen":
				provider = "opencode-zen"
			default:
				provider = "opencode"
			}
		}
		if !providerSelected(provider, prof) {
			continue
		}
		counts[provider]++
		configured[provider] = true
	}
	providers := make([]ProviderStatusDetail, 0, len(counts)+1)
	for provider, count := range counts {
		name := provider
		switch provider {
		case "opencode-go":
			name = "OpenCode Go"
		case "opencode-zen":
			name = "OpenCode Zen"
		case "opencode":
			name = "OpenCode"
		default:
			name = deriveDiscoveredProviderName(provider)
		}
		providers = append(providers, ProviderStatusDetail{Name: name, Configured: configured[provider], Models: count})
	}
	providers = append(providers, ProviderStatusDetail{Name: "OpenRouter", Configured: client.ORAPIKey != ""})
	sort.Slice(providers, func(i, j int) bool { return providers[i].Name < providers[j].Name })
	return providers
}

func providerSelected(provider string, prof *profile.Profile) bool {
	if prof == nil {
		return true
	}
	matches := func(selection *profile.Selection) bool {
		if selection == nil || len(selection.Providers) == 0 {
			return true
		}
		for _, selected := range selection.Providers {
			if strings.EqualFold(strings.TrimSpace(selected), provider) {
				return true
			}
		}
		return false
	}
	if matches(prof.Selection) {
		return true
	}
	for _, role := range prof.Roles {
		if matches(role.Selection) {
			return true
		}
	}
	return false
}

func readCurrentAssignments(client *Client) (map[string]string, bool) {
	path := client.OpenCodeConfigPath
	if path == "" {
		path = detectConfigPath()
	}
	config, err := readExistingConfig(path)
	if err != nil {
		return nil, false
	}
	agents, ok := config["agent"].(map[string]any)
	if !ok {
		return nil, false
	}
	assignments := make(map[string]string)
	for id, raw := range agents {
		if agent, ok := raw.(map[string]any); ok {
			if model, ok := agent["model"].(string); ok && model != "" {
				assignments[id] = model
			}
		}
	}
	return assignments, true
}

// findBestAlternative looks for a better model for a critical role.
// Returns nil if the current recommendation is already the best.
func findBestAlternative(models []EnrichedModel, current EnrichedModel, rec Recommendation) *EnrichedModel {
	// For coding roles, check if a higher-coding model exists.
	if rec.Coding != nil {
		bestScore := *rec.Coding
		for _, m := range models {
			if m.OCID == current.OCID {
				continue
			}
			if m.Benchmarks.Coding != nil && *m.Benchmarks.Coding > bestScore {
				if m.Pricing != nil && m.Pricing.Prompt > 0 {
					// Only suggest if price is within 2x.
					currentPrice := current.Pricing.Prompt
					if currentPrice > 0 && m.Pricing.Prompt <= currentPrice*2 {
						return &m
					}
				}
			}
		}
	}

	// For intelligence roles, check if a higher-intelligence model exists.
	if rec.Intelligence != nil {
		bestScore := *rec.Intelligence
		for _, m := range models {
			if m.OCID == current.OCID {
				continue
			}
			if m.Benchmarks.Intelligence != nil && *m.Benchmarks.Intelligence > bestScore {
				if m.Pricing != nil && m.Pricing.Prompt > 0 {
					currentPrice := current.Pricing.Prompt
					if currentPrice > 0 && m.Pricing.Prompt <= currentPrice*2 {
						return &m
					}
				}
			}
		}
	}

	return nil
}

// generateImprovements produces concrete improvement suggestions.
func generateImprovements(providers []ProviderStatusDetail, models []EnrichedModel, recs []Recommendation) []string {
	var improvements []string

	// Check if OpenRouter is missing — it provides benchmarks.
	orConfigured := false
	for _, p := range providers {
		if p.Name == "OpenRouter" {
			orConfigured = p.Configured
		}
	}
	if !orConfigured {
		improvements = append(improvements,
			"Agregar OPENROUTER_API_KEY para habilitar benchmarks y comparación de precios")
	}

	// Check for models without benchmarks.
	withBenchmarks := 0
	withoutBenchmarks := 0
	for _, m := range models {
		if m.Benchmarks.Intelligence != nil {
			withBenchmarks++
		} else {
			withoutBenchmarks++
		}
	}
	if withoutBenchmarks > 0 {
		improvements = append(improvements,
			fmt.Sprintf("%d modelos sin benchmarks — agregar OPENROUTER_API_KEY para enriquecer datos",
				withoutBenchmarks))
	}

	// Check for critical roles without optimal models.
	for _, r := range recs {
		if r.Criticidad == "CRÍTICO" && r.Model == "" {
			improvements = append(improvements,
				fmt.Sprintf("Rol %s sin modelo asignado — verificar configuración de API keys", r.Agent))
		}
	}

	return improvements
}

// FormatValidation returns a formatted text block for MCP output.
func FormatValidation(result *ValidationResult) string {
	var sb strings.Builder

	sb.WriteString("Análisis de configuración actual:\n\n")

	for _, p := range result.Providers {
		if p.Configured {
			sb.WriteString(fmt.Sprintf("✅ %s: Configurado (%d modelos)\n", p.Name, p.Models))
		} else {
			sb.WriteString(fmt.Sprintf("❌ %s: No detectado\n", p.Name))
		}
	}

	sb.WriteString("\nAnálisis por agente:\n\n")

	for _, check := range result.AgentChecks {
		var icon string
		switch check.Status {
		case "optimal":
			icon = "✅"
		case "warning":
			icon = "⚠️"
		case "error":
			icon = "❌"
		default:
			icon = "❓"
		}

		if check.CurrentModel != "" {
			sb.WriteString(fmt.Sprintf("%s (%s):\n", check.Agent, check.CurrentModel))
		} else {
			sb.WriteString(fmt.Sprintf("%s:\n", check.Agent))
		}

		sb.WriteString(fmt.Sprintf("  %s %s\n", icon, check.Suggestion))
		if check.ScoreBreakdown != nil {
			writeScoreBreakdown(&sb, "  ", *check.ScoreBreakdown)
			writeRunnerUpBreakdown(&sb, "    ", check.RunnerUp)
		}

		if check.ImprovementNote != "" {
			sb.WriteString(fmt.Sprintf("  💡 %s\n", check.ImprovementNote))
		}
		sb.WriteString("\n")
	}

	if result.ScoreEvaluated || result.Score != 0 {
		sb.WriteString(fmt.Sprintf("Score de configuración: %d/10\n\n", result.Score))
	} else {
		sb.WriteString("Score de configuración: no evaluado (no se encontraron asignaciones autoritativas)\n\n")
	}

	if len(result.Improvements) > 0 {
		sb.WriteString("Mejoras sugeridas:\n")
		for i, imp := range result.Improvements {
			sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, imp))
		}
	} else {
		sb.WriteString("✅ Configuración óptima — no se requieren mejoras\n")
	}

	return sb.String()
}
