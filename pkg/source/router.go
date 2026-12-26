// Package source provides a unified Router that resolves scientific URIs
// (vault://, asset://, source://ref-xxx, source://search/*, doi://, pmid://,
// pmc://, rrid://, pubchem://, https://) into a common SourceRecord envelope.
//
// Standard library only. Large records spill to SpillDir (or stay in memory)
// and are returned truncated with a source://ref-xxx handle that can be
// re-read by section or byte range. The default HTTP client is SSRF-hardened;
// an explicitly injected HTTPClient is used as-is (caller's responsibility).
package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultUserAgent      = "AsterLab-Research/0.1 (mailto:research@asterlab.party)"
	DefaultEmail          = "research@asterlab.party"
	MinPDFBytes           = 10 * 1024
	DefaultExcerpt        = 1200
	DefaultSpillThreshold = 12 * 1024
	maxFetchBytes         = 16 << 20
	defaultHTTPTimeout    = 20 * time.Second
)

const (
	defaultCrossrefBase  = "https://api.crossref.org/works"
	defaultOpenAlexBase  = "https://api.openalex.org/works"
	defaultPubMedBase    = "https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi"
	defaultEuropePMCBase = "https://www.ebi.ac.uk/europepmc/webservices/rest"
	defaultSciCrunchBase   = "https://scicrunch.org/resolver"
	defaultPubChemBase     = "https://pubchem.ncbi.nlm.nih.gov/rest/pug/compound/name"
	defaultCellosaurusBase = "https://api.cellosaurus.org/search/cell-line"
	defaultAddgeneBase     = "https://www.addgene.org"
	defaultCSTBase         = "https://www.cellsignal.com"
	defaultIDConvBase      = "https://www.ncbi.nlm.nih.gov/pmc/utils/idconv/v1.0"
	defaultWebSearchBase = "https://html.duckduckgo.com/html"
)

// TrustLevel marks whether content originates from the authoritative local
// Vault or from an untrusted external source.
type TrustLevel string

const (
	TrustAuthoritativeLocal TrustLevel = "authoritative_local"
	TrustUntrustedExternal  TrustLevel = "untrusted_external"
)

// Section is one navigable section inside a SourceRecord (e.g. JATS Methods).
type Section struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
	ByteLen int    `json:"byte_len"`
}

// Metadata carries structured bibliographic flags. Extra holds
// handler-specific fields (hits, formula, cid, content_type, ...).
type Metadata struct {
	DOI          string         `json:"doi,omitempty"`
	PMID         string         `json:"pmid,omitempty"`
	PMCID        string         `json:"pmcid,omitempty"`
	Retracted    bool           `json:"retracted,omitempty"`
	PeerReviewed bool           `json:"peer_reviewed,omitempty"`
	TitleMatch   bool           `json:"title_match,omitempty"`
	IsPreprint   bool           `json:"is_preprint,omitempty"`
	Extra        map[string]any `json:"extra,omitempty"`
}

// SourceRecord is the unified envelope returned by Router.Read.
// FullText holds the full payload for small records, the requested slice for
// paginated reads, and is empty on truncated (spilled) returns; use
// Read(SourceID, ...) to page through spilled content.
type SourceRecord struct {
	SourceID  string     `json:"source_id"`
	URI       string     `json:"uri"`
	Kind      string     `json:"kind"`
	Trust     TrustLevel `json:"trust"`
	FetchedAt string     `json:"fetched_at"`
	SHA256    string     `json:"sha256"`
	Title     string     `json:"title"`
	Metadata  Metadata   `json:"metadata,omitempty"`
	Sections  []Section  `json:"sections,omitempty"`
	Excerpt   string     `json:"excerpt"`
	FullText  string     `json:"-"`
	Content   string     `json:"content,omitempty"`
	ByteLen   int        `json:"byte_len"`
	Truncated bool       `json:"truncated"`

	rawHash []byte // binary payload (PDF) used for SHA256/ByteLen when set
	rawLen  int
}

// ReadOptions optionally pages a record or supplies a structured search query
// so callers never hand-encode URLs. Offset/Limit are byte offsets applied to
// the full text, or to the named section when Section is set. Limit <= 0
// means "to the end".
type ReadOptions struct {
	Section string
	Offset  int
	Limit   int
	Query   string
}

func (o ReadOptions) paginated() bool {
	return o.Section != "" || o.Offset > 0 || o.Limit > 0
}

