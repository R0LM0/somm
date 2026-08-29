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
		if seconds > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	if delay := when.Sub(now); delay > 0 {
		if delay > maxRetryAfter {
			return maxRetryAfter
		}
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
		safe.User = nil
		safe.RawQuery = ""
		safe.ForceQuery = false
		safe.Fragment = ""
		safeStr := safe.String()
		// Replace the most common exact forms first.
		message = strings.ReplaceAll(message, parsed.String(), safeStr)
		message = strings.ReplaceAll(message, parsed.Redacted(), safeStr)
		message = strings.ReplaceAll(message, rawURL, safeStr)
		// Transport/url.Error may render the password as *** or xxxxx; handle those variants too.
		if parsed.User != nil {
			if user := parsed.User.Username(); user != "" {
				if pwd, hasPwd := parsed.User.Password(); hasPwd {
					starURL := *parsed
					starURL.User = url.UserPassword(user, "***")
					message = strings.ReplaceAll(message, starURL.String(), safeStr)
					// Go's url.URL.Redacted uses xxxxx which is already covered via Redacted(),
					// but also handle any leftover user:***@ patterns that weren't matched exactly.
					message = strings.ReplaceAll(message, user+":***@", "")
					message = strings.ReplaceAll(message, user+":xxxxx@", "")
					message = strings.ReplaceAll(message, pwd, "[REDACTED]")
				}
				message = strings.ReplaceAll(message, user, "[REDACTED]")
			}
		}
		// Ensure no query/fragment remnants from URL that escaped exact replacement (e.g. encoded forms).
		// After the URL replacements above the safe URL contains no query/fragment/userinfo, so any
		// remaining "?..." or "#..." attached to the host is a leak of the original URL's query.
		// We strip them defensively: the safe URL is exactly safeStr, so we don't need the original.
		if parsed.RawQuery != "" {
			message = strings.ReplaceAll(message, "?"+parsed.RawQuery, "")
			message = strings.ReplaceAll(message, parsed.RawQuery, "[REDACTED]")
		}
		if parsed.Fragment != "" {
			message = strings.ReplaceAll(message, "#"+parsed.Fragment, "")
		}
	}
	return &redactedHTTPError{err: err, message: redactSecrets(message, secrets...)}
}
