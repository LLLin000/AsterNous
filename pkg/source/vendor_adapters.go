package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// --- Auto-detection helpers for Cellosaurus & Addgene -------------------------

var (
	rePureCVCL   = regexp.MustCompile(`(?i)^(?:RRID:\s*)?(CVCL_[A-Za-z0-9]{4,8})$`)
	reAddgeneTxt = regexp.MustCompile(`(?i)^addgene\s*#?(\d{3,7})$`)
	reAddgeneNum = regexp.MustCompile(`^\d{3,7}$`)

	// Curated set of widely used biomedical cell lines (normalized lowercase,
	// spaces/hyphens/slashes folded) for 0ms auto-detection without false positives
	// on common reagent names (PBS, BSA, DMSO, SDS, EDTA, Tris).
	knownCellLines = map[string]bool{
		"hek293": true, "hek293t": true, "hek293ft": true, "hek293f": true, "293t": true, "293ft": true,
		"hela": true, "helas3": true, "a549": true, "mcf7": true, "mcf10a": true,
		"raw2647": true, "nih3t3": true, "balb3t3": true, "3t3l1": true,
		"jurkat": true, "thp1": true, "u87": true, "u87mg": true, "u251": true, "u251mg": true,
		"shsy5y": true, "hepg2": true, "huh7": true, "hct116": true, "sw480": true, "sw620": true,
		"ht29": true, "caco2": true, "pc3": true, "lncap": true, "du145": true,
		"mdamb231": true, "mdamb468": true, "t47d": true, "bt474": true, "skbr3": true,
		"k562": true, "hl60": true, "u937": true, "raji": true, "daudi": true,
		"huvec": true, "vero": true, "veroe6": true, "cho": true, "chok1": true,
		"mdck": true, "b16": true, "b16f10": true, "pc12": true, "bv2": true,
		"a375": true, "skov3": true, "miapaca2": true, "bxpc3": true, "panc1": true,
		"h1299": true, "h460": true, "beas2b": true, "l929": true, "n2a": true, "neuro2a": true,
		"cos7": true, "h9c2": true, "c2c12": true, "ins1": true, "min6": true,
		"a2780": true, "4t1": true, "ct26": true, "mc38": true, "gl261": true,
		"sknsh": true, "ags": true, "mkn45": true, "sgc7901": true, "hk2": true,
		"nrk": true, "rbl2h3": true, "el4": true, "j774a1": true, "karpas299": true,
		"ht1080": true, "u2os": true, "saos2": true, "calu3": true, "h1975": true,
		"rpe1": true, "htert": true, "imr90": true, "wi38": true, "bhk21": true,
	}
)

func foldCellLineToken(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// detectCellLineQuery reports whether raw looks like a Cellosaurus accession
// (CVCL_xxxx) or a known cell line name (e.g. HEK293T, HeLa, A549, RAW 264.7).
func detectCellLineQuery(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if m := rePureCVCL.FindStringSubmatch(trimmed); m != nil {
		return strings.ToUpper(m[1]), true
	}
	// Strip optional trailing "细胞" / "细胞株" / "细胞系" / "cell line" qualifier.
	cand := trimmed
	for _, sfx := range []string{"细胞株", "细胞系", "细胞", " cell line", " cells"} {
		if strings.HasSuffix(strings.ToLower(cand), sfx) {
			cand = strings.TrimSpace(cand[:len(cand)-len(sfx)])
			break
		}
	}
	if cand == "" || len([]rune(cand)) > 24 {
		return "", false
	}
	// Reject pure CJK or overly noisy strings.
	hasASCII := false
	for _, r := range cand {
		if r > 127 {
			return "", false
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			hasASCII = true
		}
	}
	if !hasASCII {
		return "", false
	}
	folded := foldCellLineToken(cand)
	if knownCellLines[folded] {
		return cand, true
	}
	return "", false
}

// detectAddgeneID extracts a numeric plasmid ID from "Addgene #48138",
// "Addgene 48138", "addgene://48138", or an addgene.org/<id>/ URL.
func detectAddgeneID(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "addgene://") {
		rest := strings.Trim(strings.TrimPrefix(uriRest(trimmed), "#"), "/ \t")
		if reAddgeneNum.MatchString(rest) {
			return rest, true
		}
		return "", false
	}
	if m := reAddgeneTxt.FindStringSubmatch(trimmed); m != nil {
		return m[1], true
	}
	if u, err := url.Parse(trimmed); err == nil && hostMatches(u.Hostname(), "addgene.org") {
		if m := reURLAddgene.FindStringSubmatch(u.Path); m != nil {
			return m[1], true
		}
	}
	return "", false
}

func isCSTHost(host string) bool {
	return hostMatches(host, "cellsignal.com", "cellsignal.cn", "cst-c.com.cn")
}

// --- Tier 1: Cellosaurus API (cellosaurus://) ---------------------------------

