package knowledgeprobe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	trafilatura "github.com/markusmobius/go-trafilatura/v2"
)

const (
	DefaultUserAgent = "AsterLab-Research/0.1 (mailto:research@asterlab.party)"
	MinPDFBytes      = 10 * 1024
	DefaultExcerpt   = 1200
)

// TrustLevel marks whether content originates from authoritative local Vault or untrusted external sources.
type TrustLevel string

const (
	TrustAuthoritativeLocal TrustLevel = "authoritative_local"
	TrustUntrustedExternal  TrustLevel = "untrusted_external"
)

// Section represents one navigable section inside a SourceRecord (e.g., JATS Methods, Abstract).
type Section struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
	ByteLen int    `json:"byte_len"`
}

// SourceRecord is the unified `source://` envelope returned by both search and read.
type SourceRecord struct {
	SourceID  string         `json:"source_id"`
	URI       string         `json:"uri"`
	Kind      string         `json:"kind"`
	Trust     TrustLevel     `json:"trust"`
	FetchedAt string         `json:"fetched_at"`
	SHA256    string         `json:"sha256"`
	Title     string         `json:"title"`
	Metadata  map[string]any `json:"metadata,omitempty"`
	Sections  []Section      `json:"sections,omitempty"`
	Excerpt   string         `json:"excerpt"`
	FullText  string         `json:"-"`
	ByteLen   int            `json:"byte_len"`
}

// SourceStore caches fetched records so large outputs spill over to `source://ref-xxx`
// and can be paginated or queried by section without bloating LLM context.
type SourceStore struct {
	mu      sync.Mutex
	seq     int
	byID    map[string]*SourceRecord
	byURI   map[string]*SourceRecord
	searchN int
}

func NewSourceStore() *SourceStore {
	return &SourceStore{
		byID:  map[string]*SourceRecord{},
		byURI: map[string]*SourceRecord{},
	}
}

func (s *SourceStore) Put(rec *SourceRecord) *SourceRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.SourceID == "" {
		if strings.HasPrefix(rec.URI, "source://search/") {
			s.searchN++
			rec.SourceID = fmt.Sprintf("source://s-%03d", s.searchN)
		} else {
			s.seq++
			rec.SourceID = fmt.Sprintf("source://ref-%03d", s.seq)
		}
	}
	if rec.SHA256 == "" {
		sum := sha256.Sum256([]byte(rec.FullText))
		rec.SHA256 = hex.EncodeToString(sum[:])
	}
	if rec.ByteLen == 0 {
		rec.ByteLen = len(rec.FullText)
	}
	if rec.Excerpt == "" {
		rec.Excerpt = truncateRunes(rec.FullText, DefaultExcerpt)
	}
	s.byID[rec.SourceID] = rec
	if rec.URI != "" {
		s.byURI[rec.URI] = rec
	}
	return rec
}

func (s *SourceStore) Get(sourceID string) (*SourceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byID[sourceID]
	return rec, ok
}

// ReadSection slices either a named section or byte range from a cached SourceRecord.
func (s *SourceStore) ReadSection(sourceID, sectionID string, offset, limit int) (string, error) {
	rec, ok := s.Get(sourceID)
	if !ok {
		return "", fmt.Errorf("source not found: %s", sourceID)
	}
	if sectionID != "" {
		for _, sec := range rec.Sections {
			if strings.EqualFold(sec.ID, sectionID) || strings.EqualFold(sec.Title, sectionID) {
				return sliceString(sec.Content, offset, limit), nil
			}
		}
		return "", fmt.Errorf("section %q not found in %s", sectionID, sourceID)
	}
	return sliceString(rec.FullText, offset, limit), nil
}

// SSRFSafeHTTPClient builds an http.Client that blocks loopback, RFC1918 private, and link-local IPs.
func SSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if isBlockedIP(ipAddr.IP) {
					return nil, fmt.Errorf("ssrf blocked: %s resolved to restricted IP %s", host, ipAddr.IP.String())
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	return false
}

