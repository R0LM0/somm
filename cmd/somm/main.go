package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"

	"github.com/R0LM0/somm/v2/internal/api"
	"github.com/R0LM0/somm/v2/internal/guide"
	"github.com/R0LM0/somm/v2/internal/profile"
	"github.com/joho/godotenv"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/term"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

// init falls back to the module version Go embeds automatically for
// `go install module@version` builds. GoReleaser's own builds already set
// -ldflags with the real version/commit/date, so this only kicks in for
// binaries compiled straight from source without that override.
func init() {
	if version != "dev" {
		return
	}
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return
	}
	version = info.Main.Version
}

func main() {
	// Windows only; a no-op everywhere else. Must run before any output —
	// see console_windows.go for why.
	enableUTF8Console()

	// Handle --help and --version before any setup pre-flight.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--help", "-help", "help":
			printUsage()
			return
		case "--version", "-version", "version":
			fmt.Printf("somm %s (commit: %s, built: %s)\n", version, commit, date)
			return
		}
	}

	// Check for setup subcommand before any setup pre-flight.
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		runSetup()
		return
	}

	// Check for chart subcommand before any setup pre-flight.
	if len(os.Args) > 1 && os.Args[1] == "chart" {
		runChart(os.Args[2:])
		return
	}

	skipSetup, remaining := parseSkipSetup(os.Args)
	os.Args = remaining

	if !maybeRunSetup(skipSetup) {
		os.Exit(1)
	}

	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "[somm] Fatal error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Somm — Model Advisor MCP Server")
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Println("  somm                          Start MCP server (auto-setup if needed)")
	fmt.Println("  somm setup                    Run setup wizard")
	fmt.Println("  somm setup --force            Reconfigure existing installation")
	fmt.Println("  somm chart                    Show quality/price Pareto frontier (console)")
	fmt.Println("  somm --version                Show version")
	fmt.Println("  somm --help                   Show this help")
	fmt.Println()
	fmt.Println("Flags:")
	fmt.Println("  -opencode-api-key string      OpenCode API key (optional — auto-detected via local opencode CLI discovery if unset)")
	fmt.Println("  -openrouter-api-key string    OpenRouter API key (optional)")
	fmt.Println("  -profile string               Path to role profile YAML file")
	fmt.Println("  --skip-setup                  Skip auto-setup (for CI/scripts)")
	fmt.Println()
	fmt.Println("Environment Variables:")
	fmt.Println("  OPENCODE_API_KEY              OpenCode Go/Zen subscription key (optional — local opencode CLI discovery covers OC Go/Zen automatically when available)")
	fmt.Println("  OPENROUTER_API_KEY            OpenRouter API key (optional)")
	fmt.Println("  SOMM_PROFILE                  Path to role profile YAML file")
	fmt.Println("  SOMM_OC_TIER                  Comma-separated OpenCode subscription identifiers (legacy go|zen or discovered providers); sets default selection.currency=quota")
	fmt.Println("  SOMM_DISCOVERY                Set to 'off' to disable local opencode CLI discovery (rollback path)")
	fmt.Println("  SOMM_OC_DISCOVERY_REFRESH     Set to '1' to force a live refresh on each opencode CLI discovery call")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Println("  somm                          # Start server with auto-setup")
	fmt.Println("  somm setup                    # Run setup wizard")
	fmt.Println("  somm -opencode-api-key sk-xxx # Start with explicit key")
	fmt.Println()
	fmt.Println("Documentation: https://github.com/R0LM0/somm")
}

// parseSkipSetup detects --skip-setup and returns the argument list without it
// so the main flag set never sees the flag.
func parseSkipSetup(args []string) (bool, []string) {
	skip := false
	remaining := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--skip-setup" {
			skip = true
			continue
		}
		remaining = append(remaining, arg)
	}
	return skip, remaining
}

func skipSetupFlag(args []string) bool {
	skip, _ := parseSkipSetup(args)
	return skip
}

