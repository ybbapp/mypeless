package llm

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

// ModelCooldown describes an active temporary cooldown for a model candidate.
type ModelCooldown = domain.LLMModelCooldown

const (
	// MinAPICooldown is the lower clamp bound for API-reported retry windows.
	MinAPICooldown = 5 * time.Second
	// MaxAPICooldown is the upper clamp bound for API-reported retry windows.
	MaxAPICooldown = 24 * time.Hour
	// DefaultFallbackCooldown is used when an API error omits a retry window and
	// LLMConfig.FallbackCooldownSeconds is unset.
	DefaultFallbackCooldown = time.Duration(domain.DefaultFallbackCooldownSeconds) * time.Second
)

// ProviderError wraps an upstream LLM error with structured HTTP status and
// optional API-supplied retry-after metadata.
type ProviderError struct {
	Err        error
	StatusCode int
	RetryAfter time.Duration
	FromAPI    bool
	Reason     string
}

func (e *ProviderError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func clampAPICooldown(d time.Duration) time.Duration {
	if d < MinAPICooldown {
		return MinAPICooldown
	}
	if d > MaxAPICooldown {
		return MaxAPICooldown
	}
	return d
}

func statusReason(status int) string {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limited"
	case status == http.StatusPaymentRequired:
		return "quota_exceeded"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "unauthorized"
	case status == http.StatusNotFound:
		return "model_not_found"
	case status == http.StatusRequestTimeout:
		return "timeout"
	case status >= 500 && status <= 599:
		return "server_error"
	default:
		return "upstream_error"
	}
}

var (
	// Matches compact compound durations after a retry phrase, e.g.:
	// "try again in 20s", "try again in 1m30s", "retry after 5m", "try again in 500ms".
	reBodyCompactDuration = regexp.MustCompile(`(?i)(?:try\s+again\s+in|please\s+retry\s+(?:after|in)|retry\s*[- ]?\s*(?:after|in)\s*:?|wait(?:\s+for)?)\s+((?:\d+(?:\.\d+)?(?:ms|[dhms]))+)\b`)
	// Matches word-unit durations after a retry phrase, e.g.:
	// "Please retry after 30 seconds", "try again in 2 minutes".
	reBodyWordDuration = regexp.MustCompile(`(?i)(?:try\s+again\s+in|please\s+retry\s+(?:after|in)|retry\s*[- ]?\s*(?:after|in)\s*:?|wait(?:\s+for)?)\s+(\d+(?:\.\d+)?)\s*(milliseconds?|msecs?|ms|seconds?|secs?|minutes?|mins?|hours?|hrs?|days?)\b`)
	// Matches bare numeric seconds after "retry-after:".
	reBodyRetryAfterBare = regexp.MustCompile(`(?i)retry-after\s*[:=]\s*(\d+(?:\.\d+)?)\b`)
	// Matches individual components of a flexible duration like "1d2h30m15s500ms".
	reFlexDurationPart = regexp.MustCompile(`^(\d+(?:\.\d+)?)(ms|d|h|m|s)`)
)

func parseRetryAfterFromResponse(header http.Header, bodyText string, now time.Time) (time.Duration, bool) {
	if now.IsZero() {
		now = time.Now()
	}
	if header != nil {
		if raw := strings.TrimSpace(header.Get("Retry-After")); raw != "" {
			if d, ok := parseRetryAfterHeader(raw, now); ok {
				return clampAPICooldown(d), true
			}
		}
		var best time.Duration
		found := false
		for _, name := range []string{
			"X-Ratelimit-Reset-Requests",
			"X-Ratelimit-Reset-Tokens",
			"X-Ratelimit-Reset",
		} {
			if raw := strings.TrimSpace(header.Get(name)); raw != "" {
				if d, ok := parseRateLimitResetValue(raw, now); ok && d > 0 {
					if !found || d > best {
						best = d
						found = true
					}
				}
			}
		}
		if found {
			return clampAPICooldown(best), true
		}
	}
	if d, ok := parseRetryAfterFromText(bodyText); ok {
		return clampAPICooldown(d), true
	}
	return 0, false
}

func parseRetryAfterHeader(raw string, now time.Time) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if secs, err := strconv.ParseFloat(raw, 64); err == nil {
		if secs <= 0 {
			return 0, false
		}
		return time.Duration(secs * float64(time.Second)), true
	}
	for _, parse := range []func(string) (time.Time, error){
		http.ParseTime,
		func(s string) (time.Time, error) { return time.Parse(time.RFC1123Z, s) },
		func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) },
	} {
		if target, err := parse(raw); err == nil {
			if d := target.Sub(now); d > 0 {
				return d, true
			}
			return 0, false
		}
	}
	return 0, false
}