// Router unifies search and read under the `source://` envelope.
type Router struct {
	Client    *http.Client
	Store     *SourceStore
	UserAgent string
	Email     string
	ToolName  string
}

func NewRouter(client *http.Client) *Router {
	if client == nil {
		client = SSRFSafeHTTPClient(20 * time.Second)
	}
	return &Router{
		Client:    client,
		Store:     NewSourceStore(),
		UserAgent: DefaultUserAgent,
		Email:     "research@asterlab.party",
		ToolName:  "AsterLabResearchProbe",
	}
}

// Read resolves any supported scientific URI (`source://`, `pmid://`, `pmc://`, `doi://`, `rrid://`, `pubchem://`, `https://`).
func (r *Router) Read(ctx context.Context, rawURI string) (*SourceRecord, error) {
	rawURI = strings.TrimSpace(rawURI)
	if rawURI == "" {
		return nil, errors.New("empty URI")
	}
	if strings.HasPrefix(rawURI, "source://") {
		if strings.HasPrefix(rawURI, "source://search/lit") {
			return r.handleLitSearchURI(ctx, rawURI)
		}
		rec, ok := r.Store.Get(rawURI)
		if !ok {
			return nil, fmt.Errorf("cached source %q not found", rawURI)
		}
		return rec, nil
	}

	u, err := url.Parse(rawURI)
	if err != nil {
		return nil, fmt.Errorf("invalid URI %q: %w", rawURI, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "pmid":
		id := strings.TrimPrefix(rawURI, "pmid://")
		return r.readPMID(ctx, strings.Trim(id, "/"))
	case "pmc":
		id := strings.TrimPrefix(rawURI, "pmc://")
		return r.readPMC(ctx, strings.Trim(id, "/"))
	case "doi":
		doi := strings.TrimPrefix(rawURI, "doi://")
		return r.readDOI(ctx, strings.Trim(doi, "/"))
	case "rrid":
		rrid := strings.TrimPrefix(rawURI, "rrid://")
		return r.readRRID(ctx, strings.Trim(rrid, "/"))
	case "pubchem":
		q := strings.TrimPrefix(rawURI, "pubchem://")
		return r.readPubChem(ctx, strings.Trim(q, "/"))
	case "https", "http":
		return r.readWebURL(ctx, rawURI)
	default:
		return nil, fmt.Errorf("unsupported URI scheme %q", u.Scheme)
	}
}

func (r *Router) getBytes(ctx context.Context, rawURL, accept string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", 0, err
	}
	req.Header.Set("User-Agent", r.UserAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, "", 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	return body, resp.Header.Get("Content-Type"), resp.StatusCode, err
}

// --- 1. Literature Search (`source://search/lit?q=...`) ---

type LitHit struct {
	Title        string `json:"title"`
	DOI          string `json:"doi,omitempty"`
	PMID         string `json:"pmid,omitempty"`
	PMCID        string `json:"pmcid,omitempty"`
	Year         int    `json:"year,omitempty"`
	Source       string `json:"source"`
	IsPreprint   bool   `json:"is_preprint"`
	PeerReviewed bool   `json:"peer_reviewed"`
	HasFullXML   bool   `json:"has_full_xml,omitempty"`
	URI          string `json:"uri"`
}

func (r *Router) handleLitSearchURI(ctx context.Context, rawURI string) (*SourceRecord, error) {
	u, err := url.Parse(rawURI)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(u.Query().Get("q"))
	if q == "" {
		return nil, errors.New("source://search/lit requires ?q=...")
	}
	epmcURL := "https://www.ebi.ac.uk/europepmc/webservices/rest/search?query=" + url.QueryEscape(q) + "&format=json&pageSize=5&resultType=core"
	body, _, status, err := r.getBytes(ctx, epmcURL, "application/json")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("europepmc search http %d", status)
	}
	var parsed struct {
		ResultList struct {
			Result []struct {
				ID          string `json:"id"`
				Source      string `json:"source"`
				PMID        string `json:"pmid"`
				PMCID       string `json:"pmcid"`
				DOI         string `json:"doi"`
				Title       string `json:"title"`
				PubYear     string `json:"pubYear"`
				IsOpenAcc   string `json:"isOpenAccess"`
				InEPMC      string `json:"inEPMC"`
				PubType     string `json:"pubType"`
			} `json:"result"`
		} `json:"resultList"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	hits := make([]LitHit, 0, len(parsed.ResultList.Result))
	var summary strings.Builder
	for i, item := range parsed.ResultList.Result {
		yr, _ := strconv.Atoi(item.PubYear)
		isPre := strings.EqualFold(item.Source, "PPR") || strings.Contains(strings.ToLower(item.PubType), "preprint")
		uri := ""
		switch {
		case item.PMCID != "":
			uri = "pmc://" + item.PMCID
		case item.DOI != "":
			uri = "doi://" + item.DOI
		case item.PMID != "":
			uri = "pmid://" + item.PMID
		}
		h := LitHit{
			Title:        strings.TrimSpace(item.Title),
			DOI:          item.DOI,
			PMID:         item.PMID,
			PMCID:        item.PMCID,
			Year:         yr,
			Source:       item.Source,
			IsPreprint:   isPre,
			PeerReviewed: !isPre,
			HasFullXML:   item.PMCID != "" && item.InEPMC == "Y",
			URI:          uri,
		}
		hits = append(hits, h)
		fmt.Fprintf(&summary, "%d. %s (%d) [%s] -> %s\n", i+1, h.Title, h.Year, h.Source, h.URI)
	}
	rawJSON, _ := json.MarshalIndent(hits, "", "  ")
	rec := &SourceRecord{
		URI:       rawURI,
		Kind:      "search_results",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     "Literature Search: " + q,
		Metadata: map[string]any{
			"query": q,
			"count": len(hits),
			"hits":  hits,
		},
		FullText: string(rawJSON),
		Excerpt:  summary.String(),
	}
	return r.Store.Put(rec), nil
}

// --- 2. PubMed `pmid://<id>` ---

func (r *Router) readPMID(ctx context.Context, pmid string) (*SourceRecord, error) {
	u := fmt.Sprintf("https://eutils.ncbi.nlm.nih.gov/entrez/eutils/efetch.fcgi?db=pubmed&id=%s&retmode=xml&tool=%s&email=%s",
		url.QueryEscape(pmid), url.QueryEscape(r.ToolName), url.QueryEscape(r.Email))
	body, _, status, err := r.getBytes(ctx, u, "application/xml")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("pubmed efetch http %d", status)
	}
	title, sections, retracted, err := ParsePubMedXML(body)
	if err != nil {
		return nil, err
	}
	pmcid, _ := r.lookupPMCID(ctx, pmid)
	var full strings.Builder
	for _, s := range sections {
		if s.Title != "" {
			full.WriteString("## " + s.Title + "\n")
		}
		full.WriteString(s.Content + "\n\n")
	}
	rec := &SourceRecord{
		URI:       "pmid://" + pmid,
		Kind:      "paper_meta",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     title,
		Metadata: map[string]any{
			"pmid":      pmid,
			"pmcid":     pmcid,
			"retracted": retracted,
		},
		Sections: sections,
		FullText: strings.TrimSpace(full.String()),
	}
	return r.Store.Put(rec), nil
}

func (r *Router) lookupPMCID(ctx context.Context, id string) (string, error) {
	u := fmt.Sprintf("https://www.ncbi.nlm.nih.gov/pmc/utils/idconv/v1.0/?ids=%s&format=json&tool=%s&email=%s",
		url.QueryEscape(id), url.QueryEscape(r.ToolName), url.QueryEscape(r.Email))
	body, _, status, err := r.getBytes(ctx, u, "application/json")
	if err != nil || status != http.StatusOK {
		return "", err
	}
	var out struct {
		Records []struct {
			PMCID string `json:"pmcid"`
		} `json:"records"`
	}
	if err := json.Unmarshal(body, &out); err == nil && len(out.Records) > 0 {
		return out.Records[0].PMCID, nil
	}
	return "", nil
}

// ParsePubMedXML handles unlabeled lead AbstractText and inline <i>/<sup>/<sub> formatting.
func ParsePubMedXML(raw []byte) (title string, sections []Section, retracted bool, err error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var inTitle, inAbstractText, inPubType bool
	var curLabel string
	var buf strings.Builder
	flushAbs := func() {
		txt := strings.TrimSpace(collapseSpaces(buf.String()))
		buf.Reset()
		if txt == "" {
			return
		}
		secID := strings.ToLower(strings.ReplaceAll(curLabel, " ", "_"))
		if secID == "" {
			secID = fmt.Sprintf("abstract_%d", len(sections)+1)
		}
		sections = append(sections, Section{
			ID:      secID,
			Title:   curLabel,
			Content: txt,
			ByteLen: len(txt),
		})
	}
	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return "", nil, false, tErr
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "ArticleTitle":
				inTitle = true
				buf.Reset()
			case "AbstractText":
				inAbstractText = true
				curLabel = ""
				for _, a := range el.Attr {
					if a.Name.Local == "Label" {
						curLabel = a.Value
						break
					}
				}
				buf.Reset()
			case "PublicationType":
				inPubType = true
				buf.Reset()
			case "sup":
				if inAbstractText {
					buf.WriteString("^")
				}
			case "sub":
				if inAbstractText {
					buf.WriteString("_")
				}
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "ArticleTitle":
				inTitle = false
				title = strings.TrimSpace(collapseSpaces(buf.String()))
				buf.Reset()
			case "AbstractText":
				inAbstractText = false
				flushAbs()
			case "PublicationType":
				inPubType = false
				pt := strings.ToLower(strings.TrimSpace(buf.String()))
				if strings.Contains(pt, "retracted") {
					retracted = true
				}
				buf.Reset()
			}
		case xml.CharData:
			if inTitle || inAbstractText || inPubType {
				buf.Write(el)
			}
		}
	}
	return title, sections, retracted, nil
}

