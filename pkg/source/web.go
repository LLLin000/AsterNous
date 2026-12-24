package source

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// --- Web URL https:// / http:// ----------------------------------------------

// IsValidPDF rejects HTML challenge pages served with HTTP 200.
func IsValidPDF(data []byte) bool {
	return len(data) >= MinPDFBytes && strings.HasPrefix(string(data[:5]), "%PDF-")
}

// ProbeTextReadability detects mojibake / PUA glyphs common when PDF
// extractors hit missing ToUnicode CMaps. Returns readable=false when more
// than 5% of non-space runes are replacement/PUA/control characters.
func ProbeTextReadability(s string) (readable bool, puaRatio float64) {
	if strings.TrimSpace(s) == "" {
		return false, 1.0
	}
	total, bad := 0, 0
	for _, c := range s {
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		total++
		if c == '�' ||
			(c >= 0xE000 && c <= 0xF8FF) || // BMP private use
			(c >= 0xF0000 && c <= 0xFFFFD) || // plane 15 PUA
			(c >= 0x100000 && c <= 0x10FFFD) || // plane 16 PUA
			c < 0x20 || (c >= 0x7f && c <= 0x9f) {
			bad++
		}
	}
	if total == 0 {
		return false, 1.0
	}
	ratio := float64(bad) / float64(total)
	return ratio < 0.05, ratio
}

func (r *Router) readWebURL(ctx context.Context, rawURL string, o ReadOptions) (*SourceRecord, error) {
	// SSRF pre-check applies unless the caller injected their own client
	// (then their transport owns the policy) or explicitly opted out.
	if !r.Config.AllowPrivateIPs && r.Config.HTTPClient == nil {
		if err := checkSSRFURL(ctx, rawURL); err != nil {
			return nil, err
		}
	}
	body, ct, status, err := r.getBytes(ctx, rawURL, "text/html,application/pdf,*/*")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("http %d fetching %s", status, rawURL)
	}
	parsedURL, _ := url.Parse(rawURL)
	isPDF := strings.Contains(strings.ToLower(ct), "pdf") ||
		strings.HasSuffix(strings.ToLower(parsedURL.Path), ".pdf")
	hasPDFMagic := len(body) >= 5 && string(body[:5]) == "%PDF-"
	if isPDF || hasPDFMagic {
		if !hasPDFMagic || (!IsValidPDF(body)) {
			// Small readable PDFs (magic + extractable text) are accepted below;
			// everything else failing the size/magic gate is a fake PDF.
			if !(hasPDFMagic && func() bool {
				_, readable, _ := ExtractPDFText(body)
				return readable
			}()) {
				return nil, fmt.Errorf("FAKE_PDF: %s returned status 200 (%s) without valid %%PDF- header or >=%dKB", rawURL, ct, MinPDFBytes/1024)
			}
		}
		rec := &SourceRecord{
			URI:   rawURL,
			Kind:  "pdf_doc",
			Trust: TrustUntrustedExternal,
			Title: rawURL,
			Metadata: Metadata{Extra: map[string]any{
				"content_type": ct,
				"pdf_bytes":    len(body),
			}},
		}
		return r.finishPDF(ctx, rec, body, rawURL, o)
	}

	extractor := r.Config.HTMLExtractor
	if extractor == nil {
		extractor = DefaultHTMLExtract
	}
	title, text, err := extractor(body, rawURL)
	if err != nil {
		return nil, fmt.Errorf("html extract %s: %w", rawURL, err)
	}
	if title == "" {
		title = rawURL
	}
	readable, ratio := ProbeTextReadability(text)
	extra := map[string]any{
		"content_type": ct,
		"readable":     readable,
		"pua_ratio":    ratio,
	}
	if meta := ExtractMetaTags(body); len(meta) > 0 {
		extra["meta"] = meta
	}
	if products := ExtractJSONLDProducts(body); len(products) > 0 {
		extra["jsonld_products"] = products
	}
	var excerpt string
	if profile := ExtractReagentFromHTML(body, rawURL); reagentMeaningfulFieldCount(profile) >= 2 {
		extra["reagent_profile"] = profile
		if summary := formatReagentProfileSummary(profile); summary != "" {
			excerpt = "[Reagent Profile]\n" + summary
			if text != "" {
				excerpt += "\n\n" + truncateRunes(text, DefaultExcerpt)
			}
		}
	}
	rec := &SourceRecord{
		URI:       rawURL,
		Kind:      "web_article",
		Trust:     TrustUntrustedExternal,
		FetchedAt: nowUTC(),
		Title:     title,
		Excerpt:   excerpt,
		Metadata:  Metadata{Extra: extra},
		FullText:  text,
	}
	return r.finish(rec, o)
}