// maybeRunSetup ensures a required OpenCode API key is available before the MCP
// server starts. It launches the interactive setup wizard when stdin is a TTY,
// and returns false only when configuration is still missing.
func maybeRunSetup(skipSetup bool) bool {
	if skipSetup {
		return true
	}

	loadEnvFromBinaryDir()
	if configReady() {
		return true
	}

	if !isTerminal() {
		fmt.Fprintln(os.Stderr, "[somm] OPENCODE_API_KEY is not configured.")
		fmt.Fprintln(os.Stderr, "Run `somm setup` interactively, set the key in your environment,")
		fmt.Fprintln(os.Stderr, "or pass `--skip-setup` if you will provide `-opencode-api-key`.")
		return false
	}

	runSetup()

	// Re-evaluate after the wizard has written .env.
	loadEnvFromBinaryDir()
	if configReady() {
		fmt.Println("Setup complete! Starting server...")
		return true
	}

	fmt.Fprintln(os.Stderr, "[somm] Setup did not configure OPENCODE_API_KEY.")
	return false
}

func loadEnvFromBinaryDir() {
	if p := binaryEnvPath(); p != "" {
		loadEnvFile(p)
	}
	_ = godotenv.Load()
}

func binaryEnvPath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), ".env")
	}
	return ""
}

func loadEnvFile(envPath string) {
	if envMap, err := godotenv.Read(envPath); err == nil {
		for k, v := range envMap {
			if os.Getenv(k) == "" {
				os.Setenv(k, v)
			}
		}
	}
}

// configEnvPathFn resolves the .env path configReady checks for existence.
// It's a var (not a direct call to binaryEnvPath) so tests can substitute a
// temp path without depending on the real os.Executable() location.
var configEnvPathFn = binaryEnvPath

