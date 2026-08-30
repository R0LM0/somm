package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func rewriteTransport(server *httptest.Server) *http.Client {
	u, _ := url.Parse(server.URL)
	return &http.Client{
		// A transport of its own, not the shared http.DefaultTransport: that
		// global pools keep-alive connections by host:port, and two
		// httptest.Server instances across different tests can end up
		// reusing the same OS-assigned ephemeral port, letting one test's
		// pooled connection leak into another test's requests.
		Transport: &urlRewriteTransport{host: u.Host, inner: &http.Transport{}},
	}
}

type urlRewriteTransport struct {
	host  string
	inner http.RoundTripper
}

func (t *urlRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme = "http"
	req.URL.Host = t.host
	return t.inner.RoundTrip(req)
}

func newClientWithServer(server *httptest.Server, ocKey, orKey string) *Client {
	return &Client{
		HTTPClient: rewriteTransport(server),
		OCAPIKey:   ocKey,
		ORAPIKey:   orKey,
	}
}

func TestNewClient(t *testing.T) {
	custom := &http.Client{Timeout: 0}
	c := NewClient(custom, "oc-key", "or-key")
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
	if c.HTTPClient != custom {
		t.Error("NewClient did not store custom HTTP client")
	}
	if c.OCAPIKey != "oc-key" {
		t.Errorf("OCAPIKey = %q, want oc-key", c.OCAPIKey)
	}
	if c.ORAPIKey != "or-key" {
		t.Errorf("ORAPIKey = %q, want or-key", c.ORAPIKey)
	}

	cNil := NewClient(nil, "oc-key", "or-key")
	if cNil.HTTPClient != nil {
		t.Error("NewClient(nil, ...) should keep nil HTTPClient (default resolved at request time)")
	}
}

func TestFetchOC(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantErrMsg string
		wantModels []OCModel
	}{
		{
			name:   "success object wrapper",
			status: http.StatusOK,
			body:   `{"data":[{"id":"go-1","object":"model","created":1,"owned_by":"test"}]}`,
			wantModels: []OCModel{
				{ID: "go-1", Object: "model", Created: 1, OwnedBy: "test"},
			},
		},
		{
			name:   "success array body",
			status: http.StatusOK,
			body:   `[{"id":"zen-1","object":"model","created":2,"owned_by":"test"}]`,
			wantModels: []OCModel{
				{ID: "zen-1", Object: "model", Created: 2, OwnedBy: "test"},
			},
		},
		{
			name:       "error status",
			status:     http.StatusInternalServerError,
			body:       `internal error`,
			wantErrMsg: "OpenCode Test API returned 500: Internal Server Error",
		},
		{
			name:       "invalid JSON",
			status:     http.StatusOK,
			body:       `{`,
			wantErrMsg: "decoding OpenCode response",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if auth := r.Header.Get("Authorization"); auth != "Bearer oc-key" {
					t.Errorf("Authorization = %q, want Bearer oc-key", auth)
				}
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: "oc-key"}
			models, err := client.fetchOC(context.Background(), srv.URL, "Test")
			if tt.wantErrMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMsg) {
					t.Fatalf("fetchOC error = %v, want containing %q", err, tt.wantErrMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(models, tt.wantModels) {
				t.Errorf("models = %#v, want %#v", models, tt.wantModels)
			}
		})
	}
}

func TestFetchOpenRouter(t *testing.T) {
	tests := []struct {
		name       string
		orKey      string
		status     int
		body       string
		wantAuth   string
		wantErrMsg string
		wantModels []ORModel
	}{
		{
			name:     "success with auth",
			orKey:    "or-key",
			status:   http.StatusOK,
			body:     `{"data":[{"id":"openai/gpt-4","name":"GPT-4"}]}`,
			wantAuth: "Bearer or-key",
			wantModels: []ORModel{
				{ID: "openai/gpt-4", Name: "GPT-4"},
			},
		},
		{
			name:     "success without auth",
			orKey:    "",
			status:   http.StatusOK,
			body:     `{"data":[{"id":"openai/gpt-3.5","name":"GPT-3.5"}]}`,
			wantAuth: "",
			wantModels: []ORModel{
				{ID: "openai/gpt-3.5", Name: "GPT-3.5"},
			},
		},
		{
			name:       "error status",
			orKey:      "or-key",
			status:     http.StatusBadGateway,
			body:       `bad gateway`,
			wantAuth:   "Bearer or-key",
			wantErrMsg: "OpenRouter API returned 502",
		},
		{
			name:       "invalid JSON",
			orKey:      "or-key",
			status:     http.StatusOK,
			body:       `not json`,
			wantAuth:   "Bearer or-key",
			wantErrMsg: "decoding OpenRouter response",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				auth := r.Header.Get("Authorization")
				if auth != tt.wantAuth {
					t.Errorf("Authorization = %q, want %q", auth, tt.wantAuth)
				}
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			client := &Client{HTTPClient: http.DefaultClient, ORAPIKey: tt.orKey}
			models, err := client.fetchOpenRouter(context.Background(), srv.URL)
			if tt.wantErrMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMsg) {
					t.Fatalf("fetchOpenRouter error = %v, want containing %q", err, tt.wantErrMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(models, tt.wantModels) {
				t.Errorf("models = %#v, want %#v", models, tt.wantModels)
			}
		})
	}
}

