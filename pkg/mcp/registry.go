package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
)

// Registry holds named remote MCP servers. Register makes zero network
// calls; a server initializes lazily on first use.
type Registry struct {
	mu      sync.RWMutex
	clients map[string]*Client
}

func NewRegistry() *Registry { return &Registry{clients: make(map[string]*Client)} }

func (r *Registry) Register(cfg ServerConfig) error {
	if strings.TrimSpace(cfg.Name) == "" {
		return fmt.Errorf("mcp: server name required")
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return fmt.Errorf("mcp: %s: invalid endpoint: %w", cfg.Name, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("mcp: %s: endpoint must be http(s) URL with host: %q", cfg.Name, cfg.Endpoint)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.clients[cfg.Name]; dup {
		return fmt.Errorf("mcp: server %q already registered", cfg.Name)
	}
	r.clients[cfg.Name] = NewClient(cfg)
	return nil
}

func (r *Registry) Servers() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.clients))
	for n := range r.clients {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) client(server string) (*Client, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.clients[server]
	if !ok {
		return nil, fmt.Errorf("mcp: unknown server %q", server)
	}
	return c, nil
}

// ReadURI: mcp://servers lists names without network; mcp://SERVER/tools lazily lists tools as JSON.
func (r *Registry) ReadURI(ctx context.Context, uri string) (string, error) {
	if !strings.HasPrefix(uri, "mcp://") {
		return "", fmt.Errorf("mcp: unsupported uri %q", uri)
	}
	rest := strings.Trim(strings.TrimPrefix(uri, "mcp://"), "/")
	if rest == "" {
		return "", fmt.Errorf("mcp: unsupported uri %q", uri)
	}
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && parts[0] == "servers" {
		return strings.Join(r.Servers(), "\n"), nil
	}
	if len(parts) == 2 && parts[1] == "tools" {
		c, err := r.client(parts[0])
		if err != nil {
			return "", err
		}
		tools, err := c.ListTools(ctx)
		if err != nil {
			return "", err
		}
		if tools == nil {
			tools = []ToolSpec{}
		}
		b, err := json.Marshal(tools)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	return "", fmt.Errorf("mcp: unsupported uri %q", uri)
}
func (r *Registry) Call(ctx context.Context, server, toolName, argsJSON string) (string, error) {
	c, err := r.client(server)
	if err != nil {
		return "", err
	}
	return c.CallTool(ctx, toolName, argsJSON)
}
