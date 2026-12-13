package model

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type RetryConfig struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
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
	return c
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
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		return apiErr.RetryAfter
	}
	d := cfg.InitialBackoff
	for range attempt - 1 {
		d *= 2
		if d > cfg.MaxBackoff {
			return cfg.MaxBackoff
		}
	}
	if d > cfg.MaxBackoff {
		d = cfg.MaxBackoff
	}
	return d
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
		if werr := waitBackoff(ctx, backoffFor(m.cfg, attempt+1, err)); werr != nil {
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
		if werr := waitBackoff(ctx, backoffFor(m.cfg, attempt+1, err)); werr != nil {
			return nil, werr
		}
	}
	return nil, lastErr
}

type failoverModel struct {
	models []einomodel.ToolCallingChatModel
}

var _ einomodel.ToolCallingChatModel = (*failoverModel)(nil)

func NewFailoverModel(models ...einomodel.ToolCallingChatModel) einomodel.ToolCallingChatModel {
	cp := append([]einomodel.ToolCallingChatModel(nil), models...)
	return &failoverModel{models: cp}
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
	return &failoverModel{models: bound}, nil
}

func (m *failoverModel) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	if len(m.models) == 0 {
		return nil, fmt.Errorf("failover: no models configured")
	}
	var lastErr error
	for _, inner := range m.models {
		msg, err := inner.Generate(ctx, input, opts...)
		if err == nil {
			return msg, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (m *failoverModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	if len(m.models) == 0 {
		return nil, fmt.Errorf("failover: no models configured")
	}
	var lastErr error
	for _, inner := range m.models {
		sr, err := inner.Stream(ctx, input, opts...)
		if err == nil {
			return sr, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}