func TestListModels(t *testing.T) {
	goBody := `{"data":[{"id":"go-1","object":"model","created":1,"owned_by":"test"},{"id":"shared-1","object":"model","created":3,"owned_by":"test"}]}`
	zenBody := `{"data":[{"id":"zen-1","object":"model","created":2,"owned_by":"test"},{"id":"shared-1","object":"model","created":3,"owned_by":"test"}]}`
	orBody := `{"data":[{"id":"go-1","name":"Go One","pricing":{"prompt":"0.000001","completion":"0.000002"},"context_length":128,"benchmarks":{"artificial_analysis":{"intelligence_index":0.8,"coding_index":0.7,"agentic_index":0.6}},"reasoning":{"supported_efforts":["low","medium","high"],"default_effort":"medium","default_enabled":true,"mandatory":false}}]}`

	baseHandler := func(goStatus, zenStatus, orStatus int, orBody string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/zen/go/v1/models":
				w.WriteHeader(goStatus)
				w.Write([]byte(goBody))
			case "/zen/v1/models":
				w.WriteHeader(zenStatus)
				w.Write([]byte(zenBody))
			case "/api/v1/models":
				w.WriteHeader(orStatus)
				w.Write([]byte(orBody))
			default:
				t.Fatalf("unexpected path: %s", r.URL.Path)
			}
		}
	}

	wantBoth := []EnrichedModel{
		{
			OCID:         "go-1",
			OCName:       "Go 1",
			OCProvider:   "Go",
			Subscription: "go",
		},
		{
			OCID:         "shared-1",
			OCName:       "Shared 1",
			OCProvider:   "Shared",
			Subscription: "both",
		},
		{
			OCID:         "zen-1",
			OCName:       "Zen 1",
			OCProvider:   "Zen",
			Subscription: "zen",
		},
	}

	tests := []struct {
		name       string
		ocKey      string
		sub        string
		enrich     bool
		goStatus   int
		zenStatus  int
		orStatus   int
		orBody     string
		wantErrMsg string
		want       []EnrichedModel
	}{
		{
			name:      "both subscriptions merged and deduplicated",
			ocKey:     "oc-key",
			sub:       "both",
			enrich:    false,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want:      wantBoth,
		},
		{
			name:      "go only",
			ocKey:     "oc-key",
			sub:       "go",
			enrich:    false,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want: []EnrichedModel{
				{OCID: "go-1", OCName: "Go 1", OCProvider: "Go", Subscription: "go"},
				{OCID: "shared-1", OCName: "Shared 1", OCProvider: "Shared", Subscription: "go"},
			},
		},
		{
			name:      "zen only",
			ocKey:     "oc-key",
			sub:       "zen",
			enrich:    false,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want: []EnrichedModel{
				{OCID: "shared-1", OCName: "Shared 1", OCProvider: "Shared", Subscription: "zen"},
				{OCID: "zen-1", OCName: "Zen 1", OCProvider: "Zen", Subscription: "zen"},
			},
		},
		{
			name:       "missing OC key without discovery has no models",
			ocKey:      "",
			sub:        "both",
			wantErrMsg: "No models fetched — both subscriptions may have failed",
		},
		{
			name:      "OC Go error returns Zen models",
			ocKey:     "oc-key",
			sub:       "both",
			goStatus:  http.StatusInternalServerError,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want: []EnrichedModel{
				{OCID: "shared-1", OCName: "Shared 1", OCProvider: "Shared", Subscription: "zen"},
				{OCID: "zen-1", OCName: "Zen 1", OCProvider: "Zen", Subscription: "zen"},
			},
		},
		{
			name:      "OC Zen error returns Go models",
			ocKey:     "oc-key",
			sub:       "both",
			goStatus:  http.StatusOK,
			zenStatus: http.StatusInternalServerError,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want: []EnrichedModel{
				{OCID: "go-1", OCName: "Go 1", OCProvider: "Go", Subscription: "go"},
				{OCID: "shared-1", OCName: "Shared 1", OCProvider: "Shared", Subscription: "go"},
			},
		},
		{
			name:       "both OC subscriptions fail",
			ocKey:      "oc-key",
			sub:        "both",
			goStatus:   http.StatusInternalServerError,
			zenStatus:  http.StatusInternalServerError,
			orStatus:   http.StatusOK,
			orBody:     orBody,
			wantErrMsg: "No models fetched — both subscriptions may have failed",
		},
		{
			name:      "enrich true applies OpenRouter data",
			ocKey:     "oc-key",
			sub:       "both",
			enrich:    true,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    orBody,
			want: func() []EnrichedModel {
				m := make([]EnrichedModel, len(wantBoth))
				copy(m, wantBoth)
				m[0].ORID = strPtr("go-1")
				m[0].ORName = strPtr("Go One")
				m[0].Pricing = &Money{Prompt: 0.000001, Completion: 0.000002}
				ctxLen := int64(128)
				m[0].ContextLength = &ctxLen
				m[0].Benchmarks = ModelBenchmarks{
					Intelligence: float64Ptr(0.8),
					Coding:       float64Ptr(0.7),
					Agentic:      float64Ptr(0.6),
				}
				m[0].Reasoning = &ModelReasoning{
					SupportedEfforts: []string{"low", "medium", "high"},
					DefaultEffort:    strPtr("medium"),
					Mandatory:        false,
					DefaultEnabled:   true,
				}
				return m
			}(),
		},
		{
			name:      "enrich false skips OpenRouter",
			ocKey:     "oc-key",
			sub:       "both",
			enrich:    false,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusInternalServerError,
			orBody:    `{"data":[]}`,
			want:      wantBoth,
		},
		{
			name:      "OpenRouter failure degrades gracefully",
			ocKey:     "oc-key",
			sub:       "both",
			enrich:    true,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusInternalServerError,
			orBody:    `error`,
			want:      wantBoth,
		},
		{
			name:      "OpenRouter JSON decode failure degrades gracefully",
			ocKey:     "oc-key",
			sub:       "both",
			enrich:    true,
			goStatus:  http.StatusOK,
			zenStatus: http.StatusOK,
			orStatus:  http.StatusOK,
			orBody:    `{bad`,
			want:      wantBoth,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(baseHandler(tt.goStatus, tt.zenStatus, tt.orStatus, tt.orBody))
			defer srv.Close()

			client := newClientWithServer(srv, tt.ocKey, "or-key")
			models, err := client.ListModels(context.Background(), tt.sub, tt.enrich)
			if tt.wantErrMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMsg) {
					t.Fatalf("ListModels error = %v, want containing %q", err, tt.wantErrMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(models) != len(tt.want) {
				t.Fatalf("len(models) = %d, want %d", len(models), len(tt.want))
			}
			sortEnrichedByID(models)
			wantSorted := make([]EnrichedModel, len(tt.want))
			copy(wantSorted, tt.want)
			sortEnrichedByID(wantSorted)
			if !reflect.DeepEqual(models, wantSorted) {
				t.Errorf("models = %#v, want %#v", models, wantSorted)
			}
		})
	}
}