// configReady reports whether setup has already been completed at least
// once. No specific API key is required anymore — OpenCode Go/Zen pricing
// can be discovered automatically via the local opencode CLI — but a
// genuine first-time user should still see the setup wizard once, so the
// signal is: does a .env file already exist next to the binary, regardless
// of its content?
func configReady() bool {
	p := configEnvPathFn()
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

func run() error {
	// Load .env file from binary's directory (silent ignore if missing)
	if exe, err := os.Executable(); err == nil {
		envPath := filepath.Join(filepath.Dir(exe), ".env")
		if envMap, readErr := godotenv.Read(envPath); readErr == nil {
			for k, v := range envMap {
				if os.Getenv(k) == "" {
					os.Setenv(k, v)
				}
			}
		}
	}
	// Also try current directory as fallback
	_ = godotenv.Load()

	var (
		ocKey       string
		orKey       string
		profilePath string
	)
	// NOTE: API keys passed via CLI flags are visible in process listings (ps aux).
	// Prefer setting them via environment variables or .env file instead.
	flag.StringVar(&ocKey, "opencode-api-key", os.Getenv("OPENCODE_API_KEY"), "OpenCode API key (optional — auto-detected via local opencode CLI discovery if unset)")
	flag.StringVar(&orKey, "openrouter-api-key", os.Getenv("OPENROUTER_API_KEY"), "OpenRouter API key (optional)")
	flag.StringVar(&profilePath, "profile", "", "Path to a role profile YAML file (falls back to SOMM_PROFILE env, ./somm.yaml, XDG config, then the embedded gentle-ai preset)")
	flag.Parse()

	// ocKey is fully optional: api.NewClient tolerates an empty OCAPIKey,
	// and local opencode CLI discovery already covers OpenCode Go/Zen
	// automatically when the local CLI is authenticated (see internal/api's
	// mergeDiscovered).

	client := api.NewClient(nil, ocKey, orKey)

	// The OpenCode subscription set captured by the setup wizard and persisted
	// as SOMM_OC_TIER refines the default selection currency of any role that
	// does not set selection.currency explicitly. When live inventory is
	// unavailable, TierCurrency retains the legacy go/zen validation gate.
	tier := os.Getenv("SOMM_OC_TIER")
	var knownSubscriptions []string
	if subscriptions, err := client.ListSubscriptions(context.Background()); err == nil && len(subscriptions) > 0 {
		knownSubscriptions = make([]string, 0, len(subscriptions))
		for _, subscription := range subscriptions {
			knownSubscriptions = append(knownSubscriptions, subscription.ProviderID)
		}
	}
	if _, err := profile.TierCurrency(tier, knownSubscriptions); err != nil {
		return fmt.Errorf("SOMM_OC_TIER: %w", err)
	}

	// Resolve the active role profile. A file selected by the resolution
	// order that is malformed or fails validation is a fatal error — no
	// silent fallback to the embedded default (role-profiles "Fail-Loud
	// Validation").
	prof, err := profile.ResolveWithTier(profilePath, tier, knownSubscriptions)
	if err != nil {
		return fmt.Errorf("resolving profile: %w", err)
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "somm",
		Version: version,
		Title:   "Somm — Model Advisor MCP Server",
	}, &mcp.ServerOptions{
		Instructions: "Agent-Model Recommendation Advisor. Discovers locally configured OpenCode providers and catalogs Go/Zen models, uses OpenRouter only for optional benchmarks, reads agent selection criteria from the Gentle AI guide, and helps recommend the best model for each agent/sub-agent.",
		InitializedHandler: func(context.Context, *mcp.InitializedRequest) {
			// Log AFTER the JSON-RPC handshake completes — stderr before this point
			// breaks MCP clients.
			slog.Info("somm ready")
		},
	})

	registerListModels(server, client)
	registerGetAgentCriteria(server, prof)
	registerGetModelBenchmarks(server, client)
	registerCompareModels(server, client)
	registerRecommendConfig(server, client, prof)
	registerValidateConfig(server, client, prof)
	registerExportConfig(server, client, prof)
	registerEstimateCost(server, client, prof)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

type listModelsInput struct {
	Subscription string `json:"subscription"`
	Enrich       *bool  `json:"enrich"`
}

func normalizeListModelsInput(in listModelsInput) (subscription string, enrich bool) {
	subscription = in.Subscription
	if subscription == "" {
		subscription = "both"
	}
	enrich = true
	if in.Enrich != nil {
		enrich = *in.Enrich
	}
	return subscription, enrich
}

func listModelsSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"subscription": map[string]any{
				"type":        "string",
				"default":     "both",
				"description": "Which OpenCode subscription catalog(s) to query: go (paid), zen (free), both, or a provider identifier discovered from the local provider inventory, such as openai or kimi-for-coding.",
			},
			"enrich": map[string]any{
				"type":        "boolean",
				"default":     true,
				"description": "Optionally enrich discovered models with OpenRouter benchmarks and pricing; OpenRouter is not treated as an executable provider",
			},
		},
	}
}

func registerListModels(server *mcp.Server, client *api.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "list_available_models",
		Title: "List Available Models",
		Description: `Discover all locally configured OpenCode providers and fetch the requested Go/Zen or provider-specific catalogs,
cross-referenced with OpenRouter benchmarks when available. OpenRouter is enrichment only, not an executable provider.

Returns for each model:
- ID, name, provider
- Executable model reference as provider/model when available
- Which subscription(s) it belongs to (go, zen, both, or discovered provider identifiers)
- Pricing per 1M tokens (input/output) — from OpenRouter
- Context length (max tokens)
- Benchmarks: intelligence_index, coding_index, agentic_index (Artificial Analysis)
- Reasoning: available effort levels (e.g. ["xhigh","high"]) and default — when the model supports reasoning_effort

Use this tool FIRST to understand what models are available before making recommendations.`,
		InputSchema: listModelsSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listModelsInput) (*mcp.CallToolResult, any, error) {
		subscription, enrich := normalizeListModelsInput(in)
		models, err := client.ListModels(ctx, subscription, enrich)
		if err != nil {
			return errorResult(err), nil, nil
		}

		summary := buildModelSummary(models)
		text, err := json.MarshalIndent(summary, "", "  ")
		if err != nil {
			return errorResult(err), nil, nil
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(text)}},
		}, nil, nil
	})
}

