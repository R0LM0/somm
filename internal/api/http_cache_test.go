package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPModelCacheSuccessTTL(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"model"}]}`))
	}))
	defer srv.Close()

	client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: "oc-secret", httpNow: clock}
	if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls within TTL = %d, want 1", got)
	}
	nowMu.Lock()
	now = now.Add(httpCacheSuccessTTL)
	nowMu.Unlock()
	if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("upstream calls after TTL = %d, want 2", got)
	}
}

func TestHTTPModelCacheFailureTTL(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("bad request"))
	}))
	defer srv.Close()

	client := &Client{HTTPClient: http.DefaultClient, OCAPIKey: "oc-secret", httpNow: clock}
	for i := 0; i < 2; i++ {
		if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err == nil {
			t.Fatal("fetchOC returned nil error")
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("upstream calls within failure TTL = %d, want 1", got)
	}
	nowMu.Lock()
	now = now.Add(httpCacheFailureTTL)
	nowMu.Unlock()
	if _, err := client.fetchOC(context.Background(), srv.URL+"/models", "Test"); err == nil {
		t.Fatal("fetchOC returned nil error")
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Errorf("upstream calls after failure TTL = %d, want 2", got)
	}
}

func TestHTTPModelCacheSingleFlight(t *testing.T) {
	var calls int32
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"model"}]}`))
	}))
	defer srv.Close()

	client := newClientWithServer(srv, "oc-secret", "")
	const n = 8
	results := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := client.ListModels(context.Background(), "go", false)
			results <- err
		}()
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("upstream was not called")
	}
	close(release)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Errorf("fetch error = %v", err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("upstream calls = %d, want 1", got)
	}
}


func TestCacheKeysDoNotExposeAPIKey(t *testing.T) {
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
	for key := range client.modelCache().entries {
		if strings.Contains(key, secret) {
			t.Fatalf("cache key contains API key: %q", key)
		}
	}
}

func TestHTTPModelCacheDoesNotCacheContextErrors(t *testing.T) {
	cache := newHTTPModelCache(time.Now)
	key, _ := httpCacheKey("https://example.com/models")

	var calls int32
	fetchCanceled := func() (any, error) {
		atomic.AddInt32(&calls, 1)
		return nil, context.Canceled
	}
	_, err := cache.get(context.Background(), key, fetchCanceled)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first fetch err = %v, want context.Canceled", err)
	}
	if len(cache.entries) != 0 {
		t.Fatalf("cache should not store context.Canceled, entries=%v", cache.entries)
	}
	// Second call must re-invoke fetch, not serve cached error.
	atomic.StoreInt32(&calls, 0)
	fetchOK := func() (any, error) {
		atomic.AddInt32(&calls, 1)
		return []OCModel{{ID: "ok"}}, nil
	}
	val, err := cache.get(context.Background(), key, fetchOK)
	if err != nil {
		t.Fatalf("second fetch err = %v, want nil", err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("second fetch calls = %d, want 1 (no cache hit on canceled error)", atomic.LoadInt32(&calls))
	}
	if val == nil {
		t.Fatal("second fetch returned nil value")
	}

	// DeadlineExceeded must also not be cached.
	cache2 := newHTTPModelCache(time.Now)
	_, err = cache2.get(context.Background(), key, func() (any, error) { return nil, context.DeadlineExceeded })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("DeadlineExceeded err = %v, want context.DeadlineExceeded", err)
	}
	if len(cache2.entries) != 0 {
		t.Fatalf("cache should not store DeadlineExceeded, entries=%v", cache2.entries)
	}

	// RateLimitError must also not be cached (transient 429).
	cache3 := newHTTPModelCache(time.Now)
	rateErr := &RateLimitError{Provider: "opencode", Kind: "rate_limit", StatusCode: 429}
	_, err = cache3.get(context.Background(), key, func() (any, error) { return nil, rateErr })
	var rateTarget *RateLimitError
	if !errors.As(err, &rateTarget) {
		t.Fatalf("rate limit err = %v, want RateLimitError", err)
	}
	if len(cache3.entries) != 0 {
		t.Fatalf("cache should not store RateLimitError, entries=%v", cache3.entries)
	}
}

func TestHTTPModelCacheSingleFlightContextCancelDoesNotCancelLeader(t *testing.T) {
	cache := newHTTPModelCache(time.Now)
	key, _ := httpCacheKey("https://example.com/models")

	release := make(chan struct{})
	leaderDone := make(chan struct{})
	fetch := func() (any, error) {
		<-release
		close(leaderDone)
		return []OCModel{{ID: "leader"}}, nil
	}

	// Start leader goroutine.
	leaderRes := make(chan any, 1)
	leaderErr := make(chan error, 1)
	go func() {
		v, err := cache.get(context.Background(), key, fetch)
		leaderRes <- v
		leaderErr <- err
	}()

	// Give leader time to register inFlight.
	time.Sleep(50 * time.Millisecond)

	// Waiter with canceled context should return quickly without canceling leader.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := cache.get(ctx, key, func() (any, error) { t.Fatal("waiter fetch should not be called"); return nil, nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter err = %v, want context.Canceled", err)
	}
	// Leader must still be in-flight.
	select {
	case <-leaderDone:
		t.Fatal("leader finished prematurely; waiter cancel should not cancel leader")
	default:
	}

	close(release)
	select {
	case <-leaderDone:
	case <-time.After(time.Second):
		t.Fatal("leader did not finish after release")
	}
	if err := <-leaderErr; err != nil {
		t.Fatalf("leader err = %v, want nil", err)
	}
	if v := <-leaderRes; v == nil {
		t.Fatal("leader value is nil")
	}

	// Subsequent fetch after leader completes should be cache hit.
	val, err := cache.get(context.Background(), key, func() (any, error) { t.Fatal("should be cache hit"); return nil, nil })
	if err != nil || val == nil {
		t.Fatalf("cache hit after leader val=%v err=%v", val, err)
	}
}