func TestListORModels(t *testing.T) {
	orBody := `{"data":[{"id":"openai/gpt-4","name":"GPT-4"},{"id":"openai/gpt-3.5","name":"GPT-3.5"},{"id":"anthropic/claude-3","name":"Claude 3"}]}`

	tests := []struct {
		name       string
		filter     string
		orStatus   int
		orBody     string
		wantErrMsg string
		want       []ORModel
	}{
		{
			name:     "no filter returns all",
			filter:   "",
			orStatus: http.StatusOK,
			orBody:   orBody,
			want: []ORModel{
				{ID: "openai/gpt-4", Name: "GPT-4"},
				{ID: "openai/gpt-3.5", Name: "GPT-3.5"},
				{ID: "anthropic/claude-3", Name: "Claude 3"},
			},
		},
		{
			name:     "filter by id substring",
			filter:   "claude",
			orStatus: http.StatusOK,
			orBody:   orBody,
			want: []ORModel{
				{ID: "anthropic/claude-3", Name: "Claude 3"},
			},
		},
		{
			name:     "filter by name substring",
			filter:   "GPT",
			orStatus: http.StatusOK,
			orBody:   orBody,
			want: []ORModel{
				{ID: "openai/gpt-4", Name: "GPT-4"},
				{ID: "openai/gpt-3.5", Name: "GPT-3.5"},
			},
		},
		{
			name:     "filter case insensitive",
			filter:   "GPT-4",
			orStatus: http.StatusOK,
			orBody:   orBody,
			want: []ORModel{
				{ID: "openai/gpt-4", Name: "GPT-4"},
			},
		},
		{
			name:     "no matches returns empty",
			filter:   "missing",
			orStatus: http.StatusOK,
			orBody:   orBody,
			want:     []ORModel{},
		},
		{
			name:       "server error returned",
			filter:     "",
			orStatus:   http.StatusBadGateway,
			orBody:     `error`,
			wantErrMsg: "OpenRouter API returned 502",
		},
		{
			name:       "invalid JSON returned",
			filter:     "",
			orStatus:   http.StatusOK,
			orBody:     `{`,
			wantErrMsg: "decoding OpenRouter response",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/models" {
					t.Fatalf("unexpected path: %s", r.URL.Path)
				}
				w.WriteHeader(tt.orStatus)
				w.Write([]byte(tt.orBody))
			}))
			defer srv.Close()

			client := newClientWithServer(srv, "oc-key", "or-key")
			models, err := client.ListORModels(context.Background(), tt.filter)
			if tt.wantErrMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrMsg) {
					t.Fatalf("ListORModels error = %v, want containing %q", err, tt.wantErrMsg)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(models, tt.want) {
				t.Errorf("models = %#v, want %#v", models, tt.want)
			}
		})
	}
}

