package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type mock struct {
	mu      sync.Mutex
	hits    int
	methods []string
	sse     bool
}

func (m *mock) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		m.mu.Lock()
		m.hits++
		m.methods = append(m.methods, req.Method)
		m.mu.Unlock()
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		id := int64(0)
		if req.ID != nil {
			id = *req.ID
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-03-18", "serverInfo": map[string]any{"name": "mock", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "echo", "description": "Echo text",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
			}}}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "called"}}}
		default:
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		payload := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
		if m.sse && req.Method == "tools/call" {
			b, _ := json.Marshal(payload)
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte("data: " + string(b) + "\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(payload)
	}
}

func (m *mock) stats() (int, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits, append([]string(nil), m.methods...)
}

func newReg(t *testing.T, url string, allow bool) *Registry {
	t.Helper()
	r := NewRegistry()
	if err := r.Register(ServerConfig{Name: "test", Endpoint: url, AllowPrivateIPs: allow}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestServersNoNetwork(t *testing.T) {
	m := &mock{}
	srv := httptest.NewServer(m.handler())
	defer srv.Close()
	r := NewRegistry()
	for _, n := range []string{"beta", "alpha"} {
		if err := r.Register(ServerConfig{Name: n, Endpoint: srv.URL, AllowPrivateIPs: true}); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.Servers(); len(got) != 2 || got[0] != "alpha" || got[1] != "beta" {
		t.Fatalf("Servers=%v", got)
	}
	out, err := r.ReadURI(context.Background(), "mcp://servers")
	if err != nil {
		t.Fatal(err)
	}
	if out != "alpha\nbeta" {
		t.Fatalf("mcp://servers=%q", out)
	}
	if hits, _ := m.stats(); hits != 0 {
		t.Fatalf("hits=%d want 0", hits)
	}
}

func TestToolsLazyJSON(t *testing.T) {
	m := &mock{}
	srv := httptest.NewServer(m.handler())
	defer srv.Close()
	r := newReg(t, srv.URL, true)
	if hits, _ := m.stats(); hits != 0 {
		t.Fatalf("Register hit network: %d", hits)
	}
	out, err := r.ReadURI(context.Background(), "mcp://test/tools")
	if err != nil {
		t.Fatal(err)
	}
	var tools []ToolSpec
	if err := json.Unmarshal([]byte(out), &tools); err != nil || len(tools) != 1 || tools[0].Name != "echo" || tools[0].Server != "test" {
		t.Fatalf("tools=%s err=%v", out, err)
	}
	hits, methods := m.stats()
	if hits == 0 || len(methods) == 0 || methods[0] != "initialize" || !strings.Contains(strings.Join(methods, ","), "tools/list") {
		t.Fatalf("hits=%d methods=%v", hits, methods)
	}
}

func TestCallSSE(t *testing.T) {
	m := &mock{sse: true}
	srv := httptest.NewServer(m.handler())
	defer srv.Close()
	r := newReg(t, srv.URL, true)
	out, err := r.Call(context.Background(), "test", "echo", `{"text":"hi"}`)
	if err != nil {
		t.Fatal(err)
	}
	if out != "called" {
		t.Fatalf("Call=%q", out)
	}
}

func TestSSRFLoopbackBlocked(t *testing.T) {
	m := &mock{}
	srv := httptest.NewServer(m.handler())
	defer srv.Close()
	r := newReg(t, srv.URL, false)
	_, err := r.ReadURI(context.Background(), "mcp://test/tools")
	if err == nil || !strings.Contains(err.Error(), "ssrf") {
		t.Fatalf("err=%v want ssrf block", err)
	}
	if hits, _ := m.stats(); hits != 0 {
		t.Fatalf("hits=%d want 0 (blocked before HTTP)", hits)
	}
}
