package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OAuthResult delivers the terminal outcome of an async PKCE flow.
type OAuthResult struct {
	Token OAuthToken
	Err   error
}

// PKCECallbacks receives progress updates during StartPKCEFlow.
type PKCECallbacks struct {
	OnAuthURL  func(authURL, redirectURI string)
	OnProgress func(stage string)
	HTTPClient *http.Client
}

// PKCEFlow manages an active loopback OAuth PKCE authorization session with
// optional manual redirect URL / authorization code paste fallback.
type PKCEFlow struct {
	AuthURL     string
	RedirectURI string
	State       string

	verifier   string
	spec       ProviderSpec
	client     *http.Client
	callbacks  PKCECallbacks
	server     *http.Server
	listener   net.Listener
	resultCh   chan OAuthResult
	ctx        context.Context
	cancel     context.CancelFunc
	finishOnce sync.Once
}

// GeneratePKCE generates a high-entropy PKCE code_verifier and S256 challenge.
func GeneratePKCE() (verifier, challenge string, err error) {
	b := make([]byte, 64)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// GenerateState generates a 32-byte base64url CSRF state parameter.
func GenerateState() (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// StartPKCEFlow starts a loopback OAuth 2.0 PKCE flow. Callers may either let
// the browser hit the loopback callback OR call SubmitManualRedirect() with the
// pasted redirect URL / authorization code (for VPN/remote/mobile environments).
func StartPKCEFlow(ctx context.Context, spec ProviderSpec, callbacks PKCECallbacks) (*PKCEFlow, error) {
	if strings.TrimSpace(spec.AuthURL) == "" || strings.TrimSpace(spec.TokenURL) == "" {
		return nil, fmt.Errorf("provider %q missing auth_url or token_url", spec.ID)
	}
	verifier, challenge, err := GeneratePKCE()
	if err != nil {
		return nil, err
	}
	state, err := GenerateState()
	if err != nil {
		return nil, err
	}

	ln, err := listenLoopbackWithFallback(spec.PreferredCallbackPort, spec.FallbackCallbackPort)
	if err != nil {
		return nil, fmt.Errorf("listen oauth loopback callback: %w", err)
	}
	cbPath := spec.CallbackPath
	if cbPath == "" {
		cbPath = "/callback"
	}
	if !strings.HasPrefix(cbPath, "/") {
		cbPath = "/" + cbPath
	}
	port := ln.Addr().(*net.TCPAddr).Port
	host := "127.0.0.1"
	if spec.UseLocalhostRedirect {
		host = "localhost"
	}
	redirectURI := fmt.Sprintf("http://%s:%d%s", host, port, cbPath)

	authURL, err := buildPKCEAuthURL(spec, redirectURI, state, challenge)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}

	flowCtx, cancel := context.WithCancel(ctx)
	httpClient := callbacks.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	f := &PKCEFlow{
		AuthURL:     authURL,
		RedirectURI: redirectURI,
		State:       state,
		verifier:    verifier,
		spec:        spec,
		client:      httpClient,
		callbacks:   callbacks,
		listener:    ln,
		resultCh:    make(chan OAuthResult, 1),
		ctx:         flowCtx,
		cancel:      cancel,
	}

	mux := http.NewServeMux()
	mux.HandleFunc(cbPath, f.handleCallback)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/launch" {
			http.Redirect(w, r, authURL, http.StatusFound)
			return
		}
		if r.URL.Query().Get("code") != "" || r.URL.Query().Get("error") != "" {
			f.handleCallback(w, r)
			return
		}
		http.NotFound(w, r)
	})
	f.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	go func() {
		_ = f.server.Serve(ln)
	}()
	go func() {
		<-flowCtx.Done()
		f.finish(OAuthToken{}, flowCtx.Err())
	}()

	if callbacks.OnAuthURL != nil {
		callbacks.OnAuthURL(authURL, redirectURI)
	}
	if callbacks.OnProgress != nil {
		callbacks.OnProgress("等待浏览器完成授权…")
	}
	return f, nil
}