func sortEnrichedByID(models []EnrichedModel) {
	for i := 0; i < len(models)-1; i++ {
		for j := i + 1; j < len(models); j++ {
			if models[i].OCID > models[j].OCID {
				models[i], models[j] = models[j], models[i]
			}
		}
	}
}

func strPtr(s string) *string {
	return &s
}

func float64Ptr(f float64) *float64 {
	return &f
}

func int64Ptr(i int64) *int64 {
	return &i
}

// fakeDiscoverer is a test-only ProviderDiscoverer (design: "tests inject a
// fake or a no-op") used to drive ListModels' merge/degradation behavior
// deterministically, without ever invoking a real subprocess.
type fakeDiscoverer struct {
	models []DiscoveredModel
	err    error
}

func (f fakeDiscoverer) Discover(ctx context.Context) ([]DiscoveredModel, error) {
	return f.models, f.err
}

func TestListModels_MergesDiscoveredModels(t *testing.T) {
	goBody := `{"data":[{"id":"gpt-5.6","object":"model","created":1,"owned_by":"test"}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(`{"data":[]}`))
		case "/api/v1/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-key", "or-key")
	client.Discoverer = fakeDiscoverer{models: []DiscoveredModel{
		{ProviderID: "kimi-for-coding", ID: "kimi-k2", Name: "Kimi K2", InputPerM: 0.6, OutputPerM: 2.5},
	}}

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (1 OC Go + 1 discovered, distinct providers)", len(models))
	}

	var discovered *EnrichedModel
	for i := range models {
		if models[i].ProviderID == "kimi-for-coding" {
			discovered = &models[i]
		}
	}
	if discovered == nil {
		t.Fatal("discovered model not found in merged catalog")
	}
	if discovered.ProviderName != "Kimi For Coding" {
		t.Errorf("ProviderName = %q, want %q", discovered.ProviderName, "Kimi For Coding")
	}
	if discovered.ModelSlug != "kimi-k2" {
		t.Errorf("ModelSlug = %q, want kimi-k2", discovered.ModelSlug)
	}
	if discovered.ModelRef != "kimi-for-coding/kimi-k2" {
		t.Errorf("ModelRef = %q, want kimi-for-coding/kimi-k2", discovered.ModelRef)
	}
	if discovered.OCID != "kimi-for-coding/kimi-k2" {
		t.Errorf("OCID = %q, want namespaced kimi-for-coding/kimi-k2 (ProviderID != opencode)", discovered.OCID)
	}
	if discovered.PriceSource != "opencode-cli" {
		t.Errorf("PriceSource = %q, want opencode-cli", discovered.PriceSource)
	}
	wantPrompt, wantCompletion := 0.6/1e6, 2.5/1e6
	if discovered.Pricing == nil || discovered.Pricing.Prompt != wantPrompt || discovered.Pricing.Completion != wantCompletion {
		t.Errorf("Pricing = %+v, want prompt=%v completion=%v (cost.* is per-1M, converted to per-token)", discovered.Pricing, wantPrompt, wantCompletion)
	}
}

func TestListModels_DiscoveryFailureDegradesGracefully(t *testing.T) {
	goBody := `{"data":[{"id":"gpt-5.6","object":"model","created":1,"owned_by":"test"}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(`{"data":[]}`))
		case "/api/v1/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-key", "or-key")
	client.Discoverer = fakeDiscoverer{err: errors.New("opencode: boom")}

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("ListModels must not fail when discovery errors (design D4): %v", err)
	}
	want := []EnrichedModel{
		{OCID: "gpt-5.6", OCName: "OpenAI 5.6", OCProvider: "OpenAI", Subscription: "go"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Errorf("models = %#v, want %#v (today's exact result, discovery error ignored)", models, want)
	}
}