// --- 3. Europe PMC JATS XML `pmc://<PMCID>` ---

func (r *Router) readPMC(ctx context.Context, pmcid string) (*SourceRecord, error) {
	if !strings.HasPrefix(strings.ToUpper(pmcid), "PMC") {
		pmcid = "PMC" + pmcid
	}
	u := fmt.Sprintf("https://www.ebi.ac.uk/europepmc/webservices/rest/%s/fullTextXML", url.PathEscape(pmcid))
	body, _, status, err := r.getBytes(ctx, u, "application/xml")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("europepmc fullTextXML http %d", status)
	}
	title, sections, err := ParseJATSXML(body)
	if err != nil {
		return nil, err
	}
	var full strings.Builder
	for _, s := range sections {
		fmt.Fprintf(&full, "## %s\n%s\n\n", s.Title, s.Content)
	}
	rec := &SourceRecord{
		URI:       "pmc://" + pmcid,
		Kind:      "jats_xml",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     title,
		Metadata: map[string]any{
			"pmcid":         pmcid,
			"section_count": len(sections),
		},
		Sections: sections,
		FullText: strings.TrimSpace(full.String()),
	}
	return r.Store.Put(rec), nil
}

// ParseJATSXML extracts article title, abstract, and top-level body sections (Methods, Results, etc.).
func ParseJATSXML(raw []byte) (title string, sections []Section, err error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var inArticleTitle, inAbstract, inBody, inSecTitle bool
	secDepth := 0
	var curSecTitle string
	var curBuf strings.Builder
	var titleBuf strings.Builder

	flushSec := func(secTitle string) {
		txt := strings.TrimSpace(collapseSpaces(curBuf.String()))
		curBuf.Reset()
		if txt == "" {
			return
		}
		if secTitle == "" {
			secTitle = fmt.Sprintf("Section %d", len(sections)+1)
		}
		id := strings.ToLower(strings.ReplaceAll(secTitle, " ", "_"))
		sections = append(sections, Section{
			ID:      id,
			Title:   secTitle,
			Content: txt,
			ByteLen: len(txt),
		})
	}

	for {
		tok, tErr := dec.Token()
		if tErr == io.EOF {
			break
		}
		if tErr != nil {
			return "", nil, tErr
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "article-title":
				if !inBody && title == "" {
					inArticleTitle = true
					titleBuf.Reset()
				}
			case "abstract":
				if !inBody {
					inAbstract = true
					curBuf.Reset()
				}
			case "body":
				inBody = true
			case "sec":
				if inBody {
					secDepth++
					if secDepth == 1 {
						curSecTitle = ""
						curBuf.Reset()
					}
				}
			case "title":
				if inBody && secDepth == 1 && curSecTitle == "" {
					inSecTitle = true
					titleBuf.Reset()
				} else if inBody && secDepth > 1 {
					curBuf.WriteString("\n### ")
				}
			case "p":
				if inAbstract || (inBody && secDepth >= 1) {
					curBuf.WriteString("\n")
				}
			}
		case xml.EndElement:
			switch el.Name.Local {
			case "article-title":
				if inArticleTitle {
					inArticleTitle = false
					title = strings.TrimSpace(collapseSpaces(titleBuf.String()))
					titleBuf.Reset()
				}
			case "abstract":
				if inAbstract {
					inAbstract = false
					flushSec("Abstract")
				}
			case "body":
				inBody = false
			case "sec":
				if inBody && secDepth == 1 {
					flushSec(curSecTitle)
				}
				if inBody && secDepth > 0 {
					secDepth--
				}
			case "title":
				if inSecTitle {
					inSecTitle = false
					curSecTitle = strings.TrimSpace(collapseSpaces(titleBuf.String()))
					titleBuf.Reset()
				} else if inBody && secDepth > 1 {
					curBuf.WriteString("\n")
				}
			}
		case xml.CharData:
			if inArticleTitle || inSecTitle {
				titleBuf.Write(el)
			} else if inAbstract || (inBody && secDepth >= 1) {
				curBuf.Write(el)
			}
		}
	}
	return title, sections, nil
}

