package api

import (
	"context"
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