func parseRateLimitResetValue(raw string, now time.Time) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, false
	}
	if d, ok := parseFlexibleDuration(raw); ok && d > 0 {
		return d, true
	}
	if n, err := strconv.ParseFloat(raw, 64); err == nil {
		switch {
		case n >= 1e12:
			d := time.UnixMilli(int64(n)).Sub(now)
			return d, d > 0
		case n >= 1e9:
			d := time.Unix(int64(n), 0).Sub(now)
			return d, d > 0
		case n > 0:
			return time.Duration(n * float64(time.Second)), true
		default:
			return 0, false
		}
	}
	for _, parse := range []func(string) (time.Time, error){
		func(s string) (time.Time, error) { return time.Parse(time.RFC3339, s) },
		http.ParseTime,
	} {
		if target, err := parse(raw); err == nil {
			d := target.Sub(now)
			return d, d > 0
		}
	}
	return 0, false
}

func parseFlexibleDuration(raw string) (time.Duration, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 0, false
	}
	if d, err := time.ParseDuration(s); err == nil {
		return d, d > 0
	}
	var total time.Duration
	matched := false
	for len(s) > 0 {
		m := reFlexDurationPart.FindStringSubmatch(s)
		if m == nil {
			return 0, false
		}
		val, err := strconv.ParseFloat(m[1], 64)
		if err != nil || val < 0 {
			return 0, false
		}
		var unit time.Duration
		switch m[2] {
		case "ms":
			unit = time.Millisecond
		case "s":
			unit = time.Second
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		default:
			return 0, false
		}
		total += time.Duration(val * float64(unit))
		matched = true
		s = s[len(m[0]):]
	}
	return total, matched && total > 0
}

func parseRetryAfterFromText(text string) (time.Duration, bool) {
	if strings.TrimSpace(text) == "" {
		return 0, false
	}
	if m := reBodyCompactDuration.FindStringSubmatch(text); len(m) == 2 {
		if d, ok := parseFlexibleDuration(m[1]); ok && d > 0 {
			return d, true
		}
	}
	if m := reBodyWordDuration.FindStringSubmatch(text); len(m) == 3 {
		val, err := strconv.ParseFloat(m[1], 64)
		if err == nil && val > 0 {
			unit := strings.ToLower(m[2])
			var mult time.Duration
			switch {
			case strings.HasPrefix(unit, "ms") || strings.HasPrefix(unit, "msec") || strings.HasPrefix(unit, "milli"):
				mult = time.Millisecond
			case strings.HasPrefix(unit, "sec"):
				mult = time.Second
			case strings.HasPrefix(unit, "min"):
				mult = time.Minute
			case strings.HasPrefix(unit, "hr") || strings.HasPrefix(unit, "hour"):
				mult = time.Hour
			case strings.HasPrefix(unit, "day"):
				mult = 24 * time.Hour
			}
			if mult > 0 {
				return time.Duration(val * float64(mult)), true
			}
		}
	}
	if m := reBodyRetryAfterBare.FindStringSubmatch(text); len(m) == 2 {
		if secs, err := strconv.ParseFloat(m[1], 64); err == nil && secs > 0 {
			return time.Duration(secs * float64(time.Second)), true
		}
	}
	return 0, false
}

// ClassifyFailure decides whether an error from an LLM candidate should mark
// that candidate temporarily unavailable and fail over to the next priority.
// User-initiated context cancellations never trigger a cooldown.
func ClassifyFailure(ctx context.Context, err error, defaultCooldown time.Duration) (shouldCooldown bool, duration time.Duration, fromAPI bool, reason string) {
	if err == nil {
		return false, 0, false, ""
	}
	if defaultCooldown <= 0 {
		defaultCooldown = DefaultFallbackCooldown
	}
	// Never cool down a model when the user/caller explicitly canceled the request.
	if !errors.Is(err, context.DeadlineExceeded) &&
		(errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))) {
		return false, 0, false, ""
	}
	if errors.Is(err, ErrCodexLivePolishSkipped) {
		return false, 0, false, ""
	}

	var pe *ProviderError
	if errors.As(err, &pe) && pe != nil {
		trigger := pe.StatusCode == http.StatusTooManyRequests ||
			pe.StatusCode == http.StatusPaymentRequired ||
			pe.StatusCode == http.StatusUnauthorized ||
			pe.StatusCode == http.StatusForbidden ||
			pe.StatusCode == http.StatusNotFound ||
			pe.StatusCode == http.StatusRequestTimeout ||
			(pe.StatusCode >= 500 && pe.StatusCode <= 599) ||
			pe.FromAPI ||
			errors.Is(err, ErrQuotaExceeded) ||
			errors.Is(err, ErrUnauthorized) ||
			errors.Is(err, ErrUpstream)
		if !trigger {
			return false, 0, false, ""
		}
		r := pe.Reason
		if r == "" {
			r = statusReason(pe.StatusCode)
		}
		if pe.FromAPI && pe.RetryAfter > 0 {
			return true, clampAPICooldown(pe.RetryAfter), true, r
		}
		return true, defaultCooldown, false, r
	}

	switch {
	case errors.Is(err, codexrpc.ErrCodexUnavailable) || errors.Is(err, codexrpc.ErrCodexIsolationFailed):
		return true, defaultCooldown, false, "codex_unavailable"
	case errors.Is(err, ErrQuotaExceeded):
		return true, defaultCooldown, false, "quota_exceeded"
	case errors.Is(err, ErrUnauthorized):
		return true, defaultCooldown, false, "unauthorized"
	case errors.Is(err, context.DeadlineExceeded):
		return true, defaultCooldown, false, "timeout"
	case isNetworkError(err):
		return true, defaultCooldown, false, "network_error"
	case errors.Is(err, ErrUpstream):
		return true, defaultCooldown, false, "upstream_error"
	case errors.Is(err, domain.ErrInvalidConfig):
		// Caller-supplied request validation errors won't be fixed by switching models.
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "target language is required") || strings.Contains(msg, "at least one message is required") {
			return false, 0, false, ""
		}
		return true, defaultCooldown, false, "invalid_config"
	default:
		return false, 0, false, ""
	}
}