// HTMLExtractor extracts (title, text) from a web page. When nil on
// RouterConfig, DefaultHTMLExtract (stdlib tag stripping) is used.
type HTMLExtractor func(htmlBytes []byte, pageURL string) (title, text string, err error)

// RouterConfig configures a Router. Zero-valued endpoint bases fall back to
// the production defaults; bases may be overridden (e.g. httptest servers).
type RouterConfig struct {
	VaultRoot           string
	SpillDir            string
	SpillThresholdBytes int // <=0 means DefaultSpillThreshold
	HTTPClient          *http.Client
	HTMLExtractor       HTMLExtractor
	PDFParser           PDFParser
	SearchProvider      SearchProvider
	ExaAPIKey           string
	ExaBaseURL          string
	PDFVisionFallback   func(ctx context.Context, raw []byte, uri string) (string, error)
	ReagentLookup       *ReagentLookupService
	// AllowPrivateIPs disables SSRF blocking and uses a plain transport.
	// Intended only for tests against local httptest servers.
	AllowPrivateIPs bool
	UserAgent       string
	Email           string
	ToolName        string

	CrossrefBase  string
	OpenAlexBase  string
	PubMedBase    string
	EuropePMCBase string
	SciCrunchBase   string
	PubChemBase     string
	CellosaurusBase string
	AddgeneBase     string
	CSTBase         string
	IDConvBase      string
	WebSearchBase string
}

// Router resolves URIs into SourceRecords. Safe for concurrent use.
type Router struct {
	Config RouterConfig

	mu            sync.Mutex
	byID          map[string]*SourceRecord
	seq           int
	searchN       int
	plainClient   *http.Client
	ssrfClient    *http.Client
	reagentLookup *ReagentLookupService
}

// NewRouter builds a Router from cfg.
func NewRouter(cfg RouterConfig) *Router {
	r := &Router{
		Config:        cfg,
		byID:          map[string]*SourceRecord{},
		reagentLookup: cfg.ReagentLookup,
	}
	return r
}

// SetReagentLookup attaches (or clears) the shared ReagentLookupService used by
// reagent:// reads so the Harness shares cache, host rate limits, and offline mode.
func (r *Router) SetReagentLookup(svc *ReagentLookupService) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.reagentLookup = svc
	r.mu.Unlock()
}

// ReagentLookup returns the currently attached shared ReagentLookupService, if any.
func (r *Router) ReagentLookup() *ReagentLookupService {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reagentLookup
}

func (r *Router) threshold() int {
	if r.Config.SpillThresholdBytes > 0 {
		return r.Config.SpillThresholdBytes
	}
	return DefaultSpillThreshold
}

func (r *Router) userAgent() string {
	if r.Config.UserAgent != "" {
		return r.Config.UserAgent
	}
	return DefaultUserAgent
}

func (r *Router) email() string {
	if r.Config.Email != "" {
		return r.Config.Email
	}
	return DefaultEmail
}

func (r *Router) toolName() string {
	if r.Config.ToolName != "" {
		return r.Config.ToolName
	}
	return "AsterLabResearchProbe"
}

func baseOr(cfgValue, def string) string {
	if cfgValue != "" {
		return strings.TrimSuffix(cfgValue, "/")
	}
	return def
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

// --- SSRF hardening ---------------------------------------------------------

// IsBlockedIP reports whether ip is loopback, private (RFC1918/ULA),
// link-local, or unspecified.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// SSRFSafeHTTPClient builds an http.Client whose DialContext refuses any
// host resolving to a blocked IP.
func SSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy: nil, // never route through an env proxy around the dialer check
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if ip := net.ParseIP(host); ip != nil {
				if IsBlockedIP(ip) {
					return nil, fmt.Errorf("ssrf blocked: %s is a restricted IP %s", host, ip.String())
				}
				return dialer.DialContext(ctx, network, addr)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("ssrf blocked: %s resolved to no addresses", host)
			}
			for _, a := range ips {
				if IsBlockedIP(a.IP) {
					return nil, fmt.Errorf("ssrf blocked: %s resolved to restricted IP %s", host, a.IP.String())
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}

func isLoopbackHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// checkSSRFURL blocks web URLs whose host is (or resolves to) a restricted IP.
func checkSSRFURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return fmt.Errorf("ssrf blocked: %s is a restricted IP %s", host, ip.String())
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	for _, a := range ips {
		if IsBlockedIP(a.IP) {
			return fmt.Errorf("ssrf blocked: %s resolved to restricted IP %s", host, a.IP.String())
		}
	}
	return nil
}

// httpClientFor picks the client for a fetch. An injected client always wins.
// Otherwise loopback endpoint bases (operator-configured overrides, e.g.
// httptest servers) use a plain transport while everything else uses the
// SSRF-safe client; the https:// handler additionally pre-checks the host.
func (r *Router) httpClientFor(rawURL string) *http.Client {
	if r.Config.HTTPClient != nil {
		return r.Config.HTTPClient
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.plainClient == nil {
		r.plainClient = &http.Client{Timeout: defaultHTTPTimeout, Transport: &http.Transport{Proxy: nil}}
	}
	if r.ssrfClient == nil {
		r.ssrfClient = SSRFSafeHTTPClient(defaultHTTPTimeout)
	}
	if r.Config.AllowPrivateIPs || isLoopbackHost(rawURL) {
		return r.plainClient
	}
	return r.ssrfClient
}

func (r *Router) getBytes(ctx context.Context, rawURL, accept string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", r.userAgent())
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := r.httpClientFor(rawURL).Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBytes+1))
	if err != nil {
		return nil, "", resp.StatusCode, err
	}
	if len(body) > maxFetchBytes {
		return nil, "", resp.StatusCode, fmt.Errorf("response from %s exceeds %d bytes", rawURL, maxFetchBytes)
	}
	return body, resp.Header.Get("Content-Type"), resp.StatusCode, nil
}