func reagentMeaningfulFieldCount(p ReagentProfile) int {
	n := 0
	if p.CatalogNo != "" {
		n++
	}
	if p.CAS != "" {
		n++
	}
	if p.RRID != "" {
		n++
	}
	if p.StorageTemp != "" {
		n++
	}
	if p.PackQty > 0 && p.PackUnit != "" {
		n++
	}
	if p.MolecularWeight != "" {
		n++
	}
	if p.MolecularFormula != "" {
		n++
	}
	if p.ShelfLifeDays > 0 {
		n++
	}
	if p.LotNo != "" {
		n++
	}
	if p.ExpiresOn != "" {
		n++
	}
	return n
}

func formatReagentProfileSummary(p ReagentProfile) string {
	var lines []string
	if p.Name != "" {
		lines = append(lines, "Name: "+p.Name)
	}
	if p.Vendor != "" {
		lines = append(lines, "Vendor: "+p.Vendor)
	}
	if p.CatalogNo != "" {
		lines = append(lines, "CatalogNo: "+p.CatalogNo)
	}
	if p.CAS != "" {
		lines = append(lines, "CAS: "+p.CAS)
	}
	if p.RRID != "" {
		lines = append(lines, "RRID: "+p.RRID)
	}
	if p.MolecularFormula != "" {
		lines = append(lines, "Formula: "+p.MolecularFormula)
	}
	if p.MolecularWeight != "" {
		lines = append(lines, "MW: "+p.MolecularWeight)
	}
	if p.StorageTemp != "" {
		st := p.StorageTemp
		if p.LightSensitive {
			st += " (light-sensitive)"
		}
		lines = append(lines, "StorageTemp: "+st)
	} else if p.LightSensitive {
		lines = append(lines, "LightSensitive: true")
	}
	if p.PackQty > 0 && p.PackUnit != "" {
		pack := strconv.FormatFloat(p.PackQty, 'f', -1, 64) + " " + p.PackUnit
		if p.VolumeNote != "" {
			pack += " (" + p.VolumeNote + ")"
		}
		lines = append(lines, "PackQty: "+pack)
	}
	if p.ShelfLifeDays > 0 {
		lines = append(lines, fmt.Sprintf("ShelfLife: %d days", p.ShelfLifeDays))
	}
	if p.LotNo != "" {
		lines = append(lines, "LotNo: "+p.LotNo)
	}
	if p.ExpiresOn != "" {
		lines = append(lines, "ExpiresOn: "+p.ExpiresOn)
	}
	if p.SourceLabel != "" {
		lines = append(lines, "SourceLabel: "+p.SourceLabel)
	}
	lines = append(lines, fmt.Sprintf("FromCache: %t", p.FromCache))
	if p.Notice != "" {
		lines = append(lines, "Notice: "+p.Notice)
	}
	return strings.Join(lines, "\n")
}

// --- Stdlib HTML fallback extractor -------------------------------------------

