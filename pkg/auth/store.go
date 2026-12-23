package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterNous/pkg/model"
)

const (
	// DefaultRefreshLead refreshes stored OAuth tokens proactively when they
	// expire within 5 minutes.
	DefaultRefreshLead = 5 * time.Minute

	envelopeVersion = 1
	hkdfInfo        = "asternous-auth-store-v1"
)

// Origin identifies which tier of the 5-tier credential cascade satisfied Resolve.
type Origin string

const (
	OriginNone    Origin = ""
	OriginRuntime Origin = "runtime"
	OriginOAuth   Origin = "oauth"
	OriginAPIKey  Origin = "api_key"
	OriginEnv     Origin = "env"
	OriginLocal   Origin = "local"
)

// Status tracks live validation state of a provider credential.
type Status string

const (
	StatusUnknown  Status = "unknown"
	StatusChecking Status = "checking"
	StatusValid    Status = "valid"
	StatusInvalid  Status = "invalid"
)

// OAuthToken holds OAuth / Device-Code tokens and optional account metadata.
type OAuthToken struct {
	AccessToken      string            `json:"access_token"`
	RefreshToken     string            `json:"refresh_token,omitempty"`
	IDToken          string            `json:"id_token,omitempty"`
	TokenType        string            `json:"token_type,omitempty"`
	Scope            string            `json:"scope,omitempty"`
	ExpiresAt        time.Time         `json:"expires_at,omitempty"`
	RefreshExpiresAt time.Time         `json:"refresh_expires_at,omitempty"`
	AccountID        string            `json:"account_id,omitempty"`
	Email            string            `json:"email,omitempty"`
	AccountLabel     string            `json:"account_label,omitempty"`
	OrgID            string            `json:"org_id,omitempty"`
	Extra            map[string]string `json:"extra,omitempty"`
}

// NeedsRefresh reports whether tok has an expiry within lead of now and a
// refresh token is available.
func (t OAuthToken) NeedsRefresh(now time.Time, lead time.Duration) bool {
	if t.RefreshToken == "" || t.ExpiresAt.IsZero() {
		return false
	}
	if lead <= 0 {
		lead = DefaultRefreshLead
	}
	return !now.Add(lead).Before(t.ExpiresAt)
}

// Credential represents a resolved or persisted provider credential.
type Credential struct {
	ProviderID   string            `json:"provider_id"`
	Kind         string            `json:"kind"` // "oauth" | "api_key" | "custom" | "local"
	APIKey       string            `json:"api_key,omitempty"`
	OAuth        *OAuthToken       `json:"oauth,omitempty"`
	BaseURL      string            `json:"base_url,omitempty"`
	Dialect      model.Dialect     `json:"dialect,omitempty"`
	ModelID      string            `json:"model_id,omitempty"`
	Label        string            `json:"label,omitempty"`
	ExtraHeaders map[string]string `json:"extra_headers,omitempty"`
	Origin       Origin            `json:"origin,omitempty"`
	OriginDetail string            `json:"origin_detail,omitempty"`
	Status       Status            `json:"status,omitempty"`
	StatusDetail string            `json:"status_detail,omitempty"`
	UpdatedAt    time.Time         `json:"updated_at,omitempty"`
}

// Token returns the effective bearer/API secret without logging or mutating it.
func (c Credential) Token() string {
	if c.OAuth != nil && strings.TrimSpace(c.OAuth.AccessToken) != "" {
		return strings.TrimSpace(c.OAuth.AccessToken)
	}
	return strings.TrimSpace(c.APIKey)
}

// ConfiguredProvider is a secret-safe summary returned by ListConfigured().
type ConfiguredProvider struct {
	ProviderID   string        `json:"provider_id"`
	Name         string        `json:"name"`
	Kind         string        `json:"kind"`
	Origin       Origin        `json:"origin"`
	OriginDetail string        `json:"origin_detail"`
	Status       Status        `json:"status"`
	StatusDetail string        `json:"status_detail,omitempty"`
	BaseURL      string        `json:"base_url,omitempty"`
	Dialect      model.Dialect `json:"dialect,omitempty"`
	ModelID      string        `json:"model_id,omitempty"`
	Label        string        `json:"label,omitempty"`
	MaskedKey    string        `json:"masked_key,omitempty"`
	ExpiresAt    time.Time     `json:"expires_at,omitempty"`
	UpdatedAt    time.Time     `json:"updated_at,omitempty"`
}