// --- Read dispatch ----------------------------------------------------------

// Read resolves uri into a SourceRecord. opts is optional; when given, a
// single ReadOptions pages the result or supplies a search query.
func (r *Router) Read(ctx context.Context, rawURI string, opts ...ReadOptions) (*SourceRecord, error) {
	if r == nil {
		return nil, errors.New("[UNAVAILABLE] source router is not initialized")
	}
	var o ReadOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	rawURI = strings.TrimSpace(rawURI)
	if rawURI == "" {
		return nil, errors.New("empty URI")
	}
	if strings.HasPrefix(rawURI, "source://") {
		if kind, ok := searchKind(rawURI); ok {
			return r.handleSearch(ctx, kind, rawURI, o)
		}
		return r.readRef(rawURI, o)
	}
	if strings.HasPrefix(strings.ToLower(rawURI), "reagent://") {
		return r.readReagent(ctx, strings.TrimSpace(uriRest(rawURI)), o)
	}
	// Route scientific lookup schemes before url.Parse so spaces, colons,
	// and CJK characters (e.g. "pubchem://CCK-8 细胞活性验证" or
	// "cellosaurus://RAW 264.7") never fail host parsing.
	lowURI := strings.ToLower(rawURI)
	switch {
	case strings.HasPrefix(lowURI, "pubchem://"):
		return r.readPubChem(ctx, strings.Trim(uriRest(rawURI), "/"), o)
	case strings.HasPrefix(lowURI, "cellosaurus://"):
		return r.readCellosaurus(ctx, strings.Trim(uriRest(rawURI), "/"), o)
	case strings.HasPrefix(lowURI, "addgene://"):
		return r.readAddgene(ctx, strings.Trim(uriRest(rawURI), "/"), o)
	case strings.HasPrefix(lowURI, "rrid://"):
		return r.readRRID(ctx, strings.Trim(uriRest(rawURI), "/"), o)
	}

	u, err := url.Parse(rawURI)
	if err != nil {
		return nil, fmt.Errorf("invalid URI %q: %w", rawURI, err)
	}
	rest := uriRest(rawURI)
	switch strings.ToLower(u.Scheme) {
	case "vault", "asset":
		return r.readVault(ctx, rawURI, strings.ToLower(u.Scheme), rest, o)
	case "pmid":
		return r.readPMID(ctx, strings.Trim(rest, "/"), o)
	case "pmc":
		return r.readPMC(ctx, strings.Trim(rest, "/"), o)
	case "doi":
		return r.readDOI(ctx, strings.TrimSpace(rest), o)
	case "rrid":
		return r.readRRID(ctx, strings.Trim(rest, "/"), o)
	case "pubchem":
		return r.readPubChem(ctx, strings.Trim(rest, "/"), o)
	case "https", "http":
		return r.readWebURL(ctx, rawURI, o)
	default:
		return nil, fmt.Errorf(`[UNKNOWN_SCHEME] unsupported URI scheme %q | hint: call read("scheme://index") to list all supported URI schemes`, u.Scheme)
	}
}