type cellosaurusResponse struct {
	Cellosaurus struct {
		CellLineList []struct {
			AccessionList []struct {
				Value string `json:"value"`
				Type  string `json:"type"`
			} `json:"accession-list"`
			NameList []struct {
				Value string `json:"value"`
				Type  string `json:"type"`
			} `json:"name-list"`
			Category string `json:"category"`
			Sex      string `json:"sex"`
			Species  []struct {
				Label string `json:"label"`
			} `json:"species-list"`
			Diseases []struct {
				Label string `json:"label"`
			} `json:"disease-list"`
			Comments []struct {
				Category string `json:"category"`
				Text     string `json:"text"`
			} `json:"comment-list"`
		} `json:"cell-line-list"`
	} `json:"Cellosaurus"`
}

func (r *Router) readCellosaurus(ctx context.Context, query string, o ReadOptions) (*SourceRecord, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("cellosaurus: empty query")
	}
	base := baseOr(r.Config.CellosaurusBase, defaultCellosaurusBase)
	u := base + "?q=" + url.QueryEscape(q) + "&format=json&rows=1&fields=id,ac,sy,sx,ca,ox,di,cc"
	body, _, status, err := r.getBytes(ctx, u, "application/json")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("cellosaurus http %d", status)
	}
	var parsed cellosaurusResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("cellosaurus decode: %w", err)
	}
	if len(parsed.Cellosaurus.CellLineList) == 0 {
		return nil, fmt.Errorf("cellosaurus: no match for %q", q)
	}
	cl := parsed.Cellosaurus.CellLineList[0]

	var name, ac string
	for _, nm := range cl.NameList {
		if nm.Type == "identifier" && strings.TrimSpace(nm.Value) != "" {
			name = strings.TrimSpace(nm.Value)
			break
		}
	}
	if name == "" && len(cl.NameList) > 0 {
		name = strings.TrimSpace(cl.NameList[0].Value)
	}
	if name == "" {
		name = q
	}
	for _, a := range cl.AccessionList {
		if a.Type == "primary" && strings.TrimSpace(a.Value) != "" {
			ac = strings.TrimSpace(a.Value)
			break
		}
	}
	if ac == "" && len(cl.AccessionList) > 0 {
		ac = strings.TrimSpace(cl.AccessionList[0].Value)
	}

	var species, diseases, warnings []string
	for _, sp := range cl.Species {
		if l := strings.TrimSpace(sp.Label); l != "" {
			species = append(species, l)
		}
	}
	for _, di := range cl.Diseases {
		if l := strings.TrimSpace(di.Label); l != "" {
			diseases = append(diseases, l)
		}
	}
	for _, cc := range cl.Comments {
		catL := strings.ToLower(cc.Category)
		txt := strings.TrimSpace(cc.Text)
		if txt == "" {
			continue
		}
		if strings.Contains(catL, "problematic") || strings.Contains(catL, "misident") || strings.Contains(catL, "contamin") {
			warnings = append(warnings, txt)
		}
	}

	var notesParts []string
	if len(species) > 0 {
		notesParts = append(notesParts, "Species: "+strings.Join(species, "; "))
	}
	if len(diseases) > 0 {
		notesParts = append(notesParts, "Disease: "+strings.Join(diseases, "; "))
	}
	if cat := strings.TrimSpace(cl.Category); cat != "" {
		notesParts = append(notesParts, "Category: "+cat)
	}
	if sx := strings.TrimSpace(cl.Sex); sx != "" {
		notesParts = append(notesParts, "Sex: "+sx)
	}
	if len(warnings) > 0 {
		notesParts = append(notesParts, "⚠ Problematic: "+strings.Join(warnings, "; "))
	}
	notes := strings.Join(notesParts, " | ")

	productURL := ""
	if ac != "" {
		productURL = "https://www.cellosaurus.org/" + ac
	}
	extra := map[string]any{
		"accession":   ac,
		"name":        name,
		"category":    cl.Category,
		"sex":         cl.Sex,
		"species":     species,
		"diseases":    diseases,
		"warnings":    warnings,
		"notes":       notes,
		"product_url": productURL,
	}
	full := fmt.Sprintf("Cell line: %s\nRRID: %s\n%s", name, ac, notes)
	rec := &SourceRecord{
		URI:       "cellosaurus://" + q,
		Kind:      "cell_line_cellosaurus",
		Trust:     TrustUntrustedExternal,
		FetchedAt: nowUTC(),
		Title:     name,
		Metadata:  Metadata{Extra: extra},
		FullText:  strings.TrimSpace(full),
	}
	return r.finish(rec, o)
}