type encryptedEnvelope struct {
	Version    int    `json:"version"`
	Cipher     string `json:"cipher"`
	KDF        string `json:"kdf"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	UpdatedAt  string `json:"updated_at"`
}

type persistedData struct {
	Credentials map[string]Credential `json:"credentials"`
}

type statusEntry struct {
	status Status
	detail string
}

type refreshFlight struct {
	done chan struct{}
	tok  *OAuthToken
	err  error
}

// Store persists encrypted provider credentials to disk (AES-256-GCM +
// HKDF-SHA256) and resolves credentials via the 5-tier precedence cascade:
//
//  1. Runtime in-memory override
//  2. Stored OAuth credential (with single-flight auto-refresh, lead=5m)
//  3. Stored API key / custom credential
//  4. Environment variables (all 18+ provider env vars)
//  5. Local keyless runtime (Ollama / LM Studio)
type Store struct {
	path string

	mu          sync.Mutex
	runtime     map[string]Credential
	persisted   map[string]Credential
	statuses    map[string]statusEntry
	inflight    map[string]*refreshFlight
	refreshLead time.Duration
	now         func() time.Time
	getenv      func(string) string
	seedFn      func() []byte

	// RefreshFunc performs an OAuth token refresh; defaults to RefreshOAuthToken.
	RefreshFunc func(ctx context.Context, spec ProviderSpec, tok OAuthToken) (*OAuthToken, error)
}

// DefaultStorePath returns ~/.asterlab/auth.enc.json (falling back to current
// directory only if UserHomeDir fails).
func DefaultStorePath() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(".asterlab", "auth.enc.json")
	}
	return filepath.Join(home, ".asterlab", "auth.enc.json")
}

// OpenDefaultStore opens the encrypted credential store at DefaultStorePath().
func OpenDefaultStore() (*Store, error) {
	return OpenStore(DefaultStorePath())
}

// OpenStore opens (or initializes) an encrypted credential store at path.
// If path is empty, DefaultStorePath() is used.
func OpenStore(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		path = DefaultStorePath()
	}
	s := &Store{
		path:        path,
		runtime:     make(map[string]Credential),
		persisted:   make(map[string]Credential),
		statuses:    make(map[string]statusEntry),
		inflight:    make(map[string]*refreshFlight),
		refreshLead: DefaultRefreshLead,
		now:         time.Now,
		getenv:      os.Getenv,
		seedFn:      defaultMachineSeed,
		RefreshFunc: RefreshOAuthToken,
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Path returns the encrypted store file path.
func (s *Store) Path() string {
	return s.path
}

// SetRefreshLead customizes the proactive OAuth refresh window (default 5m).
func (s *Store) SetRefreshLead(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 {
		s.refreshLead = d
	}
}

func defaultMachineSeed() []byte {
	host, _ := os.Hostname()
	uname := ""
	uid := ""
	if u, err := user.Current(); err == nil && u != nil {
		uname = u.Username
		uid = u.Uid
	}
	extra := os.Getenv("ASTERLAB_AUTH_SEED")
	raw := strings.Join([]string{
		"asterlab-asternous-auth-v1",
		runtime.GOOS,
		runtime.GOARCH,
		strings.TrimSpace(host),
		strings.TrimSpace(uname),
		strings.TrimSpace(uid),
		extra,
	}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func deriveAESKey(seed, salt []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, seed, salt, hkdfInfo, 32)
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("auth store read %s: %w", s.path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var env encryptedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("auth store envelope parse: %w", err)
	}
	if env.Version != envelopeVersion || env.Cipher != "AES-256-GCM" {
		return fmt.Errorf("auth store unsupported format: v=%d cipher=%q", env.Version, env.Cipher)
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil {
		return fmt.Errorf("auth store decode salt: %w", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return fmt.Errorf("auth store decode nonce: %w", err)
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return fmt.Errorf("auth store decode ciphertext: %w", err)
	}
	seed := defaultMachineSeed()
	if s.seedFn != nil {
		seed = s.seedFn()
	}
	key, err := deriveAESKey(seed, salt)
	if err != nil {
		return fmt.Errorf("auth store derive key: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("auth store aes: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("auth store gcm: %w", err)
	}
	if len(nonce) != gcm.NonceSize() {
		return fmt.Errorf("auth store invalid nonce size: %d", len(nonce))
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(hkdfInfo))
	if err != nil {
		return fmt.Errorf("auth store decrypt failed: %w", err)
	}
	var data persistedData
	if err := json.Unmarshal(plain, &data); err != nil {
		return fmt.Errorf("auth store payload parse: %w", err)
	}
	if data.Credentials == nil {
		data.Credentials = make(map[string]Credential)
	}
	s.persisted = data.Credentials
	return nil
}

func (s *Store) saveLocked() error {
	payload, err := json.Marshal(persistedData{Credentials: s.persisted})
	if err != nil {
		return err
	}
	salt := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	seed := defaultMachineSeed()
	if s.seedFn != nil {
		seed = s.seedFn()
	}
	key, err := deriveAESKey(seed, salt)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	ct := gcm.Seal(nil, nonce, payload, []byte(hkdfInfo))
	env := encryptedEnvelope{
		Version:    envelopeVersion,
		Cipher:     "AES-256-GCM",
		KDF:        "HKDF-SHA256",
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
		UpdatedAt:  s.now().UTC().Format(time.RFC3339),
	}
	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(s.path, 0o600)
	return nil
}

func normID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func cloneCredential(c Credential) Credential {
	cp := c
	if c.ExtraHeaders != nil {
		cp.ExtraHeaders = make(map[string]string, len(c.ExtraHeaders))
		for k, v := range c.ExtraHeaders {
			cp.ExtraHeaders[k] = v
		}
	}
	if c.OAuth != nil {
		ot := *c.OAuth
		if c.OAuth.Extra != nil {
			ot.Extra = make(map[string]string, len(c.OAuth.Extra))
			for k, v := range c.OAuth.Extra {
				ot.Extra[k] = v
			}
		}
		cp.OAuth = &ot
	}
	return cp
}

func populateCredentialExtras(c *Credential, spec ProviderSpec) {
	if c == nil {
		return
	}
	setHeaderIfEmpty := func(k, v string) {
		if strings.TrimSpace(v) == "" {
			return
		}
		if c.ExtraHeaders == nil {
			c.ExtraHeaders = make(map[string]string)
		}
		if strings.TrimSpace(c.ExtraHeaders[k]) == "" {
			c.ExtraHeaders[k] = v
		}
	}

	switch strings.ToLower(strings.TrimSpace(c.ProviderID)) {
	case "openai-codex":
		if c.OAuth != nil {
			if c.OAuth.AccountID == "" || c.OAuth.Email == "" {
				populateTokenClaims(c.OAuth)
			}
			setHeaderIfEmpty("chatgpt-account-id", c.OAuth.AccountID)
		}
	case "anthropic-oauth":
		setHeaderIfEmpty("X-Anthropic-Auth-Mode", "bearer")
		setHeaderIfEmpty("anthropic-beta", "oauth-2025-04-20,claude-code-20250219")
	case "github-copilot":
		setHeaderIfEmpty("Editor-Version", "vscode/1.99.0")
		setHeaderIfEmpty("Copilot-Integration-Id", "vscode-chat")
		setHeaderIfEmpty("Openai-Intent", "conversation-panel")
		if c.OAuth != nil && c.OAuth.Extra != nil {
			if ep := strings.TrimSpace(c.OAuth.Extra["api_endpoint"]); ep != "" {
				if c.BaseURL == "" || c.BaseURL == spec.DefaultBaseURL {
					c.BaseURL = ep
				}
			}
		}
	case "kimi-code":
		for k, v := range KimiDeviceHeaders() {
			setHeaderIfEmpty(k, v)
		}
	}
}

// SetRuntimeOverride installs a tier-1 in-memory credential override for a
// provider (never written to disk).
func (s *Store) SetRuntimeOverride(cred Credential) {
	pid := normID(cred.ProviderID)
	if pid == "" {
		return
	}
	cred.ProviderID = pid
	cred.Origin = OriginRuntime
	if cred.OriginDetail == "" {
		cred.OriginDetail = "runtime"
	}
	if cred.UpdatedAt.IsZero() {
		cred.UpdatedAt = s.now().UTC()
	}
	s.mu.Lock()
	s.runtime[pid] = cloneCredential(cred)
	s.mu.Unlock()
}

// ClearRuntimeOverride removes any tier-1 runtime override for providerID.
func (s *Store) ClearRuntimeOverride(providerID string) {
	s.mu.Lock()
	delete(s.runtime, normID(providerID))
	s.mu.Unlock()
}

// SaveAPIKey encrypts and persists an API key credential for providerID.
func (s *Store) SaveAPIKey(providerID, apiKey, label string) error {
	pid := normID(providerID)
	if pid == "" {
		return errors.New("providerID is required")
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return errors.New("apiKey is required")
	}
	spec, hasSpec := LookupProvider(pid)
	cred := Credential{
		ProviderID:   pid,
		Kind:         "api_key",
		APIKey:       apiKey,
		Label:        strings.TrimSpace(label),
		Origin:       OriginAPIKey,
		OriginDetail: "api_key",
		UpdatedAt:    s.now().UTC(),
	}
	if hasSpec {
		cred.BaseURL = spec.DefaultBaseURL
		cred.Dialect = spec.Dialect
		cred.ModelID = spec.DefaultModel
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.persisted[pid] = cred
	s.statuses[pid] = statusEntry{status: StatusUnknown}
	return s.saveLocked()
}

// SaveOAuth encrypts and persists an OAuth / Device-Code credential.
func (s *Store) SaveOAuth(providerID string, tok OAuthToken, baseURL string, dialect model.Dialect, modelID string) error {
	pid := normID(providerID)
	if pid == "" {
		return errors.New("providerID is required")
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return errors.New("oauth access_token is required")
	}
	spec, hasSpec := LookupProvider(pid)
	if baseURL == "" && hasSpec {
		baseURL = spec.DefaultBaseURL
	}
	if dialect == "" && hasSpec {
		dialect = spec.Dialect
	}
	if modelID == "" && hasSpec {
		modelID = spec.DefaultModel
	}
	ot := tok
	if tok.Extra != nil {
		ot.Extra = make(map[string]string, len(tok.Extra))
		for k, v := range tok.Extra {
			ot.Extra[k] = v
		}
	}
	populateTokenClaims(&ot)
	label := strings.TrimSpace(ot.AccountLabel)
	if label == "" {
		label = strings.TrimSpace(ot.Email)
	}
	cred := Credential{
		ProviderID:   pid,
		Kind:         "oauth",
		OAuth:        &ot,
		BaseURL:      strings.TrimSpace(baseURL),
		Dialect:      dialect,
		ModelID:      strings.TrimSpace(modelID),
		Label:        label,
		Origin:       OriginOAuth,
		OriginDetail: "oauth",
		UpdatedAt:    s.now().UTC(),
	}
	if hasSpec {
		populateCredentialExtras(&cred, spec)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.persisted[pid] = cred
	s.statuses[pid] = statusEntry{status: StatusUnknown}
	return s.saveLocked()
}

// SaveCustom encrypts and persists a custom OpenAI/Anthropic/Gemini-compatible
// endpoint configuration (optional apiKey for local/private gateways).
func (s *Store) SaveCustom(providerID, baseURL string, dialect model.Dialect, modelID, apiKey, label string) error {
	pid := normID(providerID)
	if pid == "" {
		pid = "custom"
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return errors.New("baseURL is required")
	}
	if dialect == "" {
		dialect = model.DialectOpenAI
	}
	cred := Credential{
		ProviderID:   pid,
		Kind:         "custom",
		APIKey:       strings.TrimSpace(apiKey),
		BaseURL:      baseURL,
		Dialect:      dialect,
		ModelID:      strings.TrimSpace(modelID),
		Label:        strings.TrimSpace(label),
		Origin:       OriginAPIKey,
		OriginDetail: "custom",
		UpdatedAt:    s.now().UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.persisted[pid] = cred
	s.statuses[pid] = statusEntry{status: StatusUnknown}
	return s.saveLocked()
}

// Delete removes stored credentials and any runtime override for providerID.
func (s *Store) Delete(providerID string) error {
	pid := normID(providerID)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.runtime, pid)
	delete(s.persisted, pid)
	delete(s.statuses, pid)
	return s.saveLocked()
}

// SetStatus records validation status for providerID.
func (s *Store) SetStatus(providerID string, status Status, detail string) {
	pid := normID(providerID)
	s.mu.Lock()
	s.statuses[pid] = statusEntry{status: status, detail: detail}
	s.mu.Unlock()
}

// StatusOf returns the latest recorded validation status for providerID.
func (s *Store) StatusOf(providerID string) (Status, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.statuses[normID(providerID)]
	if !ok || st.status == "" {
		return StatusUnknown, ""
	}
	return st.status, st.detail
}

// Has reports whether providerID can be resolved from any tier (1-5).
func (s *Store) Has(providerID string) bool {
	pid := normID(providerID)
	if pid == "" {
		return false
	}
	s.mu.Lock()
	_, inRT := s.runtime[pid]
	_, inStore := s.persisted[pid]
	getenv := s.getenv
	s.mu.Unlock()
	if inRT || inStore {
		return true
	}
	if _, val := lookupEnvForProvider(pid, getenv); val != "" {
		return true
	}
	if spec, ok := LookupProvider(pid); ok && spec.AuthKind == AuthLocal {
		return true
	}
	return false
}

func lookupEnvForProvider(pid string, getenv func(string) string) (string, string) {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, k := range EnvVarsForProvider(pid) {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return k, v
		}
	}
	return "", ""
}

func (s *Store) attachStatusLocked(c *Credential) {
	if st, ok := s.statuses[c.ProviderID]; ok && st.status != "" {
		c.Status = st.status
		c.StatusDetail = st.detail
	} else {
		c.Status = StatusUnknown
	}
}

// Resolve resolves credentials for providerID using the strict 5-tier cascade:
//  1. Runtime in-memory override
//  2. Stored OAuth credential (with single-flight auto-refresh within 5m lead)
//  3. Stored API key / custom credential
//  4. Environment variables (all 18+ provider env vars)
//  5. Local keyless runtime (Ollama / LM Studio)
func (s *Store) Resolve(ctx context.Context, providerID string) (Credential, bool) {
	pid := normID(providerID)
	if pid == "" {
		return Credential{}, false
	}
	spec, hasSpec := LookupProvider(pid)

	// Tier 1: Runtime override
	s.mu.Lock()
	if rt, ok := s.runtime[pid]; ok {
		cp := cloneCredential(rt)
		cp.Origin = OriginRuntime
		if cp.OriginDetail == "" {
			cp.OriginDetail = "runtime"
		}
		if hasSpec {
			if cp.BaseURL == "" {
				cp.BaseURL = spec.DefaultBaseURL
			}
			if cp.Dialect == "" {
				cp.Dialect = spec.Dialect
			}
			if cp.ModelID == "" {
				cp.ModelID = spec.DefaultModel
			}
			populateCredentialExtras(&cp, spec)
		}
		s.attachStatusLocked(&cp)
		s.mu.Unlock()
		return cp, true
	}

	stored, hasStored := s.persisted[pid]
	if hasStored {
		stored = cloneCredential(stored)
		s.attachStatusLocked(&stored)
	}
	lead := s.refreshLead
	if hasSpec && spec.RefreshLeadSeconds > 0 {
		lead = time.Duration(spec.RefreshLeadSeconds) * time.Second
	}
	now := s.now()
	getenv := s.getenv
	s.mu.Unlock()

	// Tier 2: Stored OAuth (single-flight refresh if within refreshLead)
	if hasStored && stored.Kind == "oauth" && stored.OAuth != nil {
		stored.Origin = OriginOAuth
		if stored.OriginDetail == "" {
			stored.OriginDetail = "oauth"
		}
		if stored.OAuth.NeedsRefresh(now, lead) {
			if refreshed, err := s.refreshSingleFlight(ctx, pid, spec, *stored.OAuth); err == nil && refreshed != nil {
				stored.OAuth = refreshed
				stored.UpdatedAt = s.now().UTC()
			}
		}
		if hasSpec {
			if stored.BaseURL == "" {
				stored.BaseURL = spec.DefaultBaseURL
			}
			if stored.Dialect == "" {
				stored.Dialect = spec.Dialect
			}
			if stored.ModelID == "" {
				stored.ModelID = spec.DefaultModel
			}
			populateCredentialExtras(&stored, spec)
		}
		return stored, true
	}

	// Tier 3: Stored API key / custom credential
	if hasStored && (stored.Kind == "api_key" || stored.Kind == "custom") {
		stored.Origin = OriginAPIKey
		if stored.OriginDetail == "" {
			stored.OriginDetail = stored.Kind
		}
		if hasSpec {
			if stored.BaseURL == "" {
				stored.BaseURL = spec.DefaultBaseURL
			}
			if stored.Dialect == "" {
				stored.Dialect = spec.Dialect
			}
			if stored.ModelID == "" {
				stored.ModelID = spec.DefaultModel
			}
			populateCredentialExtras(&stored, spec)
		}
		return stored, true
	}

	// Tier 4: Environment variables (all 18+ provider env vars)
	if envName, envVal := lookupEnvForProvider(pid, getenv); envVal != "" {
		cred := Credential{
			ProviderID:   pid,
			Kind:         "api_key",
			APIKey:       envVal,
			Origin:       OriginEnv,
			OriginDetail: "env: " + envName,
			Status:       StatusUnknown,
		}
		if hasSpec {
			cred.BaseURL = spec.DefaultBaseURL
			cred.Dialect = spec.Dialect
			cred.ModelID = spec.DefaultModel
			populateCredentialExtras(&cred, spec)
		}
		s.mu.Lock()
		s.attachStatusLocked(&cred)
		s.mu.Unlock()
		return cred, true
	}

	// Tier 5: Local keyless runtime (Ollama / LM Studio)
	if hasSpec && spec.AuthKind == AuthLocal {
		cred := Credential{
			ProviderID:   pid,
			Kind:         "local",
			BaseURL:      spec.DefaultBaseURL,
			Dialect:      spec.Dialect,
			ModelID:      spec.DefaultModel,
			Origin:       OriginLocal,
			OriginDetail: "local: " + spec.DefaultBaseURL,
			Status:       StatusUnknown,
		}
		s.mu.Lock()
		s.attachStatusLocked(&cred)
		s.mu.Unlock()
		return cred, true
	}

	return Credential{}, false
}

// ResolveFirstAvailable resolves preferredID if available, otherwise returns
// the first configured non-local provider in catalog order, falling back to
// local keyless only if nothing else is configured.
func (s *Store) ResolveFirstAvailable(ctx context.Context, preferredID string) (Credential, bool) {
	if preferredID != "" {
		if c, ok := s.Resolve(ctx, preferredID); ok {
			return c, true
		}
	}
	for _, spec := range Catalog() {
		if spec.AuthKind == AuthLocal {
			continue
		}
		if c, ok := s.Resolve(ctx, spec.ID); ok {
			return c, true
		}
	}
	for _, spec := range Catalog() {
		if spec.AuthKind == AuthLocal {
			if c, ok := s.Resolve(ctx, spec.ID); ok {
				return c, true
			}
		}
	}
	return Credential{}, false
}

func (s *Store) refreshSingleFlight(ctx context.Context, pid string, spec ProviderSpec, tok OAuthToken) (*OAuthToken, error) {
	s.mu.Lock()
	if f, ok := s.inflight[pid]; ok {
		s.mu.Unlock()
		select {
		case <-f.done:
			if f.tok == nil {
				return nil, f.err
			}
			cp := *f.tok
			return &cp, f.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f := &refreshFlight{done: make(chan struct{})}
	s.inflight[pid] = f
	fn := s.RefreshFunc
	s.mu.Unlock()

	var next *OAuthToken
	var err error
	if fn == nil {
		err = errors.New("no oauth refresh handler configured")
	} else {
		next, err = fn(ctx, spec, tok)
	}
	if err == nil && next != nil {
		// Preserve metadata & previous refresh token if server omitted rotation.
		if next.RefreshToken == "" {
			next.RefreshToken = tok.RefreshToken
		}
		if next.AccountID == "" {
			next.AccountID = tok.AccountID
		}
		if next.Email == "" {
			next.Email = tok.Email
		}
		if next.AccountLabel == "" {
			next.AccountLabel = tok.AccountLabel
		}
		if next.OrgID == "" {
			next.OrgID = tok.OrgID
		}
		if len(tok.Extra) > 0 {
			if next.Extra == nil {
				next.Extra = make(map[string]string, len(tok.Extra))
			}
			for k, v := range tok.Extra {
				if _, exists := next.Extra[k]; !exists {
					next.Extra[k] = v
				}
			}
		}
		populateTokenClaims(next)
		s.mu.Lock()
		if cur, ok := s.persisted[pid]; ok && cur.Kind == "oauth" {
			ot := *next
			cur.OAuth = &ot
			cur.UpdatedAt = s.now().UTC()
			if hasEP := ot.Extra["api_endpoint"]; hasEP != "" && pid == "github-copilot" {
				cur.BaseURL = hasEP
			}
			s.persisted[pid] = cur
			_ = s.saveLocked()
		}
		s.mu.Unlock()
	}

	f.tok = next
	f.err = err
	close(f.done)

	s.mu.Lock()
	delete(s.inflight, pid)
	s.mu.Unlock()

	if next == nil {
		return nil, err
	}
	cp := *next
	return &cp, err
}

// ListConfigured returns secret-safe summaries of every provider that is
// currently configured via runtime override, encrypted store, or env vars.
func (s *Store) ListConfigured() []ConfiguredProvider {
	s.mu.Lock()
	ids := make(map[string]bool)
	for id := range s.runtime {
		ids[id] = true
	}
	for id := range s.persisted {
		ids[id] = true
	}
	getenv := s.getenv
	s.mu.Unlock()

	for _, spec := range Catalog() {
		if _, val := lookupEnvForProvider(spec.ID, getenv); val != "" {
			ids[spec.ID] = true
		}
	}
	if _, val := lookupEnvForProvider("exa", getenv); val != "" {
		ids["exa"] = true
	}

	out := make([]ConfiguredProvider, 0, len(ids))
	for id := range ids {
		cred, ok := s.Resolve(context.Background(), id)
		if !ok {
			continue
		}
		name := id
		if spec, found := LookupProvider(id); found {
			name = spec.Name
		} else if id == "exa" {
			name = "Exa 网页检索"
		}
		cp := ConfiguredProvider{
			ProviderID:   id,
			Name:         name,
			Kind:         cred.Kind,
			Origin:       cred.Origin,
			OriginDetail: cred.OriginDetail,
			Status:       cred.Status,
			StatusDetail: cred.StatusDetail,
			BaseURL:      cred.BaseURL,
			Dialect:      cred.Dialect,
			ModelID:      cred.ModelID,
			Label:        cred.Label,
			MaskedKey:    MaskKey(cred.Token()),
			UpdatedAt:    cred.UpdatedAt,
		}
		if cred.OAuth != nil {
			cp.ExpiresAt = cred.OAuth.ExpiresAt
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool {
		si, oki := LookupProvider(out[i].ProviderID)
		sj, okj := LookupProvider(out[j].ProviderID)
		if oki && okj {
			return si.Order < sj.Order
		}
		if oki != okj {
			return oki
		}
		return out[i].ProviderID < out[j].ProviderID
	})
	return out
}

// MaskKey produces a safe display preview (e.g. "sk-a••••9x2f") without ever
// exposing the middle or full secret.
func MaskKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "••••••••"
	}
	return key[:4] + "••••" + key[len(key)-4:]
}
