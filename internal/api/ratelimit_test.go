package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestClassifyRateLimit(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{name: "generic slow down", body: `{"error":"slow down"}`, want: "rate_limit"},
		{name: "empty body", body: "", want: "rate_limit"},
		{name: "insufficient credits", body: `{"error":"insufficient credits"}`, want: "quota"},
		{name: "credits exhausted", body: `{"error":"credits exhausted for this account"}`, want: "quota"},
		{name: "out of credits", body: `{"error":"you are out of credits"}`, want: "quota"},
		{name: "quota exceeded", body: `{"error":"quota limit exceeded"}`, want: "quota"},
		{name: "quota exhausted", body: `{"error":"quota exhausted"}`, want: "quota"},
		{name: "credit without exhaustion", body: `{"error":"credit card on file"}`, want: "rate_limit"},
		{name: "quota word alone", body: `{"error":"quota is a feature"}`, want: "rate_limit"},
		{name: "case insensitive", body: `{"error":"INSUFFICIENT CREDITS"}`, want: "quota"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyRateLimit(tt.body); got != tt.want {
				t.Errorf("classifyRateLimit(%q) = %q, want %q", tt.body, got, tt.want)
			}
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{name: "absent", value: "", want: 0},
		{name: "whitespace only", value: "   ", want: 0},
		{name: "seconds", value: "120", want: 2 * time.Minute},
		{name: "zero seconds", value: "0", want: 0},
		{name: "http date in future", value: now.Add(90 * time.Second).Format(http.TimeFormat), want: 90 * time.Second},
		{name: "http date in past", value: now.Add(-90 * time.Second).Format(http.TimeFormat), want: 0},
		{name: "invalid value", value: "soon", want: 0},
		{name: "huge seconds clamped", value: "9999999", want: maxRetryAfter},
		{name: "http date far future clamped", value: now.Add(24 * time.Hour).Format(http.TimeFormat), want: maxRetryAfter},
		{name: "seconds exactly at cap", value: "300", want: 5 * time.Minute},
		{name: "seconds over cap by one", value: "301", want: maxRetryAfter},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseRetryAfter(tt.value, now); got != tt.want {
				t.Errorf("parseRetryAfter(%q) = %v, want %v", tt.value, got, tt.want)
			}
		})
	}
}

func TestRateLimitErrorMessage(t *testing.T) {
	err := &RateLimitError{Provider: "opencode", Kind: "rate_limit", RetryAfter: 2 * time.Minute, StatusCode: http.StatusTooManyRequests}
	want := "OpenCode API returned 429: Too Many Requests (rate_limit); retry after 2m0s"
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}

	noRetry := &RateLimitError{Provider: "unknown-provider", Kind: "quota", StatusCode: http.StatusTooManyRequests}
	wantNoRetry := "unknown-provider API returned 429: Too Many Requests (quota)"
	if got := noRetry.Error(); got != wantNoRetry {
		t.Errorf("Error() = %q, want %q", got, wantNoRetry)
	}

	var target *RateLimitError
	if !errors.As(fmt.Errorf("wrapped: %w", err), &target) {
		t.Error("errors.As should find RateLimitError through wrapping")
	}
	if target != err {
		t.Error("errors.As should return the original error")
	}
}

func TestRedactSecrets(t *testing.T) {
	got := redactSecrets("key=abc123 and empty:", "abc123", "")
	want := "key=[REDACTED] and empty:"
	if got != want {
		t.Errorf("redactSecrets() = %q, want %q", got, want)
	}
}

func TestRedactHTTPErrorStripsQueryAndSecrets(t *testing.T) {
	const secret = "oc-super-secret"
	inner := fmt.Errorf("request to %s failed: invalid key %s", "https://api.example.com/models?api_key="+secret, secret)
	err := redactHTTPError(inner, "https://api.example.com/models?api_key="+secret, secret)

	got := err.Error()
	if got != "request to https://api.example.com/models failed: invalid key [REDACTED]" {
		t.Errorf("redacted message = %q", got)
	}
	var redacted *redactedHTTPError
	if !errors.As(err, &redacted) {
		t.Fatalf("errors.As should find redactedHTTPError, got %T", err)
	}
	if !errors.Is(err, inner) && redacted.err != inner {
		t.Error("redactedHTTPError should wrap the original error")
	}
	if redactHTTPError(nil, "https://api.example.com") != nil {
		t.Error("redactHTTPError(nil) should return nil")
	}
}

func TestRedactHTTPErrorStripsUserInfo(t *testing.T) {
	const secret = "s3cr3t"
	rawURL := "https://bob:s3cr3t@host/path?api_key=" + secret
	inner := fmt.Errorf("Get %q: dial error %s", rawURL, secret)
	err := redactHTTPError(inner, rawURL, secret)

	got := err.Error()
	for _, leak := range []string{"bob", "s3cr3t", "api_key", secret} {
		if leak != "" && strings.Contains(got, leak) {
			t.Errorf("redacted message leaks %q: %q", leak, got)
		}
	}
	if !strings.Contains(got, "https://host/path") {
		t.Errorf("redacted message should contain sanitized URL https://host/path, got %q", got)
	}
	if strings.Contains(got, "bob@") || strings.Contains(got, "s3cr3t@") {
		t.Errorf("redacted message still contains userinfo: %q", got)
	}
	var redacted *redactedHTTPError
	if !errors.As(err, &redacted) {
		t.Fatalf("errors.As should find redactedHTTPError, got %T", err)
	}
	if !errors.Is(err, inner) {
		t.Error("redactedHTTPError should wrap the original error via errors.Is")
	}
}