// --- 4. DOI Resolution `doi://<doi>` (Crossref + OpenAlex Inverted Index) ---

var articleTypes = map[string]bool{
	"journal-article":     true,
	"proceedings-article": true,
	"posted-content":      true,
	"book-chapter":        true,
	"report":              true,
	"dissertation":        true,
	"peer-review":         true,
}

func (r *Router) readDOI(ctx context.Context, doi string) (*SourceRecord, error) {
	crURL := "https://api.crossref.org/works/" + url.PathEscape(doi)
	body, _, status, err := r.getBytes(ctx, crURL, "application/json")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("crossref http %d", status)
	}
	title, crType, retracted, err := ParseCrossrefWork(body)
	if err != nil {
		return nil, err
	}
	if crType != "" && !articleTypes[crType] {
		return nil, fmt.Errorf("DOI_IS_CONTAINER: doi %s resolves to %q, not an article", doi, crType)
	}

	// Best-effort OpenAlex abstract reconstruction
	abstract := ""
	oaURL := "https://api.openalex.org/works/https://doi.org/" + doi + "?mailto=" + url.QueryEscape(r.Email)
	if oaBody, _, oaStatus, oaErr := r.getBytes(ctx, oaURL, "application/json"); oaErr == nil && oaStatus == http.StatusOK {
		var oa struct {
			AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
		}
		if json.Unmarshal(oaBody, &oa) == nil && len(oa.AbstractInvertedIndex) > 0 {
			abstract = ReconstructOpenAlexAbstract(oa.AbstractInvertedIndex)
		}
	}
	pmcid, _ := r.lookupPMCID(ctx, doi)

	fullText := fmt.Sprintf("Title: %s\nDOI: %s\nType: %s\nRetracted: %v\nPMCID: %s\n\nAbstract:\n%s",
		title, doi, crType, retracted, pmcid, abstract)
	rec := &SourceRecord{
		URI:       "doi://" + doi,
		Kind:      "paper_meta",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     title,
		Metadata: map[string]any{
			"doi":       doi,
			"type":      crType,
			"retracted": retracted,
			"pmcid":     pmcid,
		},
		FullText: fullText,
	}
	return r.Store.Put(rec), nil
}

