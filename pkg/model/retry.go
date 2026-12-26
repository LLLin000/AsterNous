package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const defaultMaxRetryAfter = 60 * time.Second

// RetryCallback is invoked right before a retry backoff sleep or failover switch.
type RetryCallback func(attempt, maxAttempts int, wait time.Duration, reason string)

type retryObserverKey struct{}

// WithRetryObserver attaches a request-scoped RetryCallback to ctx so retrying
// and failover models can surface retry telemetry onto the active turn EventBus.
func WithRetryObserver(ctx context.Context, fn RetryCallback) context.Context {
	if ctx == nil || fn == nil {
		return ctx
	}
	return context.WithValue(ctx, retryObserverKey{}, fn)
}

func retryObserverFromContext(ctx context.Context) RetryCallback {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(retryObserverKey{}).(RetryCallback)
	return fn
}

type RetryConfig struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	// MaxRetryAfter caps server-supplied Retry-After / x-ratelimit-reset* delays
	// (defaults to 60s when <= 0).
	MaxRetryAfter time.Duration
	// JitterRand optionally returns a float in [0, 1) to scale exponential backoff
	// into the 75–100% range (defaults to math/rand/v2.Float64).
	JitterRand func() float64
	// OnRetry is optionally invoked before waiting on backoff or failing over.
	OnRetry func(attempt, maxAttempts int, wait time.Duration, reason string)
}

func (c RetryConfig) withDefaults() RetryConfig {
	if !(c.MaxAttempts > 0) {
		c.MaxAttempts = 3
	}
	if !(c.InitialBackoff > 0) {
		c.InitialBackoff = 200 * time.Millisecond
	}
	if !(c.MaxBackoff > 0) {
		c.MaxBackoff = 5 * time.Second
	}
	if c.InitialBackoff > c.MaxBackoff {
		c.InitialBackoff = c.MaxBackoff
	}
	if !(c.MaxRetryAfter > 0) {
		c.MaxRetryAfter = defaultMaxRetryAfter
	}
	return c
}

// ParseRetryAfterHeader parses standard provider rate-limit wait headers in
// priority order: retry-after-ms, Retry-After (seconds or HTTP-date), and
// x-ratelimit-reset* / anthropic-ratelimit-*-reset (Go duration, RFC3339,
// epoch seconds, or plain seconds). Negative durations clamp to 0; parsed
// durations are capped at defaultMaxRetryAfter (60s).
func ParseRetryAfterHeader(h http.Header, now time.Time) time.Duration {
	if h == nil {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	clamp := func(d time.Duration) time.Duration {
		if d <= 0 {
			return 0
		}
		if d > defaultMaxRetryAfter {
			return defaultMaxRetryAfter
		}
		return d
	}

	// 1. retry-after-ms (Anthropic / OpenAI high-resolution backoff header)
	if v := strings.TrimSpace(h.Get("retry-after-ms")); v != "" {
		if ms, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(ms) && !math.IsInf(ms, 0) {
			return clamp(time.Duration(ms * float64(time.Millisecond)))
		}
	}

	// 2. Standard Retry-After (integer/float seconds or HTTP-date)
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
			return clamp(time.Duration(secs * float64(time.Second)))
		}
		if t, err := http.ParseTime(v); err == nil {
			return clamp(t.Sub(now))
		}
	}

	// 3. x-ratelimit-reset* / anthropic-ratelimit-*-reset headers
	resetHeaders := []string{
		"x-ratelimit-reset-requests",
		"x-ratelimit-reset-tokens",
		"x-ratelimit-reset",
		"anthropic-ratelimit-tokens-reset",
		"anthropic-ratelimit-requests-reset",
	}
	var best time.Duration
	for _, key := range resetHeaders {
		v := strings.TrimSpace(h.Get(key))
		if v == "" {
			continue
		}
		if d, ok := parseRateLimitResetValue(v, now); ok && d > best {
			best = d
		}
	}
	return clamp(best)
}