func (s *ReagentLookupService) fetchCellosaurus(ctx context.Context, query string, p *ReagentProfile) error {
	rec, err := s.router.Read(ctx, "cellosaurus://"+query)
	if err != nil {
		return err
	}
	p.ItemType = "biosample"
	p.SampleKind = "细胞株"
	setField(p, "itemType", ProvAPI, true)
	setField(p, "sampleKind", ProvAPI, true)

	if rec.Title != "" {
		p.Name = rec.Title
		setField(p, "name", ProvAPI, true)
	}
	if rec.Metadata.Extra != nil {
		if ac := stringField(rec.Metadata.Extra["accession"]); ac != "" {
			p.RRID = ac
			setField(p, "rrid", ProvAPI, true)
		}
		if u := stringField(rec.Metadata.Extra["product_url"]); u != "" {
			p.ProductURL = u
			setField(p, "productUrl", ProvAPI, true)
		}
		if notes := stringField(rec.Metadata.Extra["notes"]); notes != "" {
			p.Notes = notes
		}
	}
	if shouldOverwrite(p.Sources["storageTemp"], p.StorageTemp != "", ProvAPI) {
		p.StorageTemp = "-196°C"
		setField(p, "storageTemp", ProvAPI, true)
	}
	p.AdapterName = "Cellosaurus API"
	p.AdapterTier = AdapterTierAPI
	p.SourceLabel = "Cellosaurus API"
	return nil
}

// --- Tier 1/2: Addgene Direct (addgene://) ------------------------------------

func (r *Router) readAddgene(ctx context.Context, rawID string, o ReadOptions) (*SourceRecord, error) {
	id := strings.Trim(strings.TrimPrefix(strings.TrimSpace(rawID), "#"), "/")
	if !reAddgeneNum.MatchString(id) {
		return nil, fmt.Errorf("addgene: invalid plasmid id %q", rawID)
	}
	base := baseOr(r.Config.AddgeneBase, defaultAddgeneBase)
	fetchURL := base + "/" + id + "/"
	if !r.Config.AllowPrivateIPs && r.Config.HTTPClient == nil && !isLoopbackHost(fetchURL) {
		if err := checkSSRFURL(ctx, fetchURL); err != nil {
			return nil, err
		}
	}
	body, _, status, err := r.getBytes(ctx, fetchURL, "text/html,application/xhtml+xml,*/*")
	if err != nil {
		return nil, err
	}
	if status == 403 || status == 429 || status == 503 || isChallengeHTML(body) {
		return nil, fmt.Errorf("addgene anti-bot challenge http %d", status)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("addgene http %d", status)
	}
	canonicalURL := "https://www.addgene.org/" + id + "/"
	profile := parseAddgeneHTML(body, canonicalURL, id)
	rawJSON, _ := json.MarshalIndent(profile, "", "  ")
	rec := &SourceRecord{
		URI:       "addgene://" + id,
		Kind:      "plasmid_addgene",
		Trust:     TrustUntrustedExternal,
		FetchedAt: nowUTC(),
		Title:     profile.Name,
		Excerpt:   formatReagentProfileSummary(profile),
		Metadata: Metadata{Extra: map[string]any{
			"profile":         profile,
			"reagent_profile": profile,
			"plasmid_id":      id,
			"product_url":     canonicalURL,
		}},
		FullText: string(rawJSON),
	}
	return r.finish(rec, o)
}

var (
	reAddgenePlasmidName = regexp.MustCompile(`(?is)<span[^>]*class="[^"]*plasmid-name[^"]*"[^>]*>(.*?)</span>`)
	reAddgeneFieldBlock  = regexp.MustCompile(`(?is)<div[^>]*class="[^"]*field-label[^"]*"[^>]*>(.*?)</div>\s*<div[^>]*class="[^"]*field-content[^"]*"[^>]*>(.*?)</div>`)
	reAddgeneLIField     = regexp.MustCompile(`(?is)<li[^>]*class="[^"]*field[^"]*"[^>]*>\s*<div[^>]*class="[^"]*field-label[^"]*"[^>]*>(.*?)</div>\s*(?:<ul[^>]*>)?(.*?)(?:</ul>)?\s*</li>`)
)