func buildModelSummary(models []api.EnrichedModel) map[string]any {
	var (
		withReasoning     []api.EnrichedModel
		withEffort        []api.EnrichedModel
		withToggle        []api.EnrichedModel
		withBenchmarks    int
		withoutBenchmarks int
	)
	for _, m := range models {
		if m.Reasoning != nil {
			withReasoning = append(withReasoning, m)
			if len(m.Reasoning.SupportedEfforts) > 0 {
				withEffort = append(withEffort, m)
			} else {
				withToggle = append(withToggle, m)
			}
		}
		if m.Benchmarks.Intelligence != nil {
			withBenchmarks++
		} else {
			withoutBenchmarks++
		}
	}

	bySubscription := map[string]int{
		"go":   countBySubscription(models, "go"),
		"zen":  countBySubscription(models, "zen"),
		"both": countBySubscription(models, "both"),
	}
	for _, m := range models {
		for _, subscription := range []string{m.ProviderID, m.Subscription} {
			if subscription == "" {
				continue
			}
			if _, legacy := bySubscription[subscription]; !legacy {
				bySubscription[subscription] = countBySubscription(models, subscription)
			}
		}
	}

	return map[string]any{
		"total":             len(models),
		"bySubscription":    bySubscription,
		"withBenchmarks":    withBenchmarks,
		"withoutBenchmarks": withoutBenchmarks,
		"reasoning": map[string]int{
			"withEffortLevels": len(withEffort),
			"withToggleOnly":   len(withToggle),
			"none":             len(models) - len(withReasoning),
		},
		"models": models,
	}
}

func countBySubscription(models []api.EnrichedModel, sub string) int {
	count := 0
	for _, m := range models {
		switch sub {
		case "go":
			if m.Subscription == "go" || m.Subscription == "both" {
				count++
			}
		case "zen":
			if m.Subscription == "zen" || m.Subscription == "both" {
				count++
			}
		case "both":
			if m.Subscription == "both" {
				count++
			}
		default:
			if m.ProviderID == sub || m.Subscription == sub {
				count++
			}
		}
	}
	return count
}

type getAgentCriteriaInput struct {
	Agent string `json:"agent"`
}

func getAgentCriteriaSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent": map[string]any{
				"type":        "string",
				"description": "Agent ID to filter by (e.g. 'sdd-apply', 'gentle-orchestrator', 'review-risk', 'jd-judge-a'). Omit to get the full guide.",
			},
		},
	}
}

func registerGetAgentCriteria(server *mcp.Server, prof *profile.Profile) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "get_agent_criteria",
		Title: "Get Agent Criteria",
		Description: `Read the active profile's agent/role selection criteria.

Each role entry defines:
- What the role does (description)
- Criticidad: how critical the role is to the overall pipeline

Use this to understand WHAT each role needs BEFORE picking a model.
Pass a role ID to get only that role's criteria.

AGENT GROUPS (display recommendations in this order):
1. Orchestrator: gentle-orchestrator
2. SDD agents: sdd-init, sdd-onboard, sdd-explore, sdd-propose, sdd-spec, sdd-design, sdd-tasks, sdd-apply, sdd-verify, sdd-archive
3. Review (4R): review-risk, review-readability, review-reliability, review-resilience, review-refuter
4. Judgment Day: jd-judge-a, jd-judge-b, jd-fix-agent`,
		InputSchema: getAgentCriteriaSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getAgentCriteriaInput) (*mcp.CallToolResult, any, error) {
		content, err := guide.ExtractFromProfile(prof, in.Agent)
		if err != nil {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
			}, nil, nil
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: content}},
		}, nil, nil
	})
}

type getModelBenchmarksInput struct {
	Query string `json:"query"`
}

func getModelBenchmarksSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"query"},
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Model ID or name to search for (e.g. 'deepseek-v4-pro', 'kimi', 'qwen3.7')",
			},
		},
	}
}