func parseRateLimitResetValue(v string, now time.Time) (time.Duration, bool) {
	// Go duration strings like "250ms", "1.5s", "1m30s"
	if d, err := time.ParseDuration(v); err == nil {
		return d, true
	}
	// RFC3339 / RFC3339Nano timestamps
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.Sub(now), true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Sub(now), true
	}
	// Numeric: either Unix epoch seconds (> 1e9) or relative seconds
	if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		if f >= 1_000_000_000 {
			sec := int64(f)
			nsec := int64((f - float64(sec)) * float64(time.Second))
			return time.Unix(sec, nsec).Sub(now), true
		}
		return time.Duration(f * float64(time.Second)), true
	}
	return 0, false
}

// IsContextOverflowError reports whether err represents a provider context-length
// or payload-size overflow (typically HTTP 400 or 413) that can be recovered by
// stripping the failed turn and running forced compaction.
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	body := ""
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == 413 {
			return true
		}
		if apiErr.StatusCode != 400 && apiErr.StatusCode != 422 {
			return false
		}
		body = strings.ToLower(apiErr.Body)
	} else {
		body = strings.ToLower(err.Error())
	}
	needles := []string{
		"context_length_exceeded",
		"maximum context length",
		"context window",
		"prompt is too long",
		"input is too long",
		"too many tokens",
		"token limit",
		"exceeds the model's maximum",
		"exceed_context_size",
		"reduce the length of the messages",
		"request too large",
		"payload too large",
		"context length",
	}
	for _, n := range needles {
		if strings.Contains(body, n) {
			return true
		}
	}
	return false
}

func retryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable()
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}

func backoffFor(cfg RetryConfig, attempt int, err error) time.Duration {
	cfg = cfg.withDefaults()
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		d := apiErr.RetryAfter
		if cfg.MaxRetryAfter > 0 && d > cfg.MaxRetryAfter {
			d = cfg.MaxRetryAfter
		}
		return d
	}
	d := cfg.InitialBackoff
	for range attempt - 1 {
		d *= 2
		if d >= cfg.MaxBackoff {
			d = cfg.MaxBackoff
			break
		}
	}
	if d > cfg.MaxBackoff {
		d = cfg.MaxBackoff
	}
	// Apply 75–100% random jitter (Anthropic/OMP-style backoff spread).
	r := 0.0
	if cfg.JitterRand != nil {
		r = cfg.JitterRand()
	} else {
		r = rand.Float64()
	}
	if r < 0 {
		r = 0
	} else if r > 1 {
		r = 1
	}
	factor := 0.75 + 0.25*r
	jittered := time.Duration(float64(d) * factor)
	if jittered <= 0 && d > 0 {
		return 1
	}
	return jittered
}