func parseAddgeneHTML(htmlBytes []byte, canonicalURL, id string) ReagentProfile {
	p := ReagentProfile{
		ItemType:    "biosample",
		SampleKind:  "质粒",
		Vendor:      "Addgene",
		CatalogNo:   "#" + id,
		StorageTemp: "-20°C",
		ProductURL:  canonicalURL,
		AdapterName: "Addgene 直连",
		AdapterTier: AdapterTierDirect,
		SourceLabel: "Addgene 直连",
		Sources: map[string]FieldProvenance{
			"itemType":    ProvJSONLD,
			"sampleKind":  ProvJSONLD,
			"vendor":      ProvJSONLD,
			"catalogNo":   ProvJSONLD,
			"storageTemp": ProvKBModel,
			"productUrl":  ProvURLRule,
		},
	}

	s := string(htmlBytes)

	// 1. Plasmid name.
	if m := reAddgenePlasmidName.FindStringSubmatch(s); m != nil {
		if nm := cleanAddgeneText(m[1]); nm != "" {
			p.Name = nm
			setField(&p, "name", ProvJSONLD, true)
		}
	}
	if p.Name == "" {
		if m := reH1Tag.FindSubmatch(htmlBytes); m != nil {
			if nm := cleanAddgeneText(string(m[1])); nm != "" {
				p.Name = nm
				setField(&p, "name", ProvJSONLD, true)
			}
		}
	}
	if p.Name == "" {
		meta := ExtractMetaTags(htmlBytes)
		if og := meta["og:title"]; og != "" {
			og = strings.TrimPrefix(strings.TrimSpace(strings.TrimSuffix(og, "| Addgene")), "Addgene:")
			if nm := cleanAddgeneText(og); nm != "" {
				p.Name = nm
				setField(&p, "name", ProvJSONLD, true)
			}
		}
	}
	if p.Name == "" {
		if m := reTitleTag.FindSubmatch(htmlBytes); m != nil {
			tt := cleanAddgeneText(string(m[1]))
			tt = strings.TrimSpace(strings.TrimPrefix(tt, "Addgene:"))
			tt = strings.TrimSpace(strings.TrimSuffix(tt, "| Addgene"))
			if tt != "" {
				p.Name = tt
				setField(&p, "name", ProvJSONLD, true)
			}
		}
	}

	// 2. Collect structured key-value pairs from Addgene DOM patterns + generic table/dl KV lines.
	fields := map[string]string{}
	recordKV := func(k, v string) {
		k = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(cleanAddgeneText(k), ":")))
		v = cleanAddgeneText(v)
		if k == "" || v == "" {
			return
		}
		if _, exists := fields[k]; !exists {
			fields[k] = v
		}
	}

	for _, m := range reAddgeneFieldBlock.FindAllStringSubmatch(s, -1) {
		recordKV(m[1], m[2])
	}
	for _, m := range reAddgeneLIField.FindAllStringSubmatch(s, -1) {
		recordKV(m[1], m[2])
	}
	for _, ln := range htmlToKVLines(htmlBytes) {
		if lbl, val, ok := parseKVLine(ln); ok {
			recordKV(lbl, val)
		}
	}

	findField := func(keys ...string) string {
		for _, want := range keys {
			wantL := strings.ToLower(want)
			if v, ok := fields[wantL]; ok && v != "" {
				return v
			}
		}
		for _, want := range keys {
			wantL := strings.ToLower(want)
			for k, v := range fields {
				if strings.Contains(k, wantL) && v != "" {
					return v
				}
			}
		}
		return ""
	}

	var notes []string
	if v := findField("bacterial resistance"); v != "" {
		notes = append(notes, "Resistance: "+v)
	}
	if v := findField("growth temperature", "growth temp"); v != "" {
		notes = append(notes, "Growth Temp: "+v)
	}
	if v := findField("growth strain"); v != "" {
		notes = append(notes, "Strain: "+v)
	}
	if v := findField("vector backbone", "backbone"); v != "" {
		notes = append(notes, "Backbone: "+v)
	}
	if v := findField("total vector size (bp)", "total vector size", "vector size (bp)"); v != "" {
		if !strings.Contains(strings.ToLower(v), "bp") {
			v += " bp"
		}
		notes = append(notes, "Total Size: "+v)
	}
	if v := findField("insert size (bp)", "insert size"); v != "" {
		if !strings.Contains(strings.ToLower(v), "bp") {
			v += " bp"
		}
		notes = append(notes, "Insert Size: "+v)
	}
	if v := findField("depositing lab", "depositor"); v != "" {
		notes = append(notes, "Depositor: "+v)
	}
	if len(notes) > 0 {
		p.Notes = strings.Join(notes, " | ")
	}
	return p
}

func cleanAddgeneText(raw string) string {
	txt := reAnyTag.ReplaceAllString(raw, " ")
	txt = html.UnescapeString(txt)
	txt = strings.ReplaceAll(txt, "\u00a0", " ")
	return strings.Join(strings.Fields(txt), " ")
}

func (s *ReagentLookupService) fetchAddgene(ctx context.Context, id string, p *ReagentProfile) error {
	if !s.router.Config.AllowPrivateIPs && s.router.Config.HTTPClient == nil {
		base := baseOr(s.router.Config.AddgeneBase, defaultAddgeneBase)
		if !isLoopbackHost(base) {
			if err := checkSSRFURL(ctx, base+"/"+id+"/"); err != nil {
				return fmt.Errorf("%w: %v", errSSRFBlocked, err)
			}
		}
	}
	if err := s.limiter.wait(ctx, "addgene.org", s.minHostInterval); err != nil {
		return err
	}
	rec, err := s.router.Read(ctx, "addgene://"+id)
	if err != nil {
		if strings.Contains(err.Error(), "anti-bot") {
			p.NeedsTextPaste = true
			p.Notice = noticeBotWallPasteSuggest
			p.AdapterName = "Addgene 直连"
			p.AdapterTier = AdapterTierDirect
			return nil
		}
		return err
	}
	if rec.Metadata.Extra != nil {
		if prof, ok := rec.Metadata.Extra["profile"].(ReagentProfile); ok {
			mergeProfiles(p, prof)
			p.ItemType = "biosample"
			p.SampleKind = "质粒"
			p.AdapterName = "Addgene 直连"
			p.AdapterTier = AdapterTierDirect
			p.SourceLabel = "Addgene 直连"
			if prof.Notes != "" {
				p.Notes = prof.Notes
			}
			return nil
		}
	}
	return fmt.Errorf("addgene: empty profile for %s", id)
}

