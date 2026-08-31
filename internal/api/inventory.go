package api

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
)

// Subscription is one credential configured in the local opencode CLI.
// ProviderID is the stable, lowercase identifier used by SOMM_OC_TIER.
type Subscription struct {
	ProviderID  string
	DisplayName string
	AuthKind    string
}

// SubscriptionInventory reports the credentials configured on this host.
// Inventory failures are non-fatal to callers, which can retain the legacy
// go/zen/both behavior when no entries are available.
type SubscriptionInventory interface {
	List(ctx context.Context) ([]Subscription, error)
}

var providerCredentialLine = regexp.MustCompile(`(?i)^\s*(.+?)\s+\((oauth|api)\)\s*$`)

// parseProvidersOutput parses one credential per line from
// `opencode providers list`. Footer and malformed lines are ignored
// individually so a future CLI addition cannot discard valid credentials.
func parseProvidersOutput(raw []byte) ([]Subscription, error) {
	lines := strings.Split(string(raw), "\n")
	subscriptions := make([]Subscription, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		match := providerCredentialLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}

		name := strings.TrimSpace(match[1])
		if name == "" {
			continue
		}
		subscriptions = append(subscriptions, Subscription{
			ProviderID:  providerIDFromDisplayName(name),
			DisplayName: name,
			AuthKind:    strings.ToLower(match[2]),
		})
	}
	return subscriptions, nil
}

// providerIDFromDisplayName turns a CLI display name into the stable
// identifier used by OpenCode model references and SOMM_OC_TIER.
func providerIDFromDisplayName(name string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if pendingDash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			pendingDash = false
			continue
		}
		if b.Len() > 0 {
			pendingDash = true
		}
	}
	return b.String()
}

const (
	inventoryTimeout     = 5 * time.Second
	inventorySuccessTTL  = 5 * time.Minute
	inventoryFailureTTL  = 60 * time.Second
	inventoryMaxStdout   = 1 << 20
	inventoryDisabledEnv = "SOMM_INVENTORY"
)

type inventoryCall struct {
	done          chan struct{}
	subscriptions []Subscription
	err           error
}

// execInventoryReader is the default SubscriptionInventory implementation.
// It uses an in-process TTL cache and single-flight invocation, matching the
// provider/model discovery reader's subprocess boundary.
type execInventoryReader struct {
	runner  func(context.Context) ([]byte, error)
	timeout time.Duration

	mu        sync.Mutex
	cachedAt  time.Time
	cached    []Subscription
	cachedErr error
	inFlight  *inventoryCall
}

func newExecInventoryReader() *execInventoryReader {
	return &execInventoryReader{
		runner:  runOpencodeProviders,
		timeout: inventoryTimeout,
	}
}

func (r *execInventoryReader) List(ctx context.Context) ([]Subscription, error) {
	if os.Getenv(inventoryDisabledEnv) == "off" {
		return nil, nil
	}

	r.mu.Lock()
	if !r.cachedAt.IsZero() {
		ttl := inventorySuccessTTL
		if r.cachedErr != nil {
			ttl = inventoryFailureTTL
		}
		if time.Since(r.cachedAt) < ttl {
			subscriptions, err := r.cached, r.cachedErr
			r.mu.Unlock()
			return subscriptions, err
		}
	}
	if call := r.inFlight; call != nil {
		r.mu.Unlock()
		<-call.done
		return call.subscriptions, call.err
	}

	call := &inventoryCall{done: make(chan struct{})}
	r.inFlight = call
	r.mu.Unlock()

	subscriptions, err := r.invoke(ctx)

	r.mu.Lock()
	r.cached, r.cachedErr, r.cachedAt = subscriptions, err, time.Now()
	r.inFlight = nil
	r.mu.Unlock()

	call.subscriptions, call.err = subscriptions, err
	close(call.done)
	return subscriptions, err
}

func (r *execInventoryReader) invoke(ctx context.Context) ([]Subscription, error) {
	timeout := r.timeout
	if timeout <= 0 {
		timeout = inventoryTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	raw, err := r.runner(runCtx)
	if err != nil {
		return r.warnFailure(err)
	}
	if len(raw) > inventoryMaxStdout {
		err := fmt.Errorf("opencode providers list: stdout exceeded %d byte limit, treating as malformed", inventoryMaxStdout)
		return r.warnFailure(err)
	}

	subscriptions, err := parseProvidersOutput(raw)
	if err != nil {
		return r.warnFailure(err)
	}
	if len(subscriptions) == 0 {
		err := fmt.Errorf("opencode providers list returned no credentials")
		return r.warnFailure(err)
	}
	return subscriptions, nil
}

func (r *execInventoryReader) warnFailure(err error) ([]Subscription, error) {
	slog.Warn("opencode subscription inventory failed, continuing with legacy tier behavior", "error", err)
	return nil, err
}

// runOpencodeProviders resolves opencode only through PATH and invokes a
// fixed argument vector; no shell or user-provided executable path is used.
func runOpencodeProviders(ctx context.Context) ([]byte, error) {
	path, err := exec.LookPath("opencode")
	if err != nil {
		return nil, fmt.Errorf("opencode binary not found on PATH: %w", err)
	}

	cmd := exec.CommandContext(ctx, path, "providers", "list")
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("opencode providers list: creating stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("opencode providers list: starting process: %w", err)
	}
	stdout, readErr := io.ReadAll(io.LimitReader(stdoutPipe, inventoryMaxStdout+1))
	waitErr := cmd.Wait()
	if waitErr != nil {
		return nil, fmt.Errorf("opencode providers list: process exited with error: %w (stderr: %s)", waitErr, truncateStderr(stderrBuf.Bytes(), discoverMaxStderr))
	}
	if readErr != nil {
		return nil, fmt.Errorf("opencode providers list: reading stdout: %w", readErr)
	}
	return stdout, nil
}

var defaultInventoryReader SubscriptionInventory = newExecInventoryReader()

type noopInventoryReader struct{}

func (noopInventoryReader) List(context.Context) ([]Subscription, error) {
	return nil, nil
}

func (c *Client) inventoryReader() SubscriptionInventory {
	if c.InventoryReader != nil {
		return c.InventoryReader
	}
	if testing.Testing() {
		return noopInventoryReader{}
	}
	return defaultInventoryReader
}

// ListSubscriptions returns the configured subscription inventory. A caller
// receiving an error or an empty result should retain the legacy scalar path.
func (c *Client) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	return c.inventoryReader().List(ctx)
}
