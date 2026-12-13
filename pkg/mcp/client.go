package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LLLin000/AsterNous/pkg/source"
)

const defaultTimeout = 30 * time.Second

type ServerConfig struct {
	Name            string
	Endpoint        string
	Headers         map[string]string
	AllowPrivateIPs bool
	Timeout         time.Duration
}

type ToolSpec struct {
	Server      string          `json:"server"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Client is a lazy Streamable-HTTP MCP client: construction makes no network calls.
type Client struct {
	cfg     ServerConfig
	http    *http.Client
	mu      sync.Mutex
	inited  bool
	session string
	nextID  atomic.Int64
}

func NewClient(cfg ServerConfig) *Client {
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	var hc *http.Client
	if cfg.AllowPrivateIPs {
		hc = &http.Client{Timeout: cfg.Timeout, Transport: &http.Transport{Proxy: nil}}
	} else {
		hc = source.SSRFSafeHTTPClient(cfg.Timeout)
	}
	return &Client{cfg: cfg, http: hc}
}

func (c *Client) Config() ServerConfig { return c.cfg }

func (c *Client) validateURL(ctx context.Context) error {
	u, err := url.Parse(c.cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("%s: invalid endpoint: %w", c.cfg.Name, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%s: endpoint must be http(s) URL with host: %q", c.cfg.Name, c.cfg.Endpoint)
	}
	if c.cfg.AllowPrivateIPs {
		return nil
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if source.IsBlockedIP(ip) {
			return fmt.Errorf("%s: ssrf blocked: %s is a restricted IP %s", c.cfg.Name, host, ip)
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("%s: ssrf resolve %s: %w", c.cfg.Name, host, err)
	}
	for _, ip := range ips {
		if source.IsBlockedIP(ip) {
			return fmt.Errorf("%s: ssrf blocked: %s resolves to restricted IP %s", c.cfg.Name, host, ip)
		}
	}
	return nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func (r *rpcResponse) unwrap() (json.RawMessage, error) {
	if r.Error != nil {
		return nil, fmt.Errorf("mcp rpc error %d: %s", r.Error.Code, r.Error.Message)
	}
	return r.Result, nil
}

func (c *Client) post(ctx context.Context, payload []byte) (*http.Response, error) {
	if err := c.validateURL(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.cfg.Headers {
		req.Header.Set(k, v)
	}
	c.mu.Lock()
	sess := c.session
	c.mu.Unlock()
	if sess != "" {
		req.Header.Set("Mcp-Session-Id", sess)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.mu.Lock()
		c.session = sid
		c.mu.Unlock()
	}
	return resp, nil
}

func readSSE(body io.Reader, wantID int64) (*rpcResponse, error) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var fallback *rpcResponse
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var r rpcResponse
		if err := json.Unmarshal([]byte(data), &r); err != nil {
			continue
		}
		if r.ID != nil && *r.ID == wantID {
			return &r, nil
		}
		if fallback == nil {
			cp := r
			fallback = &cp
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if fallback != nil {
		return fallback, nil
	}
	return nil, fmt.Errorf("mcp: no JSON-RPC response in SSE stream")
}

func (c *Client) rpc(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	body, err := json.Marshal(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params})
	if err != nil {
		return nil, err
	}
	resp, err := c.post(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	isSSE := strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s: %s: HTTP %d: %s", c.cfg.Name, method, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if isSSE {
		r, err := readSSE(resp.Body, id)
		if err != nil {
			return nil, err
		}
		return r.unwrap()
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var r rpcResponse
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %s: decode response: %w", c.cfg.Name, method, err)
	}
	return r.unwrap()
}

// notify sends a JSON-RPC notification, best-effort (no response expected).
func (c *Client) notify(ctx context.Context, method string) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	resp, err := c.post(ctx, body)
	if err != nil {
		return
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
}

func (c *Client) Initialize(ctx context.Context) error {
	c.mu.Lock()
	if c.inited {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	params, _ := json.Marshal(map[string]any{
		"protocolVersion": "2025-03-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "AsterNous", "version": "0.1.0"},
	})
	if _, err := c.rpc(ctx, "initialize", params); err != nil {
		return err
	}
	c.notify(ctx, "notifications/initialized") // best-effort; minimal servers may not implement it
	c.mu.Lock()
	c.inited = true
	c.mu.Unlock()
	return nil
}

func (c *Client) ensureInitialized(ctx context.Context) error {
	c.mu.Lock()
	ok := c.inited
	c.mu.Unlock()
	if ok {
		return nil
	}
	return c.Initialize(ctx)
}

func (c *Client) ListTools(ctx context.Context) ([]ToolSpec, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return nil, err
	}
	raw, err := c.rpc(ctx, "tools/list", json.RawMessage(`{}`))
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("%s: tools/list: %w", c.cfg.Name, err)
	}
	out := make([]ToolSpec, 0, len(res.Tools))
	for _, t := range res.Tools {
		out = append(out, ToolSpec{Server: c.cfg.Name, Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	return out, nil
}

func (c *Client) CallTool(ctx context.Context, name string, argsJSON string) (string, error) {
	if err := c.ensureInitialized(ctx); err != nil {
		return "", err
	}
	args := strings.TrimSpace(argsJSON)
	if args == "" {
		args = "{}"
	}
	if !json.Valid([]byte(args)) {
		return "", fmt.Errorf("%s: %s: invalid arguments JSON", c.cfg.Name, name)
	}
	params, _ := json.Marshal(map[string]json.RawMessage{
		"name":      json.RawMessage(strconvQuote(name)),
		"arguments": json.RawMessage(args),
	})
	raw, err := c.rpc(ctx, "tools/call", params)
	if err != nil {
		return "", err
	}
	return formatToolResult(raw)
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func formatToolResult(raw json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), nil
	}
	if len(res.Content) == 0 {
		return string(raw), nil
	}
	parts := make([]string, 0, len(res.Content))
	for _, ct := range res.Content {
		if ct.Text != "" {
			parts = append(parts, ct.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if res.IsError {
		if text == "" {
			text = "tool returned error"
		}
		return "", fmt.Errorf("mcp tool error: %s", text)
	}
	if text == "" {
		return string(raw), nil
	}
	return text, nil
}