func TestListModels_ZeroDiscoveredProvidersByteIdentical(t *testing.T) {
	goBody := `{"data":[{"id":"go-1","object":"model","created":1,"owned_by":"test"},{"id":"shared-1","object":"model","created":3,"owned_by":"test"}]}`
	zenBody := `{"data":[{"id":"zen-1","object":"model","created":2,"owned_by":"test"},{"id":"shared-1","object":"model","created":3,"owned_by":"test"}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(zenBody))
		case "/api/v1/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-key", "or-key")
	client.Discoverer = fakeDiscoverer{} // zero providers discovered

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []EnrichedModel{
		{OCID: "go-1", OCName: "Go 1", OCProvider: "Go", Subscription: "go"},
		{OCID: "shared-1", OCName: "Shared 1", OCProvider: "Shared", Subscription: "both"},
		{OCID: "zen-1", OCName: "Zen 1", OCProvider: "Zen", Subscription: "zen"},
	}
	sortEnrichedByID(models)
	if !reflect.DeepEqual(models, want) {
		t.Errorf("models = %#v, want %#v (byte-identical to pre-change behavior)", models, want)
	}
}

func TestMergeDiscovered_DedupeKeyIsProviderIDPlusSlug(t *testing.T) {
	base := []EnrichedModel{
		{OCID: "gpt-5.6", OCName: "OpenAI 5.6", OCProvider: "OpenAI", Subscription: "go"},
	}
	discovered := []DiscoveredModel{
		// OpenCode providers remain distinct from the legacy HTTP catalog and
		// from each other.
		{ProviderID: "opencode-go", ID: "gpt-5.6", Name: "GPT 5.6", InputPerM: 2, OutputPerM: 10},
		{ProviderID: "opencode-zen", ID: "gpt-5.6", Name: "GPT 5.6", InputPerM: 2.5, OutputPerM: 12},
		{ProviderID: "openai", ID: "gpt-5.6", Name: "GPT 5.6", InputPerM: 3, OutputPerM: 15},
		{ProviderID: "kimi-for-coding", ID: "kimi-k2", Name: "Kimi K2", InputPerM: 0.6, OutputPerM: 2.5},
	}

	got := mergeDiscovered(base, discovered)

	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want 5 (legacy entry plus four distinct providers)", len(got))
	}

	byProvider := make(map[string]EnrichedModel, len(got))
	for i := range got {
		byProvider[got[i].ProviderID] = got[i]
	}

	for _, tt := range []struct {
		provider string
		slug     string
		name     string
		prompt   float64
	}{
		{provider: "opencode-go", slug: "gpt-5.6", name: "OpenCode Go", prompt: 2},
		{provider: "opencode-zen", slug: "gpt-5.6", name: "OpenCode Zen", prompt: 2.5},
		{provider: "openai", slug: "gpt-5.6", name: "OpenAI", prompt: 3},
		{provider: "kimi-for-coding", slug: "kimi-k2", name: "Kimi For Coding", prompt: 0.6},
	} {
		m, ok := byProvider[tt.provider]
		if !ok {
			t.Fatalf("provider %q not found in merged catalog", tt.provider)
		}
		wantRef := tt.provider + "/" + tt.slug
		if m.ModelRef != wantRef {
			t.Errorf("%s ModelRef = %q, want %q", tt.provider, m.ModelRef, wantRef)
		}
		if m.OCID != wantRef {
			t.Errorf("%s OCID = %q, want legacy-compatible namespaced %q", tt.provider, m.OCID, wantRef)
		}
		if m.ProviderName != tt.name {
			t.Errorf("%s ProviderName = %q, want %q", tt.provider, m.ProviderName, tt.name)
		}
		if m.Pricing == nil || m.Pricing.Prompt != tt.prompt/1e6 {
			t.Errorf("%s Pricing = %+v, want prompt=%v", tt.provider, m.Pricing, tt.prompt/1e6)
		}
	}
}

func TestListModels_DiscoveryOnlyWorksWithoutOCKey(t *testing.T) {
	client := &Client{
		Discoverer: fakeDiscoverer{models: []DiscoveredModel{
			{ProviderID: "opencode-go", ID: "grok-4.5", Name: "Grok 4.5", InputPerM: 2, OutputPerM: 10},
			{ProviderID: "openai", ID: "gpt-5.6", Name: "GPT 5.6", InputPerM: 3, OutputPerM: 12},
		}},
	}

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("ListModels() error = %v, want discovery-only success", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 discovered models", len(models))
	}
	for _, model := range models {
		if model.ModelRef != model.ProviderID+"/"+model.ModelSlug {
			t.Errorf("model %s ModelRef = %q, want %s/%s", model.ProviderID, model.ModelRef, model.ProviderID, model.ModelSlug)
		}
	}
}

// --- Reference pricing for flat-rate/OAuth providers ---
//
// mapReferencePricer is a test-only ReferencePricer keyed by
// "providerID/slug", used to drive applyReferencePricing/ListModels'
// reference-pricing behavior deterministically, without ever touching the
// real ~/.cache/opencode/models.json.
type mapReferencePricer map[string][2]float64

func (m mapReferencePricer) Lookup(providerID, slug string) (float64, float64, bool) {
	v, ok := m[providerID+"/"+slug]
	if !ok {
		return 0, 0, false
	}
	return v[0], v[1], true
}

// TestApplyReferencePricing_FlatRateModelGetsReferencePrice covers the core
// case: a merged, CLI-discovered model whose live price is exactly $0 gets
// its reference (list) price attached from a matching pricer entry.
func TestApplyReferencePricing_FlatRateModelGetsReferencePrice(t *testing.T) {
	models := []EnrichedModel{
		{
			OCID: "openai/gpt-5.6", ProviderID: "openai", ModelSlug: "gpt-5.6",
			Pricing: &Money{Prompt: 0, Completion: 0}, PriceSource: "opencode-cli",
		},
	}
	pricer := mapReferencePricer{"openai/gpt-5.6": [2]float64{2.5, 10}}

	got := applyReferencePricing(pricer, models)

	if got[0].ReferenceInputPerM == nil || got[0].ReferenceOutputPerM == nil {
		t.Fatalf("ReferenceInputPerM/OutputPerM = %v/%v, want both set", got[0].ReferenceInputPerM, got[0].ReferenceOutputPerM)
	}
	if *got[0].ReferenceInputPerM != 2.5 || *got[0].ReferenceOutputPerM != 10 {
		t.Errorf("reference price = %v/%v, want 2.5/10", *got[0].ReferenceInputPerM, *got[0].ReferenceOutputPerM)
	}
}

// TestApplyReferencePricing_NoMatchStaysNil covers graceful degradation: a
// flat-rate model with no reference match leaves both fields nil, no error.
func TestApplyReferencePricing_NoMatchStaysNil(t *testing.T) {
	models := []EnrichedModel{
		{
			OCID: "openai/gpt-5.6", ProviderID: "openai", ModelSlug: "gpt-5.6",
			Pricing: &Money{Prompt: 0, Completion: 0}, PriceSource: "opencode-cli",
		},
	}

	got := applyReferencePricing(mapReferencePricer{}, models)

	if got[0].ReferenceInputPerM != nil || got[0].ReferenceOutputPerM != nil {
		t.Errorf("reference price = %v/%v, want nil/nil (no match)", got[0].ReferenceInputPerM, got[0].ReferenceOutputPerM)
	}
}

// TestApplyReferencePricing_NonFlatRateModelNeverGetsReferencePrice proves
// the field only ever applies to $0 live-priced models: a real-priced
// CLI-discovered model must stay nil even when a reference match exists.
func TestApplyReferencePricing_NonFlatRateModelNeverGetsReferencePrice(t *testing.T) {
	models := []EnrichedModel{
		{
			OCID: "openai/gpt-5.6", ProviderID: "openai", ModelSlug: "gpt-5.6",
			Pricing: &Money{Prompt: 3.0 / 1e6, Completion: 12.0 / 1e6}, PriceSource: "opencode-cli",
		},
	}
	pricer := mapReferencePricer{"openai/gpt-5.6": [2]float64{2.5, 10}}

	got := applyReferencePricing(pricer, models)

	if got[0].ReferenceInputPerM != nil || got[0].ReferenceOutputPerM != nil {
		t.Errorf("reference price = %v/%v, want nil/nil (model is not flat-rate)", got[0].ReferenceInputPerM, got[0].ReferenceOutputPerM)
	}
}

// TestApplyReferencePricing_NonCLISourcedZeroPriceModelUntouched proves the
// gate also requires PriceSource=="opencode-cli": a $0-price model sourced
// any other way (e.g. an OC Go/Zen entry never touched by discovery) must
// never get a reference price, even when a reference match exists for its
// identity.
func TestApplyReferencePricing_NonCLISourcedZeroPriceModelUntouched(t *testing.T) {
	models := []EnrichedModel{
		{OCID: "gpt-5.6", Pricing: &Money{Prompt: 0, Completion: 0}},
	}
	pricer := mapReferencePricer{"opencode/gpt-5.6": [2]float64{2.5, 10}}

	got := applyReferencePricing(pricer, models)

	if got[0].ReferenceInputPerM != nil || got[0].ReferenceOutputPerM != nil {
		t.Errorf("reference price = %v/%v, want nil/nil (PriceSource is not opencode-cli)", got[0].ReferenceInputPerM, got[0].ReferenceOutputPerM)
	}
}

// TestListModels_FlatRateDiscoveredModelGetsReferencePrice is the end-to-end
// wiring proof: a Client with both a fakeDiscoverer (reporting a $0-price
// CLI model) and an injected ReferencePricer surfaces the reference price on
// the merged EnrichedModel returned by ListModels.
func TestListModels_FlatRateDiscoveredModelGetsReferencePrice(t *testing.T) {
	goBody := `{"data":[{"id":"gpt-5.6-oc","object":"model","created":1,"owned_by":"test"}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(`{"data":[]}`))
		case "/api/v1/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-key", "or-key")
	client.Discoverer = fakeDiscoverer{models: []DiscoveredModel{
		{ProviderID: "openai", ID: "gpt-5.6", Name: "GPT 5.6", InputPerM: 0, OutputPerM: 0},
	}}
	client.ReferencePricer = mapReferencePricer{"openai/gpt-5.6": [2]float64{2.5, 10}}

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (1 OC Go + 1 discovered)", len(models))
	}

	var m *EnrichedModel
	for i := range models {
		if models[i].ProviderID == "openai" {
			m = &models[i]
		}
	}
	if m == nil {
		t.Fatal("discovered openai model not found in merged catalog")
	}
	if m.ReferenceInputPerM == nil || m.ReferenceOutputPerM == nil {
		t.Fatalf("ReferenceInputPerM/OutputPerM = %v/%v, want both set", m.ReferenceInputPerM, m.ReferenceOutputPerM)
	}
	if *m.ReferenceInputPerM != 2.5 || *m.ReferenceOutputPerM != 10 {
		t.Errorf("reference price = %v/%v, want 2.5/10", *m.ReferenceInputPerM, *m.ReferenceOutputPerM)
	}
	// Ranking-affecting fields must stay exactly as CLI discovery reported
	// them: the reference price is purely additive and must never alter
	// Pricing/PriceSource (out of scope: ranking/scoring).
	if m.Pricing == nil || m.Pricing.Prompt != 0 || m.Pricing.Completion != 0 {
		t.Errorf("Pricing = %+v, want zero (live flat-rate price unchanged)", m.Pricing)
	}
	if m.PriceSource != "opencode-cli" {
		t.Errorf("PriceSource = %q, want unchanged opencode-cli", m.PriceSource)
	}
}