// --- Tier 2: CST Verified Direct Adapter --------------------------------------

var (
	reCSTStorageSection = regexp.MustCompile(`(?is)<(?:div|section|tr|p)\b[^>]*>[^<]*(?:storage|储存|保存)[^<]*</(?:th|dt|h[2-5]|strong|b|span|div)>([\s\S]{0,600})`)
	reCSTBareCat        = regexp.MustCompile(`^#?(\d{3,6})[TSLtsl]?$`)
)

func stripCSTSizeSuffix(cat string) (string, bool) {
	m := reCSTBareCat.FindStringSubmatch(strings.TrimSpace(cat))
	if m == nil {
		return "", false
	}
	return m[1], true
}

func (s *ReagentLookupService) fetchCSTByCatalog(ctx context.Context, numID string, p *ReagentProfile) error {
	base := baseOr(s.router.Config.CSTBase, defaultCSTBase)
	fetchURL := base + "/products/" + numID
	p.Vendor = "CST"
	p.CatalogNo = numID
	p.AdapterName = "CST 专精适配"
	p.AdapterTier = AdapterTierDirect
	if !s.router.Config.AllowPrivateIPs && s.router.Config.HTTPClient == nil && !isLoopbackHost(fetchURL) {
		if err := checkSSRFURL(ctx, fetchURL); err != nil {
			return fmt.Errorf("%w: %v", errSSRFBlocked, err)
		}
	}
	u, err := url.Parse(fetchURL)
	if err != nil {
		return err
	}
	if err := s.limiter.wait(ctx, u.Hostname(), s.minHostInterval); err != nil {
		return err
	}
	body, _, status, err := s.router.getBytes(ctx, fetchURL, "text/html,application/xhtml+xml,*/*")
	if err != nil {
		p.ProductURL = "https://www.cellsignal.com/products/" + numID
		p.NeedsTextPaste = true
		p.Notice = noticeBotWallPasteSuggest
		return nil
	}
	if status == 403 || status == 429 || status == 503 || isChallengeHTML(body) || status != http.StatusOK {
		p.ProductURL = "https://www.cellsignal.com/products/" + numID
		p.NeedsTextPaste = true
		p.Notice = noticeBotWallPasteSuggest
		return nil
	}
	extracted := extractCSTProfile(body, fetchURL)
	mergeProfiles(p, extracted)
	// Ensure canonical JSON-LD ProductURL (or cellsignal.com fallback) wins over fetchURL when CSTBase is overridden.
	if extracted.ProductURL != "" {
		p.ProductURL = extracted.ProductURL
		if p.Sources["productUrl"] == "" {
			setField(p, "productUrl", ProvJSONLD, true)
		}
	} else if p.ProductURL == "" {
		p.ProductURL = "https://www.cellsignal.com/products/" + numID
	}
	if !p.NeedsTextPaste {
		p.SourceLabel = "CST 专精适配"
	}
	return nil
}