func registerGetModelBenchmarks(server *mcp.Server, client *api.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "get_model_benchmarks",
		Title: "Get Model Benchmarks",
		Description: `Search OpenRouter for detailed benchmarks and pricing for a specific model.
Use this when you need deeper data on a particular model beyond what list_available_models returns.

Returns: model ID, name, pricing, context length, and artificial_analysis benchmarks.`,
		InputSchema: getModelBenchmarksSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in getModelBenchmarksInput) (*mcp.CallToolResult, any, error) {
		models, err := client.ListORModels(ctx, in.Query)
		if err != nil {
			return errorResult(err), nil, nil
		}

		if len(models) == 0 {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(`No models found matching %q on OpenRouter.`, in.Query)}},
			}, nil, nil
		}

		results := make([]map[string]any, 0, len(models))
		for _, m := range models {
			contextLength := m.ContextLength
			if contextLength == nil && m.TopProvider != nil {
				contextLength = m.TopProvider.ContextLength
			}

			var pricing map[string]float64
			if m.Pricing != nil {
				pricing = map[string]float64{
					"input_per_1M":  api.ParseMoney(m.Pricing.Prompt) * 1_000_000,
					"output_per_1M": api.ParseMoney(m.Pricing.Completion) * 1_000_000,
				}
			}

			var benchmarks map[string]*float64
			if m.Benchmarks != nil && m.Benchmarks.ArtificialAnalysis != nil {
				aa := m.Benchmarks.ArtificialAnalysis
				benchmarks = map[string]*float64{
					"intelligence_index": aa.IntelligenceIndex,
					"coding_index":       aa.CodingIndex,
					"agentic_index":      aa.AgenticIndex,
				}
			}

			results = append(results, map[string]any{
				"id":             m.ID,
				"name":           m.Name,
				"context_length": contextLength,
				"pricing":        pricing,
				"benchmarks":     benchmarks,
			})
		}

		text, err := json.MarshalIndent(map[string]any{
			"query":   in.Query,
			"count":   len(results),
			"results": results,
		}, "", "  ")
		if err != nil {
			return errorResult(err), nil, nil
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: string(text)}},
		}, nil, nil
	})
}

type compareModelsInput struct {
	ModelIDs []string `json:"model_ids"`
}

func compareModelsSchema() map[string]any {
	return map[string]any{
		"type":     "object",
		"required": []string{"model_ids"},
		"properties": map[string]any{
			"model_ids": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"minItems":    2,
				"maxItems":    4,
				"description": "2-4 OpenRouter model IDs to compare (e.g. [\"deepseek/deepseek-v4-pro\", \"moonshotai/kimi-k3\"])",
			},
		},
	}
}

func registerCompareModels(server *mcp.Server, client *api.Client) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "compare_models",
		Title: "Compare Models",
		Description: `Compare 2-4 models side-by-side with benchmarks and pricing from OpenRouter.

Returns a comparison table with:
- Intelligence, Coding, and Agentic indices
- Input and output pricing per 1M tokens
- Context length
- Supported reasoning effort levels
- Winner recommendations by category (best coding, best price, best balance, best intelligence, best agentic)

Use this to evaluate tradeoffs between specific models before recommending one for a role.`,
		InputSchema: compareModelsSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in compareModelsInput) (*mcp.CallToolResult, any, error) {
		result, err := api.CompareModels(ctx, client, in.ModelIDs)
		if err != nil {
			return errorResult(err), nil, nil
		}

		text := api.FormatComparison(result)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	})
}

func errorResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: "Error: " + err.Error()}},
	}
}

type estimateCostInput struct {
	HoursPerDay float64  `json:"hours_per_day"`
	Roles       []string `json:"roles"`
}

func estimateCostSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"hours_per_day": map[string]any{
				"type":        "number",
				"default":     8,
				"description": "Average hours of usage per day (default: 8)",
			},
			"roles": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Filter specific agent roles (e.g. [\"sdd-apply\", \"sdd-verify\"]). Omit for all roles.",
			},
		},
	}
}

func registerEstimateCost(server *mcp.Server, client *api.Client, prof *profile.Profile) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "estimate_cost",
		Title: "Estimate Monthly Cost",
		Description: `Estimates monthly API costs based on your recommended model configuration.

For each agent role, it:
1. Gets the recommended model and its pricing
2. Estimates tokens per session based on agent type (e.g. orchestrator uses ~50K input, sdd-apply uses ~100K input)
3. Calculates monthly cost: tokens × sessions × price

Assumes ~22 working days/month with 1 hour sessions.
Shows breakdown by agent and by provider.

Use this to understand the financial impact before applying a configuration.`,
		InputSchema: estimateCostSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in estimateCostInput) (*mcp.CallToolResult, any, error) {
		result, err := api.EstimateCost(ctx, client, prof, in.HoursPerDay, in.Roles)
		if err != nil {
			return errorResult(err), nil, nil
		}

		text := api.FormatCostResult(result)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	})
}

