package knowledgeprobe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOfflineScientificParsersAndGuards(t *testing.T) {
	// 1. OpenAlex inverted index reconstruction
	inv := map[string][]int{
		"Vancomycin": {0},
		"inhibits":   {1},
		"biofilm":    {2},
		"growth.":    {3},
	}
	if got := ReconstructOpenAlexAbstract(inv); got != "Vancomycin inhibits biofilm growth." {
		t.Fatalf("OpenAlex abstract mismatch: got %q", got)
	}

	// 2. Crossref container DOI & retraction detection
	containerJSON := []byte(`{"message":{"type":"journal-issue","title":["Supplement <i>1</i>"]}}`)
	title, wt, ret, err := ParseCrossrefWork(containerJSON)
	if err != nil || wt != "journal-issue" || title != "Supplement 1" || ret {
		t.Fatalf("ParseCrossrefWork container mismatch: title=%q wt=%q ret=%v err=%v", title, wt, ret, err)
	}
	retractJSON := []byte(`{"message":{"type":"journal-article","title":["Study X"],"update-to":[{"type":"retraction"}]}}`)
	_, _, ret2, err := ParseCrossrefWork(retractJSON)
	if err != nil || !ret2 {
		t.Fatalf("expected retraction detection, got ret=%v err=%v", ret2, err)
	}

	// 3. PubMed XML with unlabeled lead + inline <i>/<sup>
	pmXML := []byte(`<PubmedArticleSet><PubmedArticle><MedlineCitation><Article>
		<ArticleTitle>Effects on <i>S. aureus</i></ArticleTitle>
		<Abstract>
			<AbstractText>Unlabeled lead sentence.</AbstractText>
			<AbstractText Label="METHODS">Cells at 10<sup>6</sup> CFU/mL.</AbstractText>
		</Abstract>
		<PublicationTypeList><PublicationType>Journal Article</PublicationType></PublicationTypeList>
	</Article></MedlineCitation></PubmedArticle></PubmedArticleSet>`)
	pTitle, pSecs, pRet, err := ParsePubMedXML(pmXML)
	if err != nil || pTitle != "Effects on S. aureus" || len(pSecs) != 2 || pRet {
		t.Fatalf("ParsePubMedXML failed: title=%q secs=%+v ret=%v err=%v", pTitle, pSecs, pRet, err)
	}
	if !strings.Contains(pSecs[1].Content, "10^6") {
		t.Fatalf("expected superscript preserved in %q", pSecs[1].Content)
	}

	// 4. Europe PMC JATS XML Methods extraction
	jats := []byte(`<article><front><article-meta><title-group><article-title>Biofilm Assay</article-title></title-group>
		<abstract><p>Short abstract.</p></abstract></article-meta></front>
		<body><sec><title>Materials and Methods</title><p>100 uL per well in 96-well plates.</p></sec></body></article>`)
	jTitle, jSecs, err := ParseJATSXML(jats)
	if err != nil || jTitle != "Biofilm Assay" || len(jSecs) != 2 || jSecs[1].Title != "Materials and Methods" {
		t.Fatalf("ParseJATSXML failed: title=%q secs=%+v err=%v", jTitle, jSecs, err)
	}

	// 5. Fake PDF (HTTP 200 HTML) rejection + Readability Probe
	if IsValidPDF([]byte("<html>Cloudflare challenge</html>")) {
		t.Fatalf("expected HTML to fail IsValidPDF")
	}
	if ok, _ := ProbeTextReadability("Normal 正常实验文本 10 mg/mL"); !ok {
		t.Fatalf("expected normal text to pass ProbeTextReadability")
	}
	if ok, _ := ProbeTextReadability("\uE001\uE002\uE003\uFFFD\uE004\uE005"); ok {
		t.Fatalf("expected PUA/replacement mojibake to fail ProbeTextReadability")
	}

	// 6. SSRF loopback rejection
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret-local"))
	}))
	defer ts.Close()
	r := NewRouter(nil)
	if _, err := r.Read(context.Background(), ts.URL); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected SSRF block on %s, got err=%v", ts.URL, err)
	}

	// 7. source:// spillover cache & section pagination
	rec := r.Store.Put(&SourceRecord{
		URI:      "pmc://PMC999",
		Kind:     "jats_xml",
		Title:    "Cached",
		Sections: jSecs,
		FullText: "full text body",
	})
	sec, err := r.Store.ReadSection(rec.SourceID, "materials_and_methods", 0, 50)
	if err != nil || !strings.Contains(sec, "100 uL") {
		t.Fatalf("ReadSection failed: sec=%q err=%v", sec, err)
	}
}

func TestLiveScientificEndpoints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r := NewRouter(nil)

	cases := []struct {
		name string
		uri  string
	}{
		{"LitSearch_Biofilm", "source://search/lit?q=Staphylococcus+aureus+biofilm+vancomycin"},
		{"EuropePMC_JATS", "pmc://PMC7096075"},
		{"PubMed_XML", "pmid://32015508"},
		{"DOI_Crossref_OpenAlex", "doi://10.1038/s41586-020-2012-7"},
		{"SciCrunch_RRID", "rrid://AB_90755"},
		{"PubChem_MW", "pubchem://vancomycin"},
		{"Web_Trafilatura_ARRIVE", "https://arriveguidelines.org/arrive-guidelines/study-design/1b/explanation"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			rec, err := r.Read(ctx, tc.uri)
			elapsed := time.Since(start)
			if err != nil {
				t.Logf("LIVE_PROBE [%s] uri=%s latency=%s ERROR=%v", tc.name, tc.uri, elapsed, err)
				t.Fail()
				return
			}
			metaJSON, _ := json.Marshal(rec.Metadata)
			t.Logf("LIVE_PROBE [%s] source_id=%s kind=%s latency=%s bytes=%d title=%q sections=%d meta=%s excerpt=%q",
				tc.name, rec.SourceID, rec.Kind, elapsed, rec.ByteLen, truncateRunes(rec.Title, 80), len(rec.Sections), string(metaJSON), truncateRunes(rec.Excerpt, 160))

			// Verify cached `source://` re-read works
			reloaded, err2 := r.Read(ctx, rec.SourceID)
			if err2 != nil || reloaded.SHA256 != rec.SHA256 {
				t.Fatalf("source:// re-read mismatch: err=%v", err2)
			}
		})
	}
}