func extractCSTProfile(htmlBytes []byte, pageURL string) ReagentProfile {
	p := ExtractReagentFromHTML(htmlBytes, pageURL)
	p.Vendor = "CST"
	setField(&p, "vendor", ProvJSONLD, true)
	p.AdapterName = "CST 专精适配"
	p.AdapterTier = AdapterTierDirect
	p.SourceLabel = "CST 专精适配"

	var skus []string
	var host, mwKDa, reactivity, applications, sensitivity, storageBuf string
	seenSKU := map[string]bool{}

	products := ExtractJSONLDProducts(htmlBytes)
	for _, prod := range products {
		if pid := stringField(prod["productID"]); pid != "" {
			p.CatalogNo = pid
			setField(&p, "catalogNo", ProvJSONLD, true)
		}
		if nm := stringField(prod["name"]); nm != "" {
			p.Name = cleanProductTitle(nm)
			setField(&p, "name", ProvJSONLD, true)
		}
		collectSKU := func(om map[string]any) {
			if sku := stringField(om["sku"]); sku != "" && !seenSKU[sku] {
				seenSKU[sku] = true
				skus = append(skus, sku)
			}
		}
		switch off := prod["offers"].(type) {
		case map[string]any:
			collectSKU(off)
		case []any:
			for _, it := range off {
				if om, ok := it.(map[string]any); ok {
					collectSKU(om)
				}
			}
		}
		if u := stringField(prod["url"]); u != "" && strings.HasPrefix(strings.ToLower(u), "http") {
			p.ProductURL = strings.TrimSpace(u)
			setField(&p, "productUrl", ProvJSONLD, true)
		}
		if props, ok := prod["additionalProperty"].([]any); ok {
			for _, it := range props {
				pm, ok := it.(map[string]any)
				if !ok {
					continue
				}
				k := strings.ToUpper(strings.TrimSpace(stringField(pm["name"])))
				v := strings.TrimSpace(stringField(pm["value"]))
				if k == "" || v == "" {
					continue
				}
				switch {
				case strings.Contains(k, "SOURCE") || strings.Contains(k, "HOST"):
					host = v
				case strings.Contains(k, "MW") || strings.Contains(k, "MOLECULAR WEIGHT"):
					mwKDa = v
					// CST antibody MW(kDa) values must always be formatted as kDa, never g/mol.
					if strings.Contains(strings.ToLower(v), "kda") {
						p.MolecularWeight = v
						setField(&p, "mw", ProvJSONLD, true)
					} else if strings.Contains(k, "KDA") || p.MolecularWeight == "" || strings.HasSuffix(strings.ToLower(p.MolecularWeight), "g/mol") {
						p.MolecularWeight = v + " kDa"
						setField(&p, "mw", ProvJSONLD, true)
					}
				case strings.Contains(k, "REACTIV"):
					reactivity = v
				case strings.Contains(k, "APPLICATION"):
					applications = v
				case strings.Contains(k, "SENSITIV"):
					sensitivity = v
				case strings.Contains(k, "STORAGE"):
					storageBuf = v
				}
			}
		}
	}

	// Normalize catalogNo from URL if productID wasn't populated.
	if p.CatalogNo == "" && pageURL != "" {
		if cls := parseProductURL(pageURL); cls.CatalogNo != "" {
			p.CatalogNo = cls.CatalogNo
			setField(&p, "catalogNo", ProvURLRule, true)
		}
	}

	// Run our 19 KB extractor specifically on the Storage section (plus JSON-LD storage prop).
	var storageTexts []string
	if storageBuf != "" {
		storageTexts = append(storageTexts, "Storage: "+storageBuf)
	}
	if m := reCSTStorageSection.FindSubmatch(htmlBytes); m != nil {
		cleaned := cleanAddgeneText(string(m[1]))
		if cleaned != "" {
			storageTexts = append(storageTexts, "Storage: "+cleaned)
			if storageBuf == "" {
				storageBuf = truncateRunes(cleaned, 160)
			}
		}
	}
	if len(storageTexts) > 0 {
		sp := ExtractReagentFromPastedText(strings.Join(storageTexts, "\n"), "")
		if sp.StorageTemp != "" && p.StorageTemp == "" {
			p.StorageTemp = sp.StorageTemp
			setField(&p, "storageTemp", ProvKBModel, true)
		}
		if sp.LightSensitive && !p.LightSensitive {
			p.LightSensitive = true
			setField(&p, "lightSensitive", ProvKBModel, true)
		}
	}

	// Build concise CST antibody Notes summary.
	var parts []string
	if host != "" {
		parts = append(parts, "Host: "+host)
	}
	if mwKDa != "" {
		lbl := mwKDa
		if !strings.Contains(strings.ToLower(lbl), "kda") {
			lbl += " kDa"
		}
		parts = append(parts, "MW: "+lbl)
	}
	if reactivity != "" {
		parts = append(parts, "Reactivity: "+reactivity)
	}
	if applications != "" {
		parts = append(parts, "Applications: "+applications)
	}
	if sensitivity != "" {
		parts = append(parts, "Sensitivity: "+sensitivity)
	}
	if len(skus) > 0 {
		parts = append(parts, "SKUs: "+strings.Join(skus, "/"))
	}
	if len(parts) > 0 {
		p.Notes = strings.Join(parts, " | ")
	}
	return p
}

// --- Tier 3: Sanctioned Cross-Source Pivot (0ms skip of doomed HTTP GET) -------