func waitBackoff(ctx context.Context, d time.Duration) error {
	if !(d > 0) {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type retryingModel struct {
	inner einomodel.ToolCallingChatModel
	cfg   RetryConfig
}

var _ einomodel.ToolCallingChatModel = (*retryingModel)(nil)

func NewRetryingModel(inner einomodel.ToolCallingChatModel, cfg RetryConfig) einomodel.ToolCallingChatModel {
	cfg = cfg.withDefaults()
	return &retryingModel{inner: inner, cfg: cfg}
}

func (m *retryingModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	if m.inner == nil {
		return &retryingModel{cfg: m.cfg}, nil
	}
	bound, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &retryingModel{inner: bound, cfg: m.cfg}, nil
}

func retryReason(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case 429:
			return "HTTP 429 rate limit"
		case 500, 502, 503, 504, 529:
			return fmt.Sprintf("HTTP %d transient error", apiErr.StatusCode)
		default:
			if apiErr.StatusCode > 0 {
				return fmt.Sprintf("HTTP %d", apiErr.StatusCode)
			}
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "network timeout"
	}
	return err.Error()
}

func notifyRetry(ctx context.Context, cb func(int, int, time.Duration, string), attempt, maxAttempts int, wait time.Duration, reason string) {
	if cb != nil {
		cb(attempt, maxAttempts, wait, reason)
	}
	if obs := retryObserverFromContext(ctx); obs != nil {
		obs(attempt, maxAttempts, wait, reason)
	}
}

func (m *retryingModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	var lastErr error
	for attempt := range m.cfg.MaxAttempts {
		msg, err := m.inner.Generate(ctx, input, opts...)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		isLast := attempt+1 == m.cfg.MaxAttempts
		if isLast || !retryableError(err) {
			return nil, err
		}
		wait := backoffFor(m.cfg, attempt+1, err)
		notifyRetry(ctx, m.cfg.OnRetry, attempt+1, m.cfg.MaxAttempts, wait, retryReason(err))
		if werr := waitBackoff(ctx, wait); werr != nil {
			return nil, werr
		}
	}
	return nil, lastErr
}

func (m *retryingModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	var lastErr error
	for attempt := range m.cfg.MaxAttempts {
		sr, err := m.inner.Stream(ctx, input, opts...)
		if err == nil {
			return sr, nil
		}
		lastErr = err
		isLast := attempt+1 == m.cfg.MaxAttempts
		if isLast || !retryableError(err) {
			return nil, err
		}
		wait := backoffFor(m.cfg, attempt+1, err)
		notifyRetry(ctx, m.cfg.OnRetry, attempt+1, m.cfg.MaxAttempts, wait, retryReason(err))
		if werr := waitBackoff(ctx, wait); werr != nil {
			return nil, werr
		}
	}
	return nil, lastErr
}

type failoverModel struct {
	models  []einomodel.ToolCallingChatModel
	onRetry func(attempt, maxAttempts int, wait time.Duration, reason string)
}

var _ einomodel.ToolCallingChatModel = (*failoverModel)(nil)

func NewFailoverModel(models ...einomodel.ToolCallingChatModel) einomodel.ToolCallingChatModel {
	cp := append([]einomodel.ToolCallingChatModel(nil), models...)
	return &failoverModel{models: cp}
}

// NewFailoverModelWithCallback creates a failover model that invokes onRetry
// whenever switching from a failing model to the next fallback candidate.
func NewFailoverModelWithCallback(onRetry func(attempt, maxAttempts int, wait time.Duration, reason string), models ...einomodel.ToolCallingChatModel) einomodel.ToolCallingChatModel {
	cp := append([]einomodel.ToolCallingChatModel(nil), models...)
	return &failoverModel{models: cp, onRetry: onRetry}
}

func (m *failoverModel) effectiveRetryCallback(idx int) func(int, int, time.Duration, string) {
	if m.onRetry != nil {
		return m.onRetry
	}
	if idx >= 0 && idx < len(m.models) {
		if rm, ok := m.models[idx].(*retryingModel); ok && rm.cfg.OnRetry != nil {
			return rm.cfg.OnRetry
		}
	}
	for _, inner := range m.models {
		if rm, ok := inner.(*retryingModel); ok && rm.cfg.OnRetry != nil {
			return rm.cfg.OnRetry
		}
	}
	return nil
}

func (m *failoverModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	bound := make([]einomodel.ToolCallingChatModel, 0, len(m.models))
	for _, inner := range m.models {
		b, err := inner.WithTools(tools)
		if err != nil {
			return nil, err
		}
		bound = append(bound, b)
	}
	return &failoverModel{models: bound, onRetry: m.onRetry}, nil
}

func (m *failoverModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	if len(m.models) == 0 {
		return nil, fmt.Errorf("failover: no models configured")
	}
	var lastErr error
	for i, inner := range m.models {
		msg, err := inner.Generate(ctx, input, opts...)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		if i+1 < len(m.models) {
			notifyRetry(ctx, m.effectiveRetryCallback(i), i+1, len(m.models), 0, "failover: "+retryReason(err))
		}
	}
	return nil, lastErr
}

func (m *failoverModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	if len(m.models) == 0 {
		return nil, fmt.Errorf("failover: no models configured")
	}
	var lastErr error
	for i, inner := range m.models {
		sr, err := inner.Stream(ctx, input, opts...)
		if err == nil {
			return sr, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
		if i+1 < len(m.models) {
			notifyRetry(ctx, m.effectiveRetryCallback(i), i+1, len(m.models), 0, "failover: "+retryReason(err))
		}
	}
	return nil, lastErr
}