type validateConfigInput struct{}

func validateConfigSchema() map[string]any {
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
}

func registerValidateConfig(server *mcp.Server, client *api.Client, prof *profile.Profile) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "validate_config",
		Title: "Validate Configuration",
		Description: `Analyzes your current MCP server configuration and checks if it's optimal.

Discovers locally configured providers and API-backed catalogs, lists available models, and evaluates
whether the current setup provides the best quality/price for each agent role.
Returns a configuration score and concrete improvement suggestions. For each
optimal assignment, it also includes the selected model's score breakdown and
runner-up with benchmark contributions and denominator derivation.

		Use this to quickly assess if your setup is complete or if adding more
		provider credentials would improve recommendations.`,
		InputSchema: validateConfigSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in validateConfigInput) (*mcp.CallToolResult, any, error) {
		result, err := api.ValidateConfig(ctx, client, prof)
		if err != nil {
			return errorResult(err), nil, nil
		}

		text := api.FormatValidation(result)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	})
}

type exportConfigInput struct {
	Roles []string `json:"roles"`
}

func exportConfigSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"roles": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Filter specific roles (optional)",
			},
		},
	}
}

func registerExportConfig(server *mcp.Server, client *api.Client, prof *profile.Profile) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "export_config",
		Title: "Export Configuration",
		Description: `Export recommended model configuration to opencode.json format (SAFE: only updates model field).

Reads your existing opencode.json, generates model recommendations,
and returns an updated JSON with ONLY the "model" field changed per agent.
All other config (prompts, tools, permissions) is preserved.

This tool NEVER writes to disk. It returns the JSON for you to review and apply manually.

Use this after recommend_config to get a ready-to-paste opencode.json.`,
		InputSchema: exportConfigSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in exportConfigInput) (*mcp.CallToolResult, any, error) {
		result, err := api.ExportConfig(ctx, client, prof, "", in.Roles)
		if err != nil {
			return errorResult(err), nil, nil
		}

		text := api.FormatExportResult(result)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	})
}

type recommendConfigInput struct {
	Roles []string `json:"roles"`
}

func recommendConfigSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"roles": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Filter specific agent roles (e.g. [\"sdd-apply\", \"sdd-verify\"]). Omit for all roles.",
			},
		},
	}
}

func registerRecommendConfig(server *mcp.Server, client *api.Client, prof *profile.Profile) {
	mcp.AddTool(server, &mcp.Tool{
		Name:  "recommend_config",
		Title: "Recommend Configuration",
		Description: `Recommends the best model for each agent role based on your configured providers and model benchmarks.

Discovers local OpenCode provider credentials and configured API keys, lists available
models from Go/Zen catalogs and local providers, cross-references with OpenRouter
benchmarks, and recommends the optimal model per agent role using quality/price ratio.

Agent roles evaluated:
1. Orchestrator (CRÍTICO) - routing, instruction following
2. SDD agents: init, onboard, explore, propose, spec, design, tasks, apply, verify, archive
3. Review (4R): risk, readability, reliability, resilience, refuter
4. Judgment Day: judge-a, judge-b, fix-agent

Pass specific roles to filter recommendations. Omit for the complete set.

Each recommendation includes an explainable score breakdown for the selected model and runner-up: benchmark values, weights, contributions, denominator derivation, and final ranking score.`,
		InputSchema: recommendConfigSchema(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in recommendConfigInput) (*mcp.CallToolResult, any, error) {
		providers, recs, err := api.RecommendConfig(ctx, client, prof, in.Roles)
		if err != nil {
			return errorResult(err), nil, nil
		}

		text := api.FormatRecommendations(providers, recs)
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text}},
		}, nil, nil
	})
}