// uriRest returns everything after "://" (or "" when absent).
func uriRest(rawURI string) string {
	if idx := strings.Index(rawURI, "://"); idx >= 0 {
		return rawURI[idx+3:]
	}
	return rawURI
}

func searchKind(uri string) (string, bool) {
	if !strings.HasPrefix(uri, "source://search/") {
		return "", false
	}
	rest := strings.TrimPrefix(uri, "source://search/")
	kind := rest
	for i, c := range rest {
		if c == '/' || c == '?' {
			kind = rest[:i]
			break
		}
	}
	switch kind {
	case "lit", "web", "vault":
		return kind, true
	}
	return "", false
}

// resolveQuery prefers the structured option over the ?q= parameter.
func resolveQuery(rawURI string, o ReadOptions) (string, error) {
	if strings.TrimSpace(o.Query) != "" {
		return strings.TrimSpace(o.Query), nil
	}
	u, err := url.Parse(rawURI)
	if err != nil {
		return "", err
	}
	q := strings.TrimSpace(u.Query().Get("q"))
	if q == "" {
		return "", fmt.Errorf("%s requires ?q=... or ReadOptions.Query", rawURI)
	}
	return q, nil
}

func (r *Router) handleSearch(ctx context.Context, kind, rawURI string, o ReadOptions) (*SourceRecord, error) {
	switch kind {
	case "lit":
		return r.handleLitSearch(ctx, rawURI, o)
	case "web":
		return r.handleWebSearch(ctx, rawURI, o)
	default:
		return r.handleVaultSearch(rawURI, o)
	}
}

// --- Vault ------------------------------------------------------------------

// resolveVaultPath maps a vault-relative path to an absolute path strictly
// inside VaultRoot, rejecting traversal and escaping symlinks.
func (r *Router) resolveVaultPath(rel string) (string, error) {
	if r == nil {
		return "", errors.New("vault: source router is not initialized")
	}
	root := r.Config.VaultRoot
	if root == "" {
		return "", errors.New("vault: VaultRoot is not configured")
	}
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", errors.New("vault: empty path")
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") || filepath.IsAbs(rel) ||
		(len(rel) >= 2 && rel[1] == ':') {
		return "", fmt.Errorf("vault: absolute path %q not allowed", rel)
	}
	// Reject any parent traversal segment (either separator) outright.
	probe := strings.ReplaceAll(rel, "\\", "/")
	for _, seg := range strings.Split(probe, "/") {
		if seg == ".." {
			return "", fmt.Errorf("vault: path traversal %q not allowed", rel)
		}
	}
	rootAbs, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("vault: %w", err)
	}
	target := filepath.Join(rootAbs, filepath.FromSlash(filepath.Clean("/" + probe)[1:]))
	targetAbs, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if targetAbs != rootAbs && !strings.HasPrefix(targetAbs, rootAbs+string(filepath.Separator)) {
		return "", fmt.Errorf("vault: path %q escapes VaultRoot", rel)
	}
	return targetAbs, nil
}

func (r *Router) readVault(ctx context.Context, rawURI, scheme, rest string, o ReadOptions) (*SourceRecord, error) {
	rel := rest
	if idx := strings.Index(rel, "?"); idx >= 0 {
		rel = rel[:idx]
	}
	if unesc, err := url.PathUnescape(rel); err == nil {
		rel = unesc
	}
	abs, err := r.resolveVaultPath(rel)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("vault: %q is a directory", rel)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	kind := "vault_doc"
	if scheme == "asset" {
		kind = "asset"
	}
	if strings.HasSuffix(strings.ToLower(rel), ".pdf") {
		rec := &SourceRecord{
			URI:       scheme + "://" + strings.TrimPrefix(rel, "/"),
			Kind:      kind,
			Trust:     TrustAuthoritativeLocal,
			FetchedAt: nowUTC(),
			Title:     filepath.Base(abs),
			Metadata:  Metadata{Extra: map[string]any{"path": rel}},
		}
		return r.finishPDF(ctx, rec, data, rec.URI, o)
	}
	rec := &SourceRecord{
		URI:       scheme + "://" + strings.TrimPrefix(rel, "/"),
		Kind:      kind,
		Trust:     TrustAuthoritativeLocal,
		FetchedAt: nowUTC(),
		Title:     filepath.Base(abs),
		Metadata:  Metadata{Extra: map[string]any{"path": rel}},
		FullText:  string(data),
	}
	return r.finish(rec, o)
}

