package api

import (
	"errors"
	"net/url"
	"sync"
	"time"
)

const (
	httpCacheSuccessTTL  = 5 * time.Minute
	httpCacheFailureTTL  = 60 * time.Second
	httpCacheDisabledEnv = "SOMM_HTTP_CACHE"
)

type httpCacheEntry struct {
	observedAt time.Time
	value      any
	err        error
}

type httpCacheCall struct {
	done  chan struct{}
	value any
	err   error
}

// httpModelCache caches the decoded response (or final fetch error) for each
// endpoint. It is owned by a Client so credentials from different clients can
// never share a cached authentication result, while the key itself contains no
// credential material.
type httpModelCache struct {
	mu       sync.Mutex
	entries  map[string]httpCacheEntry
	inFlight map[string]*httpCacheCall
	now      func() time.Time
}

func newHTTPModelCache(now func() time.Time) *httpModelCache {
	if now == nil {
		now = time.Now
	}
	return &httpModelCache{
		entries:  make(map[string]httpCacheEntry),
		inFlight: make(map[string]*httpCacheCall),
		now:      now,
	}
}

func (c *Client) modelCache() *httpModelCache {
	c.httpCacheMu.Lock()
	defer c.httpCacheMu.Unlock()
	if c.httpCache == nil {
		c.httpCache = newHTTPModelCache(c.httpNow)
	}
	return c.httpCache
}

func (c *Client) httpNowValue() time.Time {
	if c.httpNow != nil {
		return c.httpNow()
	}
	return time.Now()
}

func (c *httpModelCache) get(key string, fetch func() (any, error)) (any, error) {
	now := c.now()

	c.mu.Lock()
	if entry, ok := c.entries[key]; ok {
		ttl := httpCacheSuccessTTL
		if entry.err != nil {
			ttl = httpCacheFailureTTL
		}
		if now.Sub(entry.observedAt) < ttl {
			c.mu.Unlock()
			return entry.value, entry.err
		}
		delete(c.entries, key)
	}
	if call := c.inFlight[key]; call != nil {
		c.mu.Unlock()
		<-call.done
		return call.value, call.err
	}

	call := &httpCacheCall{done: make(chan struct{})}
	c.inFlight[key] = call
	c.mu.Unlock()

	value, err := fetch()

	c.mu.Lock()
	c.entries[key] = httpCacheEntry{observedAt: c.now(), value: value, err: err}
	delete(c.inFlight, key)
	call.value, call.err = value, err
	c.mu.Unlock()
	close(call.done)
	return value, err
}

func fetchHTTPModels[T any](cache *httpModelCache, key string, fetch func() ([]T, error)) ([]T, error) {
	value, err := cache.get(key, func() (any, error) {
		return fetch()
	})
	if err != nil {
		return nil, err
	}
	models, ok := value.([]T)
	if !ok {
		return nil, errors.New("cached HTTP model response has an unexpected type")
	}
	return models, nil
}

// httpCacheKey deliberately ignores query strings and userinfo. The model
// endpoints are identified by their base URL and path, never by credentials.
func httpCacheKey(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return u.Scheme + "://" + u.Host + path, true
}