func (s *ReagentLookupService) executeTierPasteLookup(ctx context.Context, spec vendorSpec, cls InputClassification, p *ReagentProfile) {
	// 1. Antibody/cell vendors: ONLY query SciCrunch with a genuine RRID (never bare catalogNo).
	if (spec.PivotRRID || isAntibodyOrCellVendor(cls.Vendor, cls.CatalogNo)) && isRealRRID(cls.RRID) {
		_ = s.fetchRRID(ctx, cls.RRID, p)
	}

	// 2. Small-molecule / general chemical vendors: sanctioned PubChem API pivot.
	pivotedPubChem := false
	if spec.PivotPubChem {
		cas, slug := extractChemicalPivotFromURL(cls.ProductURL)
		if cas != "" {
			if p.CAS == "" {
				p.CAS = cas
				setField(p, "cas", ProvURLRule, true)
			}
			if err := s.fetchPubChem(ctx, cas, p); err == nil {
				pivotedPubChem = true
			}
		} else if slug != "" {
			if err := s.fetchPubChem(ctx, slug, p); err == nil {
				pivotedPubChem = true
			}
		}
	}

	p.AdapterTier = AdapterTierPaste
	if pivotedPubChem {
		p.AdapterName = spec.ShortName + " · PubChem+粘贴"
		p.NeedsTextPaste = true
		p.Notice = fmt.Sprintf("该官网启用了反爬/动态保护，已通过 PubChem API 自动补全分子信息（%s）；储存温度/规格/有效期请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析", spec.ShortName)
		return
	}

	p.AdapterName = spec.Capability.Name
	if p.Name == "" || p.StorageTemp == "" || p.PackUnit == "" {
		p.NeedsTextPaste = true
		p.Notice = noticeBotWallPasteSuggest
	}
}

// --- Tier 3: 9 High-Frequency Vendor Ctrl+A Paste Adapters --------------------

type pasteNoiseRule struct {
	exact    map[string]bool
	contains []string
}

var commonPasteNoise = pasteNoiseRule{
	exact: map[string]bool{
		"首页": true, "登录": true, "注册": true, "免费注册": true, "请登录": true,
		"购物车": true, "我的订单": true, "个人中心": true, "联系我们": true, "关于我们": true,
		"帮助中心": true, "隐私政策": true, "法律声明": true, "网站地图": true, "返回顶部": true,
		"收藏": true, "分享": true, "立即购买": true, "加入购物车": true, "在线客服": true,
		"home": true, "sign in": true, "log in": true, "login": true, "register": true,
		"my account": true, "cart": true, "shopping cart": true, "checkout": true,
		"contact us": true, "about us": true, "support": true, "help": true,
		"privacy policy": true, "terms of use": true, "cookie policy": true, "accept all cookies": true,
		"back to top": true, "add to cart": true, "order now": true, "request a quote": true,
	},
	contains: []string{
		"copyright ©", "copyright (c)", "all rights reserved", "icp备", "公网安备",
		"营业执照", "微信扫码", "关注公众号", "客服热线", "we use cookies", "manage cookie",
		"skip to main content", "skip to content", "breadcrumb",
	},
}

func isPasteNoiseLine(ln string) bool {
	s := strings.TrimSpace(ln)
	if s == "" {
		return true
	}
	low := strings.ToLower(s)
	if commonPasteNoise.exact[low] {
		return true
	}
	for _, c := range commonPasteNoise.contains {
		if strings.Contains(low, c) {
			return true
		}
	}
	// Very short punctuation-only divider lines (e.g. ">>>", "---", "|").
	hasContent := false
	for _, r := range s {
		if isCJK(r) || isASCIIAlnumRune(r) {
			hasContent = true
			break
		}
	}
	return !hasContent
}

func stripPasteNoiseLines(lines []string) []string {
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		if isPasteNoiseLine(ln) {
			continue
		}
		out = append(out, ln)
	}
	return out
}

// detectPasteAdapter identifies which of the 9 high-frequency vendor paste
// adapters matches the pasted text (and optional pageURL).
func detectPasteAdapter(rawLower, pageURL string) (adapterID, adapterName, canonical string) {
	if pageURL != "" {
		if u, err := url.Parse(pageURL); err == nil {
			if spec, ok := lookupVendorSpecByHost(u.Hostname()); ok && spec.SkipHTTP {
				switch spec.Capability.ID {
				case "takara", "neb":
					return "takara_neb", "Takara/NEB · 本地粘贴解析", spec.CanonicalName
				case "beyotime", "vazyme", "solarbio", "mce", "aladdin", "sigma", "thermo", "abcam":
					return spec.Capability.ID, spec.ShortName + " · 本地粘贴解析", spec.CanonicalName
				default:
					return spec.Capability.ID, spec.Capability.Name, spec.CanonicalName
				}
			}
		}
	}

	checks := []struct {
		id, name, canonical string
		tokens              []string
		shortTokens         []string
	}{
		{"beyotime", "碧云天 · 本地粘贴解析", "Beyotime", []string{"beyotime", "碧云天"}, nil},
		{"vazyme", "诺唯赞 · 本地粘贴解析", "Vazyme", []string{"vazyme", "诺唯赞", "chamq", "hiscript"}, nil},
		{"solarbio", "索莱宝 · 本地粘贴解析", "Solarbio", []string{"solarbio", "索莱宝"}, nil},
		{"mce", "MCE · 本地粘贴解析", "MedChemExpress", []string{"medchemexpress"}, []string{"mce"}},
		{"aladdin", "阿拉丁 · 本地粘贴解析", "Aladdin", []string{"aladdin", "阿拉丁", "aladdinsci"}, nil},
		{"sigma", "Sigma/Merck · 本地粘贴解析", "Sigma-Aldrich", []string{"sigma-aldrich", "sigma aldrich", "milliporesigma", "merck millipore", "默克", "西格玛"}, []string{"sigma", "merck"}},
		{"thermo", "Thermo/Gibco · 本地粘贴解析", "Thermo Fisher", []string{"thermofisher", "thermo fisher", "invitrogen", "gibco", "赛默飞", "fisher scientific"}, nil},
		{"abcam", "Abcam · 本地粘贴解析", "Abcam", []string{"abcam", "艾博抗", "mabcam"}, nil},
		{"takara_neb", "Takara/NEB · 本地粘贴解析", "Takara", []string{"takarabio", "takara", "clontech", "宝生物", "宝日医", "new england biolabs"}, []string{"neb"}},
	}

	for _, c := range checks {
		for _, tok := range c.tokens {
			if strings.Contains(rawLower, tok) {
				if c.id == "takara_neb" && (strings.Contains(rawLower, "new england biolabs")) {
					return c.id, c.name, "NEB"
				}
				return c.id, c.name, c.canonical
			}
		}
		for _, stok := range c.shortTokens {
			if hasWordBoundary(rawLower, stok) {
				if c.id == "takara_neb" && stok == "neb" {
					return c.id, c.name, "NEB"
				}
				return c.id, c.name, c.canonical
			}
		}
		if c.id == "mce" && reCatMCE.MatchString(rawLower) {
			return c.id, c.name, c.canonical
		}
	}
	return "", "", ""
}