func (r *Router) handleVaultSearch(rawURI string, o ReadOptions) (*SourceRecord, error) {
	q, err := resolveQuery(rawURI, o)
	if err != nil {
		return nil, err
	}
	if r.Config.VaultRoot == "" {
		return nil, errors.New("vault search: VaultRoot is not configured")
	}
	rootAbs, err := filepath.EvalSymlinks(r.Config.VaultRoot)
	if err != nil {
		return nil, err
	}
	lowerQ := strings.ToLower(q)
	var sections []Section
	var lines []string
	walkErr := filepath.Walk(rootAbs, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || len(sections) >= 20 {
			return nil
		}
		if info.Size() > 1<<20 {
			return nil
		}
		rel, rerr := filepath.Rel(rootAbs, path)
		if rerr != nil {
			return nil
		}
		// Re-run containment so symlinked files escaping the root (Walk
		// lists them without following) are skipped, not searched.
		if _, cerr := r.resolveVaultPath(filepath.ToSlash(rel)); cerr != nil {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		content := string(data)
		idx := strings.Index(strings.ToLower(content), lowerQ)
		if idx < 0 {
			return nil
		}
		start := idx - 120
		if start < 0 {
			start = 0
		}
		end := idx + len(q) + 120
		if end > len(content) {
			end = len(content)
		}
		snippet := strings.TrimSpace(content[start:end])
		relSlash := filepath.ToSlash(rel)
		sections = append(sections, Section{
			ID:      "hit_" + fmt.Sprint(len(sections)+1),
			Title:   relSlash,
			Content: snippet,
			ByteLen: len(snippet),
		})
		lines = append(lines, relSlash+": "+snippet)
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	rec := &SourceRecord{
		URI:       rawURI,
		Kind:      "search_results",
		Trust:     TrustAuthoritativeLocal,
		FetchedAt: nowUTC(),
		Title:     "Vault Search: " + q,
		Metadata: Metadata{Extra: map[string]any{
			"query": q,
			"count": len(sections),
		}},
		Sections: sections,
		FullText: strings.Join(lines, "\n"),
	}
	return r.finish(rec, o)
}

// --- Spill / store ----------------------------------------------------------

func cloneRecord(rec *SourceRecord) *SourceRecord {
	c := *rec
	if rec.Sections != nil {
		c.Sections = make([]Section, len(rec.Sections))
		copy(c.Sections, rec.Sections)
	}
	if rec.Metadata.Extra != nil {
		extra := make(map[string]any, len(rec.Metadata.Extra))
		for k, v := range rec.Metadata.Extra {
			extra[k] = v
		}
		c.Metadata.Extra = extra
	}
	return &c
}

func headersOnly(sections []Section) []Section {
	if sections == nil {
		return nil
	}
	out := make([]Section, len(sections))
	for i, s := range sections {
		s.Content = ""
		out[i] = s
	}
	return out
}

// finish assigns FetchedAt/SHA256/ByteLen/SourceID, stores the full record
// (spilling to disk when oversized), and returns the record shaped by opts:
// full for small records, a truncated envelope above the spill threshold, or
// the requested section/range slice when opts paginate.
func (r *Router) finish(rec *SourceRecord, o ReadOptions) (*SourceRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byID == nil {
		r.byID = map[string]*SourceRecord{}
	}
	if rec.FetchedAt == "" {
		rec.FetchedAt = nowUTC()
	}
	if rec.rawHash != nil {
		sum := sha256.Sum256(rec.rawHash)
		rec.SHA256 = hex.EncodeToString(sum[:])
		rec.ByteLen = rec.rawLen
	} else {
		sum := sha256.Sum256([]byte(rec.FullText))
		rec.SHA256 = hex.EncodeToString(sum[:])
		if rec.ByteLen == 0 {
			rec.ByteLen = len(rec.FullText)
		}
	}
	if rec.Excerpt == "" {
		rec.Excerpt = truncateRunes(rec.FullText, DefaultExcerpt)
	}
	if rec.SourceID == "" {
		if strings.HasPrefix(rec.URI, "source://search/") {
			r.searchN++
			rec.SourceID = fmt.Sprintf("source://s-%03d", r.searchN)
		} else {
			r.seq++
			rec.SourceID = fmt.Sprintf("source://ref-%03d", r.seq)
		}
	}
	stored := cloneRecord(rec)
	r.byID[stored.SourceID] = stored

	needSpill := stored.ByteLen > r.threshold()
	spilled := false
	if needSpill && r.Config.SpillDir != "" {
		if err := r.writeSpill(stored); err == nil {
			spilled = true
		}
		// On spill-write failure keep the full record in memory only.
	}
	if spilled {
		env := cloneRecord(stored)
		env.FullText = ""
		env.Sections = headersOnly(stored.Sections)
		env.rawHash = nil
		r.byID[stored.SourceID] = env
	}

	if o.paginated() {
		return applyOptions(stored, o)
	}
	if needSpill {
		out := cloneRecord(stored)
		out.FullText = ""
		out.Content = ""
		out.Sections = headersOnly(stored.Sections)
		if out.Excerpt == "" {
			out.Excerpt = truncateRunes(stored.FullText, DefaultExcerpt)
		}
		out.Truncated = true
		return out, nil
	}
	out := cloneRecord(stored)
	out.Truncated = false
	out.Content = out.FullText
	return out, nil
}

// applyOptions returns a clone of stored sliced by o (full content when o
// does not paginate). The stored record keeps the same SourceID.
func applyOptions(stored *SourceRecord, o ReadOptions) (*SourceRecord, error) {
	out := cloneRecord(stored)
	out.rawHash = nil
	if o.Section != "" {
		for _, sec := range stored.Sections {
			if strings.EqualFold(sec.ID, o.Section) || strings.EqualFold(sec.Title, o.Section) {
				payload := sliceString(sec.Content, o.Offset, o.Limit)
				out.FullText = payload
				out.Content = payload
				out.Sections = []Section{{ID: sec.ID, Title: sec.Title, Content: payload, ByteLen: len(payload)}}
				out.Excerpt = truncateRunes(payload, DefaultExcerpt)
				out.Truncated = len(payload) < len(sec.Content)
				return out, nil
			}
		}
		return nil, fmt.Errorf("section %q not found in %s", o.Section, stored.SourceID)
	}
	if o.paginated() {
		payload := sliceString(stored.FullText, o.Offset, o.Limit)
		out.FullText = payload
		out.Content = payload
		out.Sections = headersOnly(stored.Sections)
		out.Excerpt = truncateRunes(payload, DefaultExcerpt)
		out.Truncated = len(payload) < len(stored.FullText)
		return out, nil
	}
	out.Truncated = false
	out.Content = out.FullText
	return out, nil
}

func (r *Router) readRef(sourceID string, o ReadOptions) (*SourceRecord, error) {
	stored, ok := r.getStored(sourceID)
	if !ok {
		return nil, fmt.Errorf("cached source %q not found", sourceID)
	}
	return applyOptions(stored, o)
}

func (r *Router) getStored(sourceID string) (*SourceRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Config.SpillDir != "" {
		if rec, err := r.readSpill(sourceID); err == nil && rec != nil {
			return rec, true
		}
	}
	if r.byID == nil {
		return nil, false
	}
	rec, ok := r.byID[sourceID]
	return rec, ok
}

func spillFileName(sourceID string) string {
	name := strings.ReplaceAll(sourceID, "://", "__")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, ":", "_")
	return name + ".json"
}

type spillPayload struct {
	Record   SourceRecord `json:"record"`
	FullText string       `json:"full_text"`
}

func (r *Router) spillPath(sourceID string) string {
	return filepath.Join(r.Config.SpillDir, spillFileName(sourceID))
}

func (r *Router) writeSpill(rec *SourceRecord) error {
	if err := os.MkdirAll(r.Config.SpillDir, 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(spillPayload{Record: *rec, FullText: rec.FullText})
	if err != nil {
		return err
	}
	return os.WriteFile(r.spillPath(rec.SourceID), data, 0o644)
}

func (r *Router) readSpill(sourceID string) (*SourceRecord, error) {
	data, err := os.ReadFile(r.spillPath(sourceID))
	if err != nil {
		return nil, err
	}
	var p spillPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	rec := p.Record
	rec.FullText = p.FullText
	rec.rawHash = nil
	return &rec, nil
}

// --- Helpers ----------------------------------------------------------------

func truncateRunes(s string, max int) string {
	rs := []rune(s)
	if len(rs) <= max {
		return s
	}
	return string(rs[:max]) + "…"
}

func sliceString(s string, offset, limit int) string {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(s) {
		return ""
	}
	end := len(s)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return s[offset:end]
}

func collapseSpaces(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.Join(strings.Fields(ln), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// stripXMLTags removes <...> tag spans (input should already be entity-decoded).
func stripXMLTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, c := range s {
		switch c {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(c)
			}
		}
	}
	return collapseSpaces(b.String())
}
