package source

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// LitHit is one Europe PMC literature-search result.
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

func cleanTitle(s string) string {
	return stripXMLTags(html.UnescapeString(s))
}

func (r *Router) handleLitSearch(ctx context.Context, rawURI string, o ReadOptions) (*SourceRecord, error) {
	q, err := resolveQuery(rawURI, o)
	if err != nil {
		return nil, err
	}
	base := baseOr(r.Config.EuropePMCBase, defaultEuropePMCBase)
	epmcURL := base + "/search?query=" + url.QueryEscape(q) + "&format=json&pageSize=5&resultType=core"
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
				ID        string `json:"id"`
				Source    string `json:"source"`
				PMID      string `json:"pmid"`
				PMCID     string `json:"pmcid"`
				DOI       string `json:"doi"`
				Title     string `json:"title"`
				PubYear   string `json:"pubYear"`
				IsOpenAcc string `json:"isOpenAccess"`
				InEPMC    string `json:"inEPMC"`
				PubType   string `json:"pubType"`
			} `json:"result"`
		} `json:"resultList"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	hits := make([]LitHit, 0, len(parsed.ResultList.Result))
	var summary strings.Builder
	for i, item := range parsed.ResultList.Result {
		yr := 0
		fmt.Sscanf(item.PubYear, "%d", &yr)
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
			Title:        cleanTitle(item.Title),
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
		FetchedAt: nowUTC(),
		Title:     "Literature Search: " + q,
		Metadata: Metadata{Extra: map[string]any{
			"query": q,
			"count": len(hits),
			"hits":  hits,
		}},
		FullText: string(rawJSON),
		Excerpt:  summary.String(),
	}
	return r.finish(rec, o)
}

// --- PubMed pmid:// ---------------------------------------------------------

func (r *Router) readPMID(ctx context.Context, pmid string, o ReadOptions) (*SourceRecord, error) {
	base := baseOr(r.Config.PubMedBase, defaultPubMedBase)
	u := base + "?db=pubmed&id=" + url.QueryEscape(pmid) + "&retmode=xml&tool=" +
		url.QueryEscape(r.toolName()) + "&email=" + url.QueryEscape(r.email())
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
		FetchedAt: nowUTC(),
		Title:     title,
		Metadata: Metadata{
			PMID:         pmid,
			PMCID:        pmcid,
			Retracted:    retracted,
			PeerReviewed: !retracted,
		},
		Sections: sections,
		FullText: strings.TrimSpace(full.String()),
	}
	return r.finish(rec, o)
}

func (r *Router) lookupPMCID(ctx context.Context, id string) (string, error) {
	base := baseOr(r.Config.IDConvBase, defaultIDConvBase)
	u := base + "/?ids=" + url.QueryEscape(id) + "&format=json&tool=" +
		url.QueryEscape(r.toolName()) + "&email=" + url.QueryEscape(r.email())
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

// ParsePubMedXML handles unlabeled lead AbstractText and inline
// <i>/<sup>/<sub> formatting (^ and _ markers).
func ParsePubMedXML(raw []byte) (title string, sections []Section, retracted bool, err error) {
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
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
		sections = append(sections, Section{ID: secID, Title: curLabel, Content: txt, ByteLen: len(txt)})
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
				if strings.Contains(strings.ToLower(strings.TrimSpace(buf.String())), "retracted") {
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

// --- Europe PMC JATS pmc:// --------------------------------------------------

func (r *Router) readPMC(ctx context.Context, pmcid string, o ReadOptions) (*SourceRecord, error) {
	if !strings.HasPrefix(strings.ToUpper(pmcid), "PMC") {
		pmcid = "PMC" + pmcid
	}
	base := baseOr(r.Config.EuropePMCBase, defaultEuropePMCBase)
	u := base + "/" + url.PathEscape(pmcid) + "/fullTextXML"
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
		FetchedAt: nowUTC(),
		Title:     title,
		Metadata: Metadata{
			PMCID:        pmcid,
			PeerReviewed: true,
			Extra:        map[string]any{"section_count": len(sections)},
		},
		Sections: sections,
		FullText: strings.TrimSpace(full.String()),
	}
	return r.finish(rec, o)
}

// ParseJATSXML extracts article title, abstract, and top-level body sections.
// Nested <sec> content is folded into its top-level parent; HTML entities in
// CharData are decoded by encoding/xml.
func ParseJATSXML(raw []byte) (title string, sections []Section, err error) {
	dec := xml.NewDecoder(strings.NewReader(string(raw)))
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
		sections = append(sections, Section{ID: id, Title: secTitle, Content: txt, ByteLen: len(txt)})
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

// --- DOI doi:// (Crossref + OpenAlex) ----------------------------------------

var articleTypes = map[string]bool{
	"journal-article":     true,
	"proceedings-article": true,
	"posted-content":      true,
	"book-chapter":        true,
	"report":              true,
	"dissertation":        true,
	"peer-review":         true,
}

func (r *Router) readDOI(ctx context.Context, doi string, o ReadOptions) (*SourceRecord, error) {
	crBase := baseOr(r.Config.CrossrefBase, defaultCrossrefBase)
	body, _, status, err := r.getBytes(ctx, crBase+"/"+url.PathEscape(doi), "application/json")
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

	abstract := ""
	oaBase := baseOr(r.Config.OpenAlexBase, defaultOpenAlexBase)
	oaURL := oaBase + "/https://doi.org/" + doi + "?mailto=" + url.QueryEscape(r.email())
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
	var sections []Section
	if abstract != "" {
		sections = []Section{{ID: "abstract", Title: "Abstract", Content: abstract, ByteLen: len(abstract)}}
	}
	rec := &SourceRecord{
		URI:       "doi://" + doi,
		Kind:      "paper_meta",
		Trust:     TrustUntrustedExternal,
		FetchedAt: nowUTC(),
		Title:     title,
		Metadata: Metadata{
			DOI:          doi,
			PMCID:        pmcid,
			Retracted:    retracted,
			PeerReviewed: crType == "journal-article" || crType == "proceedings-article",
			IsPreprint:   crType == "posted-content",
			Extra:        map[string]any{"type": crType},
		},
		Sections: sections,
		FullText: fullText,
	}
	return r.finish(rec, o)
}

// ParseCrossrefWork extracts title, work type, and retraction flags
// (update-to entries mentioning retraction, or a is-retracted-by relation).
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
		title = cleanTitle(env.Message.Title[0])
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

// ReconstructOpenAlexAbstract rebuilds abstract text from an inverted index.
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

// --- SciCrunch RRID rrid:// ---------------------------------------------------

func (r *Router) readRRID(ctx context.Context, id string, o ReadOptions) (*SourceRecord, error) {
	if !strings.HasPrefix(strings.ToUpper(id), "RRID:") {
		id = "RRID:" + id
	}
	base := baseOr(r.Config.SciCrunchBase, defaultSciCrunchBase)
	u := base + "/" + url.PathEscape(id) + ".json"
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
		FetchedAt: nowUTC(),
		Title:     title,
		Metadata:  Metadata{Extra: map[string]any{"rrid": id}},
		FullText:  string(body),
	}
	return r.finish(rec, o)
}

// --- PubChem pubchem:// -------------------------------------------------------

func (r *Router) readPubChem(ctx context.Context, name string, o ReadOptions) (*SourceRecord, error) {
	base := baseOr(r.Config.PubChemBase, defaultPubChemBase)
	u := base + "/" + url.PathEscape(name) + "/property/MolecularFormula,MolecularWeight,CanonicalSMILES/JSON"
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
				CID              int    `json:"CID"`
				MolecularFormula string `json:"MolecularFormula"`
				MolecularWeight  any    `json:"MolecularWeight"`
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
		FetchedAt: nowUTC(),
		Title:     fmt.Sprintf("%s (%s)", name, p.MolecularFormula),
		Metadata: Metadata{Extra: map[string]any{
			"cid":              p.CID,
			"molecular_weight": p.MolecularWeight,
			"formula":          p.MolecularFormula,
		}},
		FullText: full,
	}
	return r.finish(rec, o)
}