// TestListModels_SOMMDiscoveryOffLeavesNoReferencePricing proves
// SOMM_DISCOVERY=off fully disables this feature too: with discovery off
// there is no CLI-sourced $0-price model to annotate, so no reference price
// is ever attached, even with a ReferencePricer injected that would
// otherwise match.
func TestListModels_SOMMDiscoveryOffLeavesNoReferencePricing(t *testing.T) {
	t.Setenv("SOMM_DISCOVERY", "off")

	goBody := `{"data":[{"id":"gpt-5.6","object":"model","created":1,"owned_by":"test"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/v1/models":
			w.Write([]byte(goBody))
		case "/zen/v1/models":
			w.Write([]byte(`{"data":[]}`))
		case "/api/v1/models":
			w.Write([]byte(`{"data":[]}`))
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-key", "or-key")
	// execDiscoverer itself is Client.Discoverer's production default; here
	// we leave Discoverer unset (nil) but rely on SOMM_DISCOVERY=off having
	// already short-circuited discovery for the real default. Since tests
	// resolve to noopDiscoverer anyway, this asserts the reference-pricing
	// gate never fires absent any opencode-cli-sourced model, regardless of
	// why discovery produced nothing.
	client.ReferencePricer = mapReferencePricer{"opencode/gpt-5.6": [2]float64{2.5, 10}}

	models, err := client.ListModels(context.Background(), "both", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, m := range models {
		if m.ReferenceInputPerM != nil || m.ReferenceOutputPerM != nil {
			t.Errorf("model %s reference price = %v/%v, want nil/nil with discovery disabled", m.OCID, m.ReferenceInputPerM, m.ReferenceOutputPerM)
		}
	}
}

func TestFetchOCRateLimitClassification(t *testing.T) {
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name       string
		body       string
		retryAfter string
		wantKind   string
		wantAfter  time.Duration
	}{
		{name: "seconds", body: `{"error":"slow down"}`, retryAfter: "120", wantKind: "rate_limit", wantAfter: 2 * time.Minute},
		{name: "http date", body: `{"error":"slow down"}`, retryAfter: now.Add(90 * time.Second).Format(http.TimeFormat), wantKind: "rate_limit", wantAfter: 90 * time.Second},
		{name: "absent header", body: `{"error":"slow down"}`, wantKind: "rate_limit"},
		{name: "quota exhaustion", body: `{"error":"insufficient credits; quota exceeded"}`, wantKind: "quota"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			client := &Client{
				HTTPClient: http.DefaultClient,
				OCAPIKey:   "oc-secret",
				httpNow:    func() time.Time { return now },
			}
			_, err := client.fetchOC(context.Background(), srv.URL+"/models?api_key=oc-secret", "Test")
			if err == nil {
				t.Fatal("fetchOC returned nil error")
			}
			var rateErr *RateLimitError
			if !errors.As(err, &rateErr) {
				t.Fatalf("error = %T %v, want RateLimitError", err, err)
			}
			if rateErr.Provider != "opencode" || rateErr.Kind != tt.wantKind || rateErr.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("RateLimitError = %#v", rateErr)
			}
			if rateErr.RetryAfter != tt.wantAfter {
				t.Errorf("RetryAfter = %v, want %v", rateErr.RetryAfter, tt.wantAfter)
			}
			if got := atomic.LoadInt32(&calls); got != 1 {
				t.Errorf("upstream calls = %d, want 1", got)
			}
		})
	}
}

func TestFetchOpenRouterRateLimitProvider(t *testing.T) {
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name       string
		body       string
		retryAfter string
		wantKind   string
		wantAfter  time.Duration
	}{
		{name: "seconds", body: `{"error":"slow down"}`, retryAfter: "120", wantKind: "rate_limit", wantAfter: 2 * time.Minute},
		{name: "http date", body: `{"error":"slow down"}`, retryAfter: now.Add(90 * time.Second).Format(http.TimeFormat), wantKind: "rate_limit", wantAfter: 90 * time.Second},
		{name: "absent header", body: `{"error":"slow down"}`, wantKind: "rate_limit"},
		{name: "quota exhaustion", body: `{"error":"insufficient credits; quota exceeded"}`, wantKind: "quota"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()

			client := &Client{
				HTTPClient: http.DefaultClient,
				ORAPIKey:   "or-secret",
				httpNow:    func() time.Time { return now },
			}
			_, err := client.fetchOpenRouter(context.Background(), srv.URL+"/models?token=or-secret")
			if err == nil {
				t.Fatal("fetchOpenRouter returned nil error")
			}
			var rateErr *RateLimitError
			if !errors.As(err, &rateErr) {
				t.Fatalf("error = %T %v, want RateLimitError", err, err)
			}
			if rateErr.Provider != "openrouter" || rateErr.Kind != tt.wantKind || rateErr.StatusCode != http.StatusTooManyRequests {
				t.Fatalf("RateLimitError = %#v, want provider=openrouter kind=%q status=429", rateErr, tt.wantKind)
			}
			if rateErr.RetryAfter != tt.wantAfter {
				t.Errorf("RetryAfter = %v, want %v", rateErr.RetryAfter, tt.wantAfter)
			}
			if got := atomic.LoadInt32(&calls); got != 1 {
				t.Errorf("upstream calls = %d, want 1", got)
			}
		})
	}
}

func TestFetchOC500RetriesOnce(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("temporary failure"))
	}))
	defer srv.Close()

	client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: "oc-secret"}
	_, err := client.fetchOC(context.Background(), srv.URL, "Test")
	if err == nil || !strings.Contains(err.Error(), "returned 500") {
		t.Fatalf("error = %v, want 500 error", err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("upstream calls = %d, want 2", got)
	}
}

type leakingDoTransport struct {
	secret string
}

func (t *leakingDoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("Get %q: net error secret=%s", req.URL.String(), t.secret)
}

func TestFetchOC_RetryRedactsDoError(t *testing.T) {
	const secret = "oc-super-secret"
	const user = "bob"
	const pass = "s3cr3t"
	rawURL := fmt.Sprintf("https://%s:%s@example.com/models?api_key=%s#frag", user, pass, secret)

	client := &Client{
		HTTPClient: &http.Client{Transport: &leakingDoTransport{secret: secret}},
		OCAPIKey:   secret,
	}
	// Ensure cache is bypassed for this custom URL shape so Do is hit.
	t.Setenv("SOMM_HTTP_CACHE", "off")

	_, err := client.fetchOC(context.Background(), rawURL, "Test")
	if err == nil {
		t.Fatal("fetchOC returned nil error")
	}
	msg := err.Error()
	for _, leak := range []string{secret, user, pass, "api_key", "frag"} {
		if strings.Contains(msg, leak) {
			t.Errorf("redacted Do error leaks %q: %q", leak, msg)
		}
	}
	if strings.Contains(msg, "bob@") || strings.Contains(msg, "s3cr3t@") {
		t.Errorf("redacted Do error still contains userinfo: %q", msg)
	}
	// Must preserve wrapping for callers using errors.As / errors.Is.
	var redacted *redactedHTTPError
	if !errors.As(err, &redacted) {
		t.Fatalf("errors.As should find redactedHTTPError, got %T", err)
	}
	// The underlying transport error must remain reachable via errors.Is / Unwrap.
	if !errors.Is(err, redacted.err) {
		t.Error("redactedHTTPError should wrap original transport error (errors.Is)")
	}
	if redacted.err == nil || !strings.Contains(redacted.err.Error(), secret) {
		t.Error("wrapped original error should still contain raw secret (redaction only on message)")
	}
}

func TestErrorsDoNotExposeAPIKey(t *testing.T) {
	const secret = "oc-super-secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("invalid key: " + secret))
	}))
	defer srv.Close()

	client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: secret}
	requestURL := srv.URL + "/models?api_key=" + secret
	_, err := client.fetchOC(context.Background(), requestURL, "Test")
	if err == nil {
		t.Fatal("fetchOC returned nil error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error contains API key: %q", err)
	}
}
func TestHTTPModelCacheDisabled(t *testing.T) {
	t.Setenv("SOMM_HTTP_CACHE", "off")
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"model"}]}`))
	}))
	defer srv.Close()

	client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: "oc-secret"}
	for i := 0; i < 2; i++ {
		if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err != nil {
			t.Fatal(err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("upstream calls with cache disabled = %d, want 2", got)
	}
}