func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

type cooldownEntry struct {
	key      string
	provider string
	baseURL  string
	model    string
	until    time.Time
	fromAPI  bool
	reason   string
}

// CooldownTracker maintains thread-safe temporary unavailability windows for
// LLM candidates keyed by domain.LLMConfig.CanonicalKey().
type CooldownTracker struct {
	mu      sync.RWMutex
	now     func() time.Time
	entries map[string]cooldownEntry
}

// NewCooldownTracker creates a CooldownTracker using the provided clock (or time.Now).
func NewCooldownTracker(clock func() time.Time) *CooldownTracker {
	if clock == nil {
		clock = time.Now
	}
	return &CooldownTracker{
		now:     clock,
		entries: make(map[string]cooldownEntry),
	}
}

func (t *CooldownTracker) clock() time.Time {
	if t == nil || t.now == nil {
		return time.Now()
	}
	return t.now()
}

// IsCoolingDown reports whether key is currently within an active cooldown window.
func (t *CooldownTracker) IsCoolingDown(key string) (ModelCooldown, bool) {
	if t == nil || key == "" {
		return ModelCooldown{}, false
	}
	now := t.clock()
	t.mu.RLock()
	entry, ok := t.entries[key]
	t.mu.RUnlock()
	if !ok {
		return ModelCooldown{}, false
	}
	if !now.Before(entry.until) {
		t.mu.Lock()
		if cur, exists := t.entries[key]; exists && !now.Before(cur.until) {
			delete(t.entries, key)
		}
		t.mu.Unlock()
		return ModelCooldown{}, false
	}
	return ModelCooldown{
		Key:       entry.key,
		Provider:  entry.provider,
		BaseURL:   entry.baseURL,
		Model:     entry.model,
		Until:     entry.until,
		Remaining: entry.until.Sub(now),
		FromAPI:   entry.fromAPI,
		Reason:    entry.reason,
	}, true
}

// Mark records a cooldown window for cfg starting from the current clock time.
func (t *CooldownTracker) Mark(cfg domain.LLMConfig, duration time.Duration, fromAPI bool, reason string) ModelCooldown {
	if t == nil || duration <= 0 {
		return ModelCooldown{}
	}
	now := t.clock()
	key := cfg.CanonicalKey()
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = strings.TrimSpace(cfg.CachedModel)
	}
	baseURL := ""
	if !cfg.IsCodex() {
		baseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	}
	entry := cooldownEntry{
		key:      key,
		provider: strings.TrimSpace(cfg.Provider),
		baseURL:  baseURL,
		model:    model,
		until:    now.Add(duration),
		fromAPI:  fromAPI,
		reason:   reason,
	}
	t.mu.Lock()
	if t.entries == nil {
		t.entries = make(map[string]cooldownEntry)
	}
	t.entries[key] = entry
	t.mu.Unlock()
	return ModelCooldown{
		Key:       entry.key,
		Provider:  entry.provider,
		BaseURL:   entry.baseURL,
		Model:     entry.model,
		Until:     entry.until,
		Remaining: duration,
		FromAPI:   entry.fromAPI,
		Reason:    entry.reason,
	}
}

// Clear removes an active cooldown entry for key.
func (t *CooldownTracker) Clear(key string) {
	if t == nil || key == "" {
		return
	}
	t.mu.Lock()
	delete(t.entries, key)
	t.mu.Unlock()
}

// ClearAll removes all active cooldown entries.
func (t *CooldownTracker) ClearAll() {
	if t == nil {
		return
	}
	t.mu.Lock()
	clear(t.entries)
	t.mu.Unlock()
}

// Active returns a sorted snapshot of all currently active model cooldowns.
func (t *CooldownTracker) Active() []ModelCooldown {
	if t == nil {
		return nil
	}
	now := t.clock()
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]ModelCooldown, 0, len(t.entries))
	for k, entry := range t.entries {
		if !now.Before(entry.until) {
			delete(t.entries, k)
			continue
		}
		out = append(out, ModelCooldown{
			Key:       entry.key,
			Provider:  entry.provider,
			BaseURL:   entry.baseURL,
			Model:     entry.model,
			Until:     entry.until,
			Remaining: entry.until.Sub(now),
			FromAPI:   entry.fromAPI,
			Reason:    entry.reason,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Until.Equal(out[j].Until) {
			return out[i].Until.Before(out[j].Until)
		}
		return out[i].Key < out[j].Key
	})
	return out
}
