package api

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RateLimitError describes a provider response that asks the caller to slow
// down or indicates that the provider's quota has been exhausted.
type RateLimitError struct {
	Provider   string
	Kind       string
	RetryAfter time.Duration
	StatusCode int
}

func (e *RateLimitError) Error() string {
	provider := e.Provider
	if provider == "opencode" {
		provider = "OpenCode"
	} else if provider == "openrouter" {
		provider = "OpenRouter"
	}
	message := fmt.Sprintf("%s API returned %d: %s (%s)", provider, e.StatusCode, http.StatusText(e.StatusCode), e.Kind)
	if e.RetryAfter > 0 {
		message += fmt.Sprintf("; retry after %s", e.RetryAfter)
	}
	return message
}

type redactedHTTPError struct {
	err     error
	message string
}

func (e *redactedHTTPError) Error() string { return e.message }
func (e *redactedHTTPError) Unwrap() error { return e.err }

func classifyRateLimit(body string) string {
	lower := strings.ToLower(body)
	creditExhausted := strings.Contains(lower, "credit") &&
		(strings.Contains(lower, "insufficient") || strings.Contains(lower, "exhaust") || strings.Contains(lower, "deplet") || strings.Contains(lower, "out of"))
	quotaExhausted := strings.Contains(lower, "quota") &&
		(strings.Contains(lower, "limit") || strings.Contains(lower, "exceed") || strings.Contains(lower, "exhaust") || strings.Contains(lower, "insufficient"))
	if creditExhausted || quotaExhausted {
		return "quota"
	}
	return "rate_limit"
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	if delay := when.Sub(now); delay > 0 {
		return delay
	}
	return 0
}

func redactSecrets(value string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[REDACTED]")
		}
	}
	return value
}

func redactHTTPError(err error, rawURL string, secrets ...string) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	if parsed, parseErr := url.Parse(rawURL); parseErr == nil {
		safe := *parsed
		safe.RawQuery = ""
		safe.ForceQuery = false
		safe.Fragment = ""
		message = strings.ReplaceAll(message, parsed.String(), safe.String())
		message = strings.ReplaceAll(message, rawURL, safe.String())
	}
	return &redactedHTTPError{err: err, message: redactSecrets(message, secrets...)}
}