var (
	reScriptStyle  = regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>`)
	reJSONLDScript = regexp.MustCompile(`(?is)<script\b[^>]*type\s*=\s*["']?application/ld\+json["']?[^>]*>(.*?)</script>`)
	reMetaTag      = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	reHTMLAttr     = regexp.MustCompile(`(?is)([a-zA-Z_:][a-zA-Z0-9_.:-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
	reTitleTag     = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
)

// ExtractJSONLDBlocks extracts raw JSON payloads from <script type="application/ld+json">
// tags BEFORE script stripping removes them.
func ExtractJSONLDBlocks(htmlBytes []byte) []string {
	matches := reJSONLDScript.FindAllSubmatch(htmlBytes, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		raw := strings.TrimSpace(string(m[1]))
		if raw == "" {
			continue
		}
		// Strip optional HTML comment or CDATA wrappers used by legacy CMS templates.
		raw = strings.TrimPrefix(raw, "<!--")
		raw = strings.TrimSuffix(raw, "-->")
		raw = strings.TrimPrefix(strings.TrimSpace(raw), "<![CDATA[")
		raw = strings.TrimSuffix(strings.TrimSpace(raw), "]]>")
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if !json.Valid([]byte(raw)) {
			if unesc := strings.TrimSpace(html.UnescapeString(raw)); json.Valid([]byte(unesc)) {
				raw = unesc
			}
		}
		out = append(out, raw)
	}
	return out
}

// ExtractJSONLDProducts parses JSON-LD blocks and returns all schema.org/Product
// objects found at top level, inside arrays, or inside @graph collections.
func ExtractJSONLDProducts(htmlBytes []byte) []map[string]any {
	blocks := ExtractJSONLDBlocks(htmlBytes)
	if len(blocks) == 0 {
		return nil
	}
	var products []map[string]any
	var collect func(v any)
	collect = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			if isSchemaProductType(node["@type"]) {
				products = append(products, node)
			}
			if g, ok := node["@graph"]; ok {
				collect(g)
			}
			if mainEntity, ok := node["mainEntity"]; ok {
				collect(mainEntity)
			}
		case []any:
			for _, item := range node {
				collect(item)
			}
		}
	}
	for _, raw := range blocks {
		var parsed any
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			continue
		}
		collect(parsed)
	}
	return products
}

func isSchemaProductType(t any) bool {
	check := func(s string) bool {
		s = strings.ToLower(strings.TrimSpace(s))
		s = strings.TrimPrefix(s, "https://schema.org/")
		s = strings.TrimPrefix(s, "http://schema.org/")
		return s == "product" || s == "individualproduct" || s == "productmodel" || s == "chemicalsubstance"
	}
	switch v := t.(type) {
	case string:
		return check(v)
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && check(s) {
				return true
			}
		}
	}
	return false
}

// ExtractMetaTags extracts OpenGraph (og:*), product:*, twitter:*, and
// description <meta> tag values BEFORE script/tag stripping removes them.
func ExtractMetaTags(htmlBytes []byte) map[string]string {
	tags := reMetaTag.FindAll(htmlBytes, -1)
	if len(tags) == 0 {
		return nil
	}
	out := make(map[string]string)
	for _, tag := range tags {
		attrs := parseHTMLAttrs(string(tag))
		key := strings.ToLower(strings.TrimSpace(attrs["property"]))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(attrs["name"]))
		}
		if key == "" {
			continue
		}
		if !strings.HasPrefix(key, "og:") &&
			!strings.HasPrefix(key, "product:") &&
			!strings.HasPrefix(key, "twitter:") &&
			key != "description" &&
			key != "keywords" {
			continue
		}
		val := collapseSpaces(html.UnescapeString(strings.TrimSpace(attrs["content"])))
		if val == "" {
			continue
		}
		if _, exists := out[key]; !exists {
			out[key] = val
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseHTMLAttrs(tag string) map[string]string {
	matches := reHTMLAttr.FindAllStringSubmatch(tag, -1)
	attrs := make(map[string]string, len(matches))
	for _, m := range matches {
		name := strings.ToLower(m[1])
		val := m[2]
		if val == "" && m[3] != "" {
			val = m[3]
		} else if val == "" && m[4] != "" {
			val = m[4]
		}
		attrs[name] = val
	}
	return attrs
}

// DefaultHTMLExtract is the stdlib fallback extractor: preserve JSON-LD and
// OpenGraph/description meta tags before dropping script/style blocks, take
// the <title> (falling back to og:title), strip remaining tags, unescape
// entities, and collapse whitespace. Plug a richer extractor (e.g. trafilatura)
// in via RouterConfig.HTMLExtractor when available.
func DefaultHTMLExtract(htmlBytes []byte, pageURL string) (title, text string, err error) {
	meta := ExtractMetaTags(htmlBytes)
	_ = ExtractJSONLDBlocks(htmlBytes) // extracted before reScriptStyle strips <script>

	s := reScriptStyle.ReplaceAllString(string(htmlBytes), " ")
	if m := reTitleTag.FindStringSubmatch(s); m != nil {
		title = collapseSpaces(html.UnescapeString(stripHTMLTags(m[1])))
	}
	if title == "" && meta != nil {
		if og := meta["og:title"]; og != "" {
			title = og
		}
	}
	text = collapseSpaces(html.UnescapeString(stripHTMLTags(s)))
	if text == "" && meta != nil {
		if desc := meta["og:description"]; desc != "" {
			text = desc
		} else if desc := meta["description"]; desc != "" {
			text = desc
		}
	}
	return title, text, nil
}

func stripHTMLTags(s string) string {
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
	return b.String()
}

// --- Web search source://search/web -------------------------------------------

// WebHit is one web-search result.
type WebHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

var (
	reResultLink = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	reResultSnip = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</a>`)
	reResultAlt  = regexp.MustCompile(`(?is)<a[^>]*href="([^"]+)"[^>]*class="[^"]*result__a[^"]*"[^>]*>(.*?)</a>`)
)

func decodeWebHitURL(href string) string {
	href = html.UnescapeString(strings.TrimSpace(href))
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	if u, err := url.Parse(href); err == nil {
		if uddg := u.Query().Get("uddg"); uddg != "" {
			return uddg
		}
	}
	return href
}

func (r *Router) handleWebSearch(ctx context.Context, rawURI string, o ReadOptions) (*SourceRecord, error) {
	q, err := resolveQuery(rawURI, o)
	if err != nil {
		return nil, err
	}
	if provider := r.searchProvider(); provider != nil {
		shits, err := provider.Search(ctx, q, 10)
		if err != nil {
			return nil, err
		}
		hits := make([]WebHit, 0, len(shits))
		var summary strings.Builder
		var sections []Section
		for i, sh := range shits {
			h := WebHit{Title: sh.Title, URL: sh.URL, Snippet: sh.Snippet}
			hits = append(hits, h)
			fmt.Fprintf(&summary, "%d. %s -> %s\n", i+1, h.Title, h.URL)
			sections = append(sections, Section{ID: fmt.Sprintf("hit_%d", i+1), Title: h.Title, Content: strings.TrimSpace(h.Snippet + " " + h.URL), ByteLen: len(h.Snippet) + len(h.URL) + 1})
		}
		rawJSON, _ := json.MarshalIndent(hits, "", "  ")
		rec := &SourceRecord{
			URI: rawURI, Kind: "search_results", Trust: TrustUntrustedExternal, FetchedAt: nowUTC(),
			Title:    "Web Search: " + q,
			Metadata: Metadata{Extra: map[string]any{"query": q, "count": len(hits), "hits": hits, "provider": fmt.Sprintf("%T", provider)}},
			Sections: sections,
			FullText: string(rawJSON),
			Excerpt:  summary.String(),
		}
		return r.finish(rec, o)
	}
	base := baseOr(r.Config.WebSearchBase, defaultWebSearchBase)
	searchURL := base + "?q=" + url.QueryEscape(q)
	body, _, status, err := r.getBytes(ctx, searchURL, "text/html")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("web search http %d", status)
	}
	page := string(body)
	matches := reResultLink.FindAllStringSubmatch(page, -1)
	if len(matches) == 0 {
		matches = reResultAlt.FindAllStringSubmatch(page, -1)
	}
	snips := reResultSnip.FindAllStringSubmatch(page, -1)

	hits := make([]WebHit, 0, len(matches))
	var summary strings.Builder
	var sections []Section
	for i, m := range matches {
		h := WebHit{
			Title: collapseSpaces(html.UnescapeString(stripHTMLTags(m[2]))),
			URL:   decodeWebHitURL(m[1]),
		}
		if i < len(snips) {
			h.Snippet = collapseSpaces(html.UnescapeString(stripHTMLTags(snips[i][1])))
		}
		hits = append(hits, h)
		fmt.Fprintf(&summary, "%d. %s -> %s\n", i+1, h.Title, h.URL)
		sections = append(sections, Section{
			ID:      fmt.Sprintf("hit_%d", i+1),
			Title:   h.Title,
			Content: strings.TrimSpace(h.Snippet + " " + h.URL),
			ByteLen: len(h.Snippet) + len(h.URL) + 1,
		})
	}
	rawJSON, _ := json.MarshalIndent(hits, "", "  ")
	rec := &SourceRecord{
		URI:       rawURI,
		Kind:      "search_results",
		Trust:     TrustUntrustedExternal,
		FetchedAt: nowUTC(),
		Title:     "Web Search: " + q,
		Metadata: Metadata{Extra: map[string]any{
			"query": q,
			"count": len(hits),
			"hits":  hits,
		}},
		Sections: sections,
		FullText: string(rawJSON),
		Excerpt:  summary.String(),
	}
	return r.finish(rec, o)
}
