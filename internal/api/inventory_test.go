package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func readInventoryFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading fixture %q: %v", name, err)
	}
	return raw
}

func TestParseProvidersOutput(t *testing.T) {
	got, err := parseProvidersOutput(readInventoryFixture(t, "gentle_ai_mock_providers.txt"))
	if err != nil {
		t.Fatalf("parseProvidersOutput() error = %v, want nil", err)
	}

	want := []Subscription{
		{ProviderID: "openai", DisplayName: "OpenAI", AuthKind: "oauth"},
		{ProviderID: "kimi-for-coding", DisplayName: "Kimi For Coding", AuthKind: "api"},
		{ProviderID: "opencode-go", DisplayName: "OpenCode Go", AuthKind: "api"},
		{ProviderID: "github-copilot", DisplayName: "GitHub Copilot", AuthKind: "oauth"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseProvidersOutput() = %#v, want %#v", got, want)
	}
}

func TestParseProvidersOutput_MalformedLineDropped(t *testing.T) {
	raw := []byte("OpenAI (oauth)\nnot a credential\nKimi For Coding (api)\n2 credentials\n")

	got, err := parseProvidersOutput(raw)
	if err != nil {
		t.Fatalf("parseProvidersOutput() error = %v, want nil", err)
	}
	if len(got) != 2 || got[0].ProviderID != "openai" || got[1].ProviderID != "kimi-for-coding" {
		t.Fatalf("parseProvidersOutput() = %#v, want the two valid credentials", got)
	}
}

func TestExecInventoryReader_Caching(t *testing.T) {
	var calls atomic.Int32
	r := newExecInventoryReader()
	r.runner = func(context.Context) ([]byte, error) {
		calls.Add(1)
		return readInventoryFixture(t, "gentle_ai_mock_providers.txt"), nil
	}

	first, err := r.List(context.Background())
	if err != nil {
		t.Fatalf("first List() error = %v, want nil", err)
	}
	second, err := r.List(context.Background())
	if err != nil {
		t.Fatalf("second List() error = %v, want nil", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want 1 within the freshness window", calls.Load())
	}
	if !reflect.DeepEqual(first, second) || len(second) != 4 {
		t.Fatalf("cached result = %#v, want the same four-entry inventory", second)
	}
}

func TestExecInventoryReader_ConcurrentSingleFlight(t *testing.T) {
	fixture := readInventoryFixture(t, "gentle_ai_mock_providers.txt")
	var calls atomic.Int32
	release := make(chan struct{})
	r := newExecInventoryReader()
	r.runner = func(context.Context) ([]byte, error) {
		calls.Add(1)
		<-release
		return fixture, nil
	}

	const n = 20
	results := make([][]Subscription, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = r.List(context.Background())
		}(i)
	}

	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("runner calls = %d, want exactly 1 for concurrent callers", calls.Load())
	}
	for i := range results {
		if errs[i] != nil || len(results[i]) != 4 {
			t.Fatalf("caller %d got subscriptions=%#v err=%v, want four cached entries", i, results[i], errs[i])
		}
	}
}

func TestExecInventoryReader_UnavailableReturnsFallbackSignal(t *testing.T) {
	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previousLogger)

	r := newExecInventoryReader()
	r.runner = func(context.Context) ([]byte, error) {
		return nil, errors.New("opencode unavailable")
	}

	got, err := r.List(context.Background())
	if err == nil {
		t.Fatal("List() error = nil, want non-nil so the caller can use legacy scalar behavior")
	}
	if got != nil {
		t.Fatalf("List() = %#v, want nil on unavailable inventory", got)
	}
	if _, err := r.List(context.Background()); err == nil {
		t.Fatal("cached List() error = nil, want the failure signal within the failure TTL")
	}
	if count := strings.Count(logs.String(), "opencode subscription inventory failed"); count != 1 {
		t.Fatalf("warning count = %d, want exactly one cached warning", count)
	}
}

func TestExecInventoryReader_ZeroCredentialsReturnsFallbackSignal(t *testing.T) {
	r := newExecInventoryReader()
	r.runner = func(context.Context) ([]byte, error) {
		return []byte("0 credentials\n"), nil
	}

	got, err := r.List(context.Background())
	if err == nil {
		t.Fatal("List() error = nil, want non-nil for zero credentials")
	}
	if got != nil {
		t.Fatalf("List() = %#v, want nil for zero credentials", got)
	}
}