func listenLoopbackWithFallback(preferredPort, fallbackPort int) (net.Listener, error) {
	if preferredPort > 0 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", preferredPort)); err == nil {
			return ln, nil
		}
	}
	if fallbackPort > 0 {
		if ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", fallbackPort)); err == nil {
			return ln, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

func buildPKCEAuthURL(spec ProviderSpec, redirectURI, state, challenge string) (string, error) {
	u, err := url.Parse(spec.AuthURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if spec.TokenFormat == "openrouter" {
		q.Set("callback_url", redirectURI)
		q.Set("code_challenge", challenge)
		q.Set("code_challenge_method", "S256")
		for k, v := range spec.AuthParams {
			q.Set(k, v)
		}
		u.RawQuery = q.Encode()
		return u.String(), nil
	}
	q.Set("response_type", "code")
	if spec.ClientID != "" {
		q.Set("client_id", spec.ClientID)
	}
	q.Set("redirect_uri", redirectURI)
	if len(spec.Scopes) > 0 {
		q.Set("scope", strings.Join(spec.Scopes, " "))
	}
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	for k, v := range spec.AuthParams {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (f *PKCEFlow) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if errCode := q.Get("error"); errCode != "" {
		desc := q.Get("error_description")
		if desc == "" {
			desc = errCode
		}
		writeCallbackHTML(w, http.StatusBadRequest, "授权未完成", desc)
		f.finish(OAuthToken{}, fmt.Errorf("oauth error: %s", desc))
		return
	}
	gotState := q.Get("state")
	if f.spec.TokenFormat == "openrouter" && gotState == "" {
		// OpenRouter's zero-client-id PKCE callback does not echo a state param.
	} else if subtle.ConstantTimeCompare([]byte(gotState), []byte(f.State)) != 1 {
		writeCallbackHTML(w, http.StatusBadRequest, "校验失败", "OAuth state 参数不匹配，请重新发起登录。")
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	if code == "" {
		writeCallbackHTML(w, http.StatusBadRequest, "缺少授权码", "回调链接中未包含 code 参数。")
		return
	}

	if f.callbacks.OnProgress != nil {
		f.callbacks.OnProgress("正在交换访问令牌…")
	}
	tok, err := f.exchangeCode(f.ctx, code)
	if err != nil {
		writeCallbackHTML(w, http.StatusBadGateway, "令牌交换失败", err.Error())
		f.finish(OAuthToken{}, err)
		return
	}
	writeCallbackHTML(w, http.StatusOK, "登录成功", "已完成授权，您可以关闭此标签页并返回 AsterLab。")
	f.finish(tok, nil)
}

// SubmitManualRedirect accepts either a full redirected callback URL (e.g.
// http://localhost:1455/auth/callback?code=...&state=...), a "code#state" paste
// (used by claude.ai/oauth/authorize), a bare authorization code, OR direct
// bearer setup tokens (sk-ant-oat... for anthropic-oauth, sk-or-... for openrouter).
func (f *PKCEFlow) SubmitManualRedirect(rawURLOrCode string) error {
	raw := strings.TrimSpace(rawURLOrCode)
	if raw == "" {
		return errors.New("回调链接或授权码不能为空")
	}
	if strings.EqualFold(f.spec.ID, "anthropic-oauth") && strings.HasPrefix(raw, "sk-ant-oat") {
		tok := OAuthToken{
			AccessToken: raw,
			TokenType:   "Bearer",
		}
		f.finish(tok, nil)
		return nil
	}
	if strings.EqualFold(f.spec.ID, "openrouter") && strings.HasPrefix(raw, "sk-or-") {
		tok := OAuthToken{
			AccessToken: raw,
			TokenType:   "Bearer",
		}
		f.finish(tok, nil)
		return nil
	}
	code := raw
	if strings.Contains(raw, "://") || strings.Contains(raw, "code=") || strings.Contains(raw, "error=") {
		parseTarget := raw
		if !strings.Contains(raw, "://") && strings.HasPrefix(raw, "?") {
			parseTarget = "http://localhost" + raw
		} else if !strings.Contains(raw, "://") {
			parseTarget = "http://localhost/?" + raw
		}
		u, err := url.Parse(parseTarget)
		if err != nil {
			return fmt.Errorf("无法解析回调链接: %w", err)
		}
		q := u.Query()
		if errCode := q.Get("error"); errCode != "" {
			desc := q.Get("error_description")
			if desc == "" {
				desc = errCode
			}
			f.finish(OAuthToken{}, fmt.Errorf("oauth error: %s", desc))
			return fmt.Errorf("oauth error: %s", desc)
		}
		if st := q.Get("state"); st != "" && subtle.ConstantTimeCompare([]byte(st), []byte(f.State)) != 1 {
			return errors.New("回调链接中的 state 参数不匹配")
		}
		code = strings.TrimSpace(q.Get("code"))
		if code == "" {
			return errors.New("回调链接中未找到 code 参数")
		}
	}
	// Support "code#state" paste format used by some providers.
	if idx := strings.Index(code, "#"); idx > 0 {
		st := code[idx+1:]
		code = code[:idx]
		if st != "" && subtle.ConstantTimeCompare([]byte(st), []byte(f.State)) != 1 {
			return errors.New("授权码附带的 state 不匹配")
		}
	}
	if f.callbacks.OnProgress != nil {
		f.callbacks.OnProgress("正在验证手动输入的授权码…")
	}
	tok, err := f.exchangeCode(f.ctx, code)
	if err != nil {
		return err
	}
	f.finish(tok, nil)
	return nil
}

// Result returns the single-shot result channel for the PKCE flow.
func (f *PKCEFlow) Result() <-chan OAuthResult {
	return f.resultCh
}

// Wait blocks until the PKCE flow finishes or ctx is cancelled.
func (f *PKCEFlow) Wait(ctx context.Context) (OAuthToken, error) {
	select {
	case res := <-f.resultCh:
		return res.Token, res.Err
	case <-ctx.Done():
		f.Cancel()
		return OAuthToken{}, ctx.Err()
	}
}

// Cancel terminates the loopback listener and cancels any pending wait.
func (f *PKCEFlow) Cancel() {
	f.cancel()
	f.finish(OAuthToken{}, context.Canceled)
}

func (f *PKCEFlow) finish(tok OAuthToken, err error) {
	f.finishOnce.Do(func() {
		f.resultCh <- OAuthResult{Token: tok, Err: err}
		close(f.resultCh)
		if f.server != nil {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = f.server.Shutdown(shutCtx)
			cancel()
		}
		if f.listener != nil {
			_ = f.listener.Close()
		}
	})
}

func (f *PKCEFlow) exchangeCode(ctx context.Context, code string) (OAuthToken, error) {
	switch f.spec.TokenFormat {
	case "openrouter":
		return postOpenRouterKeyExchange(ctx, f.client, f.spec.TokenURL, code, f.verifier)
	case "json":
		payload := map[string]any{
			"grant_type":    "authorization_code",
			"client_id":     f.spec.ClientID,
			"code":          code,
			"code_verifier": f.verifier,
			"redirect_uri":  f.RedirectURI,
			"state":         f.State,
		}
		tok, err, _ := postTokenJSONWithCode(ctx, f.client, f.spec.TokenURL, payload, f.spec.UserAgent)
		if err != nil {
			return OAuthToken{}, err
		}
		populateTokenClaims(&tok)
		return tok, nil
	default:
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("code", code)
		form.Set("redirect_uri", f.RedirectURI)
		if f.spec.ClientID != "" {
			form.Set("client_id", f.spec.ClientID)
		}
		form.Set("code_verifier", f.verifier)

		tok, err := postTokenForm(ctx, f.client, f.spec.TokenURL, form)
		if err != nil {
			return OAuthToken{}, err
		}
		populateTokenClaims(&tok)
		return tok, nil
	}
}

func writeCallbackHTML(w http.ResponseWriter, status int, title, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s · AsterLab</title>
<style>body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#fafafa;color:#18181b;display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.card{max-width:400px;background:#fff;border:1px solid #e4e4e7;border-radius:12px;padding:28px 32px;text-align:center}
h1{font-size:18px;margin:0 0 8px}p{font-size:14px;color:#52525b;line-height:1.6;margin:0}</style>
</head><body><div class="card"><h1>%s</h1><p>%s</p></div></body></html>`,
		html.EscapeString(title), html.EscapeString(title), html.EscapeString(body))
}

// DeviceCodeInfo holds the RFC 8628 user verification instructions.
type DeviceCodeInfo struct {
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               int
	Interval                int
}

// DeviceCodeCallbacks receives the user code and progress updates during
// StartDeviceCodeFlow.
type DeviceCodeCallbacks struct {
	OnDeviceCode func(info DeviceCodeInfo)
	OnProgress   func(stage string)
	HTTPClient   *http.Client
}

// StartDeviceCodeFlow executes an RFC 8628 OAuth 2.0 Device Authorization flow.
// For openai-codex it uses OpenAI's JSON deviceauth flow; for github-copilot it
// automatically exchanges the GitHub OAuth grant for a Copilot API session token.
func StartDeviceCodeFlow(ctx context.Context, spec ProviderSpec, callbacks DeviceCodeCallbacks) (OAuthToken, error) {
	if strings.TrimSpace(spec.DeviceCodeURL) == "" || strings.TrimSpace(spec.TokenURL) == "" {
		return OAuthToken{}, fmt.Errorf("provider %q missing device_code_url or token_url", spec.ID)
	}
	client := callbacks.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	if strings.EqualFold(spec.ID, "openai-codex") && strings.TrimSpace(spec.DeviceVerifyURL) != "" {
		return startOpenAICodexDeviceCodeFlow(ctx, spec, client, callbacks)
	}

	form := url.Values{}
	if spec.ClientID != "" {
		form.Set("client_id", spec.ClientID)
	}
	if len(spec.Scopes) > 0 {
		form.Set("scope", strings.Join(spec.Scopes, " "))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.DeviceCodeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyProviderHeaders(req, spec)

	resp, err := client.Do(req)
	if err != nil {
		return OAuthToken{}, fmt.Errorf("device code request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OAuthToken{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("device code endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var dc struct {
		DeviceCode              string          `json:"device_code"`
		UserCode                string          `json:"user_code"`
		VerificationURI         string          `json:"verification_uri"`
		VerificationURL         string          `json:"verification_url"`
		VerificationURIComplete string          `json:"verification_uri_complete"`
		ExpiresIn               int             `json:"expires_in"`
		Interval                json.RawMessage `json:"interval"`
	}
	if err := json.Unmarshal(body, &dc); err != nil {
		return OAuthToken{}, fmt.Errorf("parse device code response: %w", err)
	}
	if dc.DeviceCode == "" || dc.UserCode == "" {
		return OAuthToken{}, errors.New("device code response missing device_code or user_code")
	}
	if dc.VerificationURI == "" {
		dc.VerificationURI = dc.VerificationURL
	}
	if dc.VerificationURI == "" {
		dc.VerificationURI = spec.DeviceVerifyURL
	}
	interval := time.Duration(parseFlexibleInt(dc.Interval)) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := dc.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 300
	}
	deadline := time.Now().Add(time.Duration(expiresIn) * time.Second)

	if callbacks.OnDeviceCode != nil {
		callbacks.OnDeviceCode(DeviceCodeInfo{
			UserCode:                dc.UserCode,
			VerificationURI:         dc.VerificationURI,
			VerificationURIComplete: dc.VerificationURIComplete,
			ExpiresIn:               expiresIn,
			Interval:                int(interval.Seconds()),
		})
	}
	if callbacks.OnProgress != nil {
		callbacks.OnProgress("请在浏览器输入配对码并等待授权…")
	}

	pollURL := spec.TokenURL
	if strings.TrimSpace(spec.DeviceTokenURL) != "" {
		pollURL = spec.DeviceTokenURL
	}

	for {
		if time.Now().After(deadline) {
			return OAuthToken{}, errors.New("设备配对码已过期，请重新发起登录")
		}
		select {
		case <-ctx.Done():
			return OAuthToken{}, ctx.Err()
		case <-time.After(interval):
		}

		pollForm := url.Values{}
		pollForm.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		pollForm.Set("device_code", dc.DeviceCode)
		if spec.ClientID != "" {
			pollForm.Set("client_id", spec.ClientID)
		}

		tok, pollErr, errCode := postTokenFormWithSpec(ctx, client, pollURL, pollForm, spec)
		if pollErr == nil {
			populateTokenClaims(&tok)
			if strings.EqualFold(spec.ID, "github-copilot") {
				cpURL := strings.TrimSpace(spec.CopilotTokenURL)
				if cpURL == "" {
					cpURL = "https://api.github.com/copilot_internal/v2/token"
				}
				cpTok, err := ExchangeGitHubCopilotTokenAt(ctx, cpURL, tok.AccessToken, client)
				if err != nil {
					return OAuthToken{}, fmt.Errorf("copilot session token exchange failed: %w", err)
				}
				return *cpTok, nil
			}
			return tok, nil
		}
		switch errCode {
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		case "access_denied":
			return OAuthToken{}, errors.New("用户取消了设备授权")
		case "expired_token":
			return OAuthToken{}, errors.New("设备配对码已过期，请重新发起登录")
		default:
			if ctx.Err() != nil {
				return OAuthToken{}, ctx.Err()
			}
			return OAuthToken{}, pollErr
		}
	}
}

func startOpenAICodexDeviceCodeFlow(ctx context.Context, spec ProviderSpec, client *http.Client, callbacks DeviceCodeCallbacks) (OAuthToken, error) {
	reqBody, _ := json.Marshal(map[string]string{"client_id": spec.ClientID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spec.DeviceCodeURL, bytes.NewReader(reqBody))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	applyProviderHeaders(req, spec)

	resp, err := client.Do(req)
	if err != nil {
		return OAuthToken{}, fmt.Errorf("codex device code request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OAuthToken{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("codex device code endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var dc struct {
		DeviceAuthID string          `json:"device_auth_id"`
		UserCode     string          `json:"user_code"`
		Interval     json.RawMessage `json:"interval"`
		ExpiresIn    int             `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &dc); err != nil {
		return OAuthToken{}, fmt.Errorf("parse codex device code response: %w", err)
	}
	if dc.DeviceAuthID == "" || dc.UserCode == "" {
		return OAuthToken{}, errors.New("codex device code response missing device_auth_id or user_code")
	}
	interval := time.Duration(parseFlexibleInt(dc.Interval)) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	expiresIn := dc.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 900
	}
	deadline := time.Now().Add(time.Duration(expiresIn) * time.Second)

	if callbacks.OnDeviceCode != nil {
		callbacks.OnDeviceCode(DeviceCodeInfo{
			UserCode:        dc.UserCode,
			VerificationURI: spec.DeviceVerifyURL,
			ExpiresIn:       expiresIn,
			Interval:        int(interval.Seconds()),
		})
	}
	if callbacks.OnProgress != nil {
		callbacks.OnProgress("请在浏览器打开验证页面并输入配对码…")
	}

	pollURL := spec.DeviceTokenURL
	if strings.TrimSpace(pollURL) == "" {
		pollURL = "https://auth.openai.com/api/accounts/deviceauth/token"
	}
	for {
		if time.Now().After(deadline) {
			return OAuthToken{}, errors.New("设备配对码已过期，请重新发起登录")
		}
		select {
		case <-ctx.Done():
			return OAuthToken{}, ctx.Err()
		case <-time.After(interval):
		}

		pbody, _ := json.Marshal(map[string]string{
			"device_auth_id": dc.DeviceAuthID,
			"user_code":      dc.UserCode,
		})
		preq, err := http.NewRequestWithContext(ctx, http.MethodPost, pollURL, bytes.NewReader(pbody))
		if err != nil {
			return OAuthToken{}, err
		}
		preq.Header.Set("Content-Type", "application/json")
		preq.Header.Set("Accept", "application/json")
		presp, err := client.Do(preq)
		if err != nil {
			return OAuthToken{}, err
		}
		pdata, _ := io.ReadAll(io.LimitReader(presp.Body, 1<<20))
		presp.Body.Close()

		if presp.StatusCode == http.StatusForbidden || presp.StatusCode == http.StatusNotFound {
			continue
		}
		if presp.StatusCode < 200 || presp.StatusCode >= 300 {
			return OAuthToken{}, fmt.Errorf("codex device token HTTP %d: %s", presp.StatusCode, strings.TrimSpace(string(pdata)))
		}
		var out struct {
			AuthorizationCode string `json:"authorization_code"`
			CodeVerifier      string `json:"code_verifier"`
		}
		if err := json.Unmarshal(pdata, &out); err != nil {
			return OAuthToken{}, err
		}
		if out.AuthorizationCode == "" || out.CodeVerifier == "" {
			return OAuthToken{}, errors.New("codex device auth response missing authorization_code or code_verifier")
		}
		form := url.Values{}
		form.Set("grant_type", "authorization_code")
		form.Set("client_id", spec.ClientID)
		form.Set("code", out.AuthorizationCode)
		form.Set("code_verifier", out.CodeVerifier)
		form.Set("redirect_uri", "https://auth.openai.com/deviceauth/callback")
		tok, err := postTokenForm(ctx, client, spec.TokenURL, form)
		if err != nil {
			return OAuthToken{}, err
		}
		populateTokenClaims(&tok)
		return tok, nil
	}
}

func parseFlexibleInt(raw json.RawMessage) int {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	if s == "" || s == "null" {
		return 0
	}
	v, _ := strconv.Atoi(s)
	return v
}

// RefreshOAuthToken exchanges a refresh_token for a fresh OAuthToken.
func RefreshOAuthToken(ctx context.Context, spec ProviderSpec, tok OAuthToken) (*OAuthToken, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	if strings.EqualFold(spec.ID, "github-copilot") {
		ghToken := strings.TrimSpace(tok.RefreshToken)
		if ghToken == "" {
			ghToken = strings.TrimSpace(tok.AccessToken)
		}
		if ghToken == "" {
			return nil, fmt.Errorf("provider %q has no github oauth token", spec.ID)
		}
		endpoint := strings.TrimSpace(spec.CopilotTokenURL)
		if endpoint == "" {
			endpoint = "https://api.github.com/copilot_internal/v2/token"
		}
		return ExchangeGitHubCopilotTokenAt(ctx, endpoint, ghToken, client)
	}
	if spec.TokenFormat == "openrouter" {
		return nil, fmt.Errorf("provider %q uses a durable API key and does not support OAuth refresh", spec.ID)
	}
	tokenURL := strings.TrimSpace(spec.RefreshURL)
	if tokenURL == "" {
		tokenURL = strings.TrimSpace(spec.TokenURL)
	}
	if tokenURL == "" {
		return nil, fmt.Errorf("provider %q missing token_url", spec.ID)
	}
	if strings.TrimSpace(tok.RefreshToken) == "" {
		return nil, fmt.Errorf("provider %q has no refresh_token", spec.ID)
	}
	if spec.TokenFormat == "json" {
		payload := map[string]any{
			"grant_type":    "refresh_token",
			"refresh_token": tok.RefreshToken,
			"client_id":     spec.ClientID,
		}
		next, err, _ := postTokenJSONWithCode(ctx, client, tokenURL, payload, spec.UserAgent)
		if err != nil {
			return nil, err
		}
		populateTokenClaims(&next)
		return &next, nil
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", tok.RefreshToken)
	if spec.ClientID != "" {
		form.Set("client_id", spec.ClientID)
	}
	next, err, _ := postTokenFormWithSpec(ctx, client, tokenURL, form, spec)
	if err != nil {
		return nil, err
	}
	populateTokenClaims(&next)
	return &next, nil
}

// ExchangeGitHubCopilotToken exchanges a GitHub OAuth token for a short-lived
// Copilot API session token.
func ExchangeGitHubCopilotToken(ctx context.Context, githubToken string, httpClient *http.Client) (*OAuthToken, error) {
	return ExchangeGitHubCopilotTokenAt(ctx, "https://api.github.com/copilot_internal/v2/token", githubToken, httpClient)
}

// ExchangeGitHubCopilotTokenAt allows overriding the exchange endpoint in tests.
func ExchangeGitHubCopilotTokenAt(ctx context.Context, endpoint, githubToken string, httpClient *http.Client) (*OAuthToken, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "token "+strings.TrimSpace(githubToken))
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "copilot-developer-action/0.0.1")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("copilot token exchange HTTP %d", resp.StatusCode)
	}
	var out struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expires_at"`
		Endpoints struct {
			API string `json:"api"`
		} `json:"endpoints"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.Token == "" {
		return nil, errors.New("copilot token response missing token")
	}
	apiEndpoint := strings.TrimRight(strings.TrimSpace(out.Endpoints.API), "/")
	if apiEndpoint == "" {
		apiEndpoint = "https://api.githubcopilot.com"
	}
	tok := &OAuthToken{
		AccessToken:  out.Token,
		RefreshToken: githubToken,
		TokenType:    "Bearer",
		Extra: map[string]string{
			"api_endpoint": apiEndpoint,
		},
	}
	if out.ExpiresAt > 0 {
		tok.ExpiresAt = time.Unix(out.ExpiresAt, 0).UTC()
	}
	return tok, nil
}

// KimiDeviceHeaders returns deterministic device fingerprint headers required
// by Kimi Code OAuth & coding endpoints.
func KimiDeviceHeaders() map[string]string {
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte("asterlab-kimi:" + strings.TrimSpace(host) + ":" + runtime.GOOS + ":" + runtime.GOARCH))
	return map[string]string{
		"X-Msh-Platform":     "asterlab",
		"X-Msh-Device-Id":    hex.EncodeToString(sum[:16]),
		"X-Msh-Device-Model": runtime.GOOS + "-" + runtime.GOARCH,
	}
}

func applyProviderHeaders(req *http.Request, spec ProviderSpec) {
	if strings.TrimSpace(spec.UserAgent) != "" {
		req.Header.Set("User-Agent", spec.UserAgent)
	}
	if strings.EqualFold(spec.ID, "kimi-code") {
		for k, v := range KimiDeviceHeaders() {
			req.Header.Set(k, v)
		}
	}
}

func populateTokenClaims(tok *OAuthToken) {
	if tok == nil {
		return
	}
	for _, rawJWT := range []string{tok.AccessToken, tok.IDToken} {
		claims := decodeJWTPayload(rawJWT)
		if claims == nil {
			continue
		}
		if authMap, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
			if tok.AccountID == "" {
				if id, ok := authMap["chatgpt_account_id"].(string); ok && strings.TrimSpace(id) != "" {
					tok.AccountID = strings.TrimSpace(id)
				}
			}
			if tok.OrgID == "" {
				if id, ok := authMap["chatgpt_account_id"].(string); ok && strings.TrimSpace(id) != "" {
					tok.OrgID = strings.TrimSpace(id)
				}
			}
		}
		if profMap, ok := claims["https://api.openai.com/profile"].(map[string]any); ok {
			if tok.Email == "" {
				if em, ok := profMap["email"].(string); ok && strings.TrimSpace(em) != "" {
					tok.Email = strings.TrimSpace(em)
				}
			}
		}
		if tok.Email == "" {
			if em, ok := claims["email"].(string); ok && strings.TrimSpace(em) != "" {
				tok.Email = strings.TrimSpace(em)
			}
		}
	}
	if tok.AccountLabel == "" && tok.Email != "" {
		tok.AccountLabel = tok.Email
	}
}

func decodeJWTPayload(jwt string) map[string]any {
	parts := strings.Split(strings.TrimSpace(jwt), ".")
	if len(parts) < 2 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil
	}
	return claims
}

func postOpenRouterKeyExchange(ctx context.Context, client *http.Client, tokenURL, code, verifier string) (OAuthToken, error) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	payload := map[string]string{
		"code":                  code,
		"code_verifier":         verifier,
		"code_challenge_method": "S256",
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return OAuthToken{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bytes.NewReader(rawBody))
	if err != nil {
		return OAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return OAuthToken{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OAuthToken{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("openrouter key exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return OAuthToken{}, err
	}
	if strings.TrimSpace(out.Key) == "" {
		return OAuthToken{}, errors.New("openrouter key exchange response missing key")
	}
	return OAuthToken{
		AccessToken: strings.TrimSpace(out.Key),
		TokenType:   "Bearer",
	}, nil
}

func postTokenJSONWithCode(ctx context.Context, client *http.Client, tokenURL string, payload map[string]any, userAgent string) (OAuthToken, error, string) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return OAuthToken{}, err, ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, bytes.NewReader(rawBody))
	if err != nil {
		return OAuthToken{}, err, ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(userAgent) != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	return doTokenRequest(client, req)
}

func postTokenForm(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (OAuthToken, error) {
	tok, err, _ := postTokenFormWithCode(ctx, client, tokenURL, form)
	return tok, err
}

func postTokenFormWithCode(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (OAuthToken, error, string) {
	return postTokenFormWithSpec(ctx, client, tokenURL, form, ProviderSpec{})
}

func postTokenFormWithSpec(ctx context.Context, client *http.Client, tokenURL string, form url.Values, spec ProviderSpec) (OAuthToken, error, string) {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, err, ""
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	applyProviderHeaders(req, spec)
	return doTokenRequest(client, req)
}

func doTokenRequest(client *http.Client, req *http.Request) (OAuthToken, error, string) {
	resp, err := client.Do(req)
	if err != nil {
		return OAuthToken{}, err, ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OAuthToken{}, err, ""
	}

	var raw struct {
		AccessToken      string `json:"access_token"`
		RefreshToken     string `json:"refresh_token"`
		IDToken          string `json:"id_token"`
		TokenType        string `json:"token_type"`
		Scope            string `json:"scope"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	_ = json.Unmarshal(body, &raw)

	if raw.Error != "" {
		desc := raw.ErrorDescription
		if desc == "" {
			desc = raw.Error
		}
		return OAuthToken{}, fmt.Errorf("oauth token error (%s): %s", raw.Error, desc), raw.Error
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OAuthToken{}, fmt.Errorf("oauth token HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body))), ""
	}
	if strings.TrimSpace(raw.AccessToken) == "" {
		return OAuthToken{}, errors.New("oauth token response missing access_token"), ""
	}
	tok := OAuthToken{
		AccessToken:  raw.AccessToken,
		RefreshToken: raw.RefreshToken,
		IDToken:      raw.IDToken,
		TokenType:    raw.TokenType,
		Scope:        raw.Scope,
	}
	if raw.ExpiresIn > 0 {
		tok.ExpiresAt = time.Now().UTC().Add(time.Duration(raw.ExpiresIn) * time.Second)
	}
	return tok, nil, ""
}

// OpenBrowser opens an http(s) URL in the user's default system browser.
func OpenBrowser(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("refusing to open non-http URL: %q", rawURL)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u.String())
	case "darwin":
		cmd = exec.Command("open", u.String())
	default:
		cmd = exec.Command("xdg-open", u.String())
	}
	return cmd.Start()
}