func ParseCrossrefWork(raw []byte) (title, workType string, retracted bool, err error) {
	var env struct {
		Message struct {
			Title    []string `json:"title"`
			Type     string   `json:"type"`
			UpdateTo []struct {
				Type string `json:"type"`
			} `json:"update-to"`
			Relation map[string]any `json:"relation"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", false, err
	}
	if len(env.Message.Title) > 0 {
		title = stripXMLTags(env.Message.Title[0])
	}
	workType = strings.ToLower(strings.TrimSpace(env.Message.Type))
	for _, u := range env.Message.UpdateTo {
		if strings.Contains(strings.ToLower(u.Type), "retract") {
			retracted = true
		}
	}
	if _, ok := env.Message.Relation["is-retracted-by"]; ok {
		retracted = true
	}
	return title, workType, retracted, nil
}

func ReconstructOpenAlexAbstract(inv map[string][]int) string {
	maxPos := -1
	for _, positions := range inv {
		for _, p := range positions {
			if p > maxPos {
				maxPos = p
			}
		}
	}
	if maxPos < 0 || maxPos > 20000 {
		return ""
	}
	words := make([]string, maxPos+1)
	for word, positions := range inv {
		for _, p := range positions {
			if p >= 0 && p < len(words) {
				words[p] = word
			}
		}
	}
	var out []string
	for _, w := range words {
		if w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// --- 5. SciCrunch RRID `rrid://<id>` ---

func (r *Router) readRRID(ctx context.Context, id string) (*SourceRecord, error) {
	if !strings.HasPrefix(strings.ToUpper(id), "RRID:") {
		id = "RRID:" + id
	}
	u := fmt.Sprintf("https://scicrunch.org/resolver/%s.json", url.PathEscape(id))
	body, _, status, err := r.getBytes(ctx, u, "application/json")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("scicrunch resolver http %d", status)
	}
	var rawMap map[string]any
	_ = json.Unmarshal(body, &rawMap)
	title := id
	if hits, ok := rawMap["hits"].(map[string]any); ok {
		if arr, ok := hits["hits"].([]any); ok && len(arr) > 0 {
			if h0, ok := arr[0].(map[string]any); ok {
				if src, ok := h0["_source"].(map[string]any); ok {
					if item, ok := src["item"].(map[string]any); ok {
						if nm, ok := item["name"].(string); ok && nm != "" {
							title = nm
						}
					}
				}
			}
		}
	}
	rec := &SourceRecord{
		URI:       "rrid://" + strings.TrimPrefix(id, "RRID:"),
		Kind:      "reagent_rrid",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     title,
		Metadata: map[string]any{
			"rrid": id,
		},
		FullText: string(body),
	}
	return r.Store.Put(rec), nil
}

// --- 6. PubChem `pubchem://<name>` ---

func (r *Router) readPubChem(ctx context.Context, name string) (*SourceRecord, error) {
	u := fmt.Sprintf("https://pubchem.ncbi.nlm.nih.gov/rest/pug/compound/name/%s/property/MolecularFormula,MolecularWeight,CanonicalSMILES/JSON",
		url.PathEscape(name))
	body, _, status, err := r.getBytes(ctx, u, "application/json")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("pubchem http %d", status)
	}
	var resp struct {
		PropertyTable struct {
			Properties []struct {
				CID             int     `json:"CID"`
				MolecularFormula string `json:"MolecularFormula"`
				MolecularWeight any     `json:"MolecularWeight"`
			} `json:"Properties"`
		} `json:"PropertyTable"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	if len(resp.PropertyTable.Properties) == 0 {
		return nil, fmt.Errorf("pubchem: no properties for %q", name)
	}
	p := resp.PropertyTable.Properties[0]
	full := fmt.Sprintf("Compound: %s\nCID: %d\nFormula: %s\nMolecularWeight: %v g/mol",
		name, p.CID, p.MolecularFormula, p.MolecularWeight)
	rec := &SourceRecord{
		URI:       "pubchem://" + name,
		Kind:      "compound_pubchem",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     fmt.Sprintf("%s (%s)", name, p.MolecularFormula),
		Metadata: map[string]any{
			"cid":              p.CID,
			"molecular_weight": p.MolecularWeight,
			"formula":          p.MolecularFormula,
		},
		FullText: full,
	}
	return r.Store.Put(rec), nil
}

// --- 7. Web HTML / PDF `https://...` ---

func (r *Router) readWebURL(ctx context.Context, rawURL string) (*SourceRecord, error) {
	body, ct, status, err := r.getBytes(ctx, rawURL, "text/html,application/pdf,*/*")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("http %d fetching %s", status, rawURL)
	}
	if strings.Contains(strings.ToLower(ct), "pdf") || strings.HasSuffix(strings.ToLower(rawURL), ".pdf") {
		if !IsValidPDF(body) {
			return nil, fmt.Errorf("FAKE_PDF: %s returned status 200 (%s) without valid %%PDF- header or >=10KB", rawURL, ct)
		}
		rec := &SourceRecord{
			URI:       rawURL,
			Kind:      "pdf_doc",
			Trust:     TrustUntrustedExternal,
			FetchedAt: time.Now().UTC().Format(time.RFC3339),
			Title:     rawURL,
			Metadata:  map[string]any{"content_type": ct, "pdf_bytes": len(body)},
			FullText:  fmt.Sprintf("[PDF binary %d bytes cached; extract via text probe or page-level VLM]", len(body)),
		}
		return r.Store.Put(rec), nil
	}

	parsedURL, _ := url.Parse(rawURL)
	ext, err := trafilatura.Extract(bytes.NewReader(body), trafilatura.Options{
		OriginalURL: parsedURL,
	})
	if err != nil {
		return nil, fmt.Errorf("trafilatura extract: %w", err)
	}
	title := rawURL
	text := ""
	if ext != nil {
		if ext.Metadata.Title != "" {
			title = ext.Metadata.Title
		}
		text = strings.TrimSpace(ext.ContentText)
	}
	rec := &SourceRecord{
		URI:       rawURL,
		Kind:      "web_article",
		Trust:     TrustUntrustedExternal,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
		Title:     title,
		Metadata: map[string]any{
			"content_type": ct,
			"author":       ext.Metadata.Author,
		},
		FullText: text,
	}
	return r.Store.Put(rec), nil
}

// IsValidPDF rejects HTML challenge pages served with HTTP 200.
func IsValidPDF(data []byte) bool {
	return bytes.HasPrefix(data, []byte("%PDF-")) && len(data) >= MinPDFBytes
}

// ProbeTextReadability detects mojibake / PUA glyphs common when Pure-Go PDF extractors hit missing ToUnicode CMaps.
func ProbeTextReadability(s string) (readable bool, puaRatio float64) {
	if strings.TrimSpace(s) == "" {
		return false, 1.0
	}
	total, bad := 0, 0
	for _, r := range s {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if r == utf8.RuneError || unicode.Is(unicode.Co, r) || unicode.IsControl(r) {
			bad++
		}
	}
	if total == 0 {
		return false, 1.0
	}
	ratio := float64(bad) / float64(total)
	return ratio < 0.05, ratio
}

// --- Helpers ---

func stripXMLTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return collapseSpaces(b.String())
}

func collapseSpaces(s string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		lines[i] = strings.Join(strings.Fields(ln), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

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

// SortKeys helper for deterministic tests
func sortedKeys(m map[string]int) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