// extractVendorPasteExtras extracts high-value vendor-specific fields from
// cleaned Ctrl+A lines (e.g. antibody Host/Reactivity/Dilution, MCE Solubility/Purity/Target)
// and writes them into Notes / CAS / CatalogNo / Vendor without overwriting
// higher-provenance fields.
func extractVendorPasteExtras(adapterID string, lines []string, p *ReagentProfile) {
	var noteParts []string
	seenNote := map[string]bool{}
	addNote := func(tag, val string) {
		val = truncateRunes(strings.TrimSpace(val), 100)
		if val == "" {
			return
		}
		key := tag + ":" + strings.ToLower(val)
		if seenNote[key] {
			return
		}
		seenNote[key] = true
		noteParts = append(noteParts, tag+": "+val)
	}

	for _, ln := range lines {
		lbl, val, hasKV := parseKVLine(ln)
		if !hasKV {
			continue
		}
		ll := strings.ToLower(lbl)
		switch {
		// Antibody fields (Abcam, Thermo, Sigma, Beyotime antibodies)
		case ll == "host" || ll == "host species" || ll == "source" || strings.Contains(ll, "宿主") || strings.Contains(ll, "种属来源"):
			addNote("Host", val)
		case strings.Contains(ll, "reactivity") || strings.Contains(ll, "反应性") || strings.Contains(ll, "交叉反应"):
			addNote("Reactivity", val)
		case strings.Contains(ll, "clonality") || strings.Contains(ll, "克隆性"):
			addNote("Clonality", val)
		case strings.Contains(ll, "isotype") || strings.Contains(ll, "亚型"):
			addNote("Isotype", val)
		case strings.Contains(ll, "dilution") || strings.Contains(ll, "稀释") || strings.Contains(ll, "应用") || strings.Contains(ll, "applications") || strings.Contains(ll, "tested applications"):
			addNote("App/Dilution", val)
		// Small-molecule fields (MCE, Aladdin, Sigma, Solarbio)
		case strings.Contains(ll, "solubility") || strings.Contains(ll, "溶解度") || strings.Contains(ll, "溶解性"):
			addNote("Solubility", val)
		case strings.Contains(ll, "purity") || strings.Contains(ll, "纯度"):
			addNote("Purity", val)
		case strings.Contains(ll, "target") || strings.Contains(ll, "靶点") || strings.Contains(ll, "pathway"):
			addNote("Target", val)
		case strings.Contains(ll, "grade") || strings.Contains(ll, "级别"):
			addNote("Grade", val)
		case adapterID == "takara_neb" && (strings.Contains(ll, "buffer") || strings.Contains(ll, "缓冲液")):
			addNote("Buffer", val)
		case adapterID == "mce" && (strings.Contains(ll, "cat") || strings.Contains(ll, "货号")):
			if m := reCatMCE.FindStringSubmatch(val); m != nil && p.CatalogNo == "" {
				p.CatalogNo = strings.ToUpper(m[1])
				setField(p, "catalogNo", ProvKBModel, true)
			}
		}
	}

	if len(noteParts) > 0 {
		extra := strings.Join(noteParts, " | ")
		if p.Notes == "" {
			p.Notes = extra
		} else if !strings.Contains(p.Notes, noteParts[0]) {
			p.Notes = p.Notes + " | " + extra
		}
	}
}
