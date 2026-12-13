package source

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func staticServer(t *testing.T, body string, ct string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestVaultContainment(t *testing.T) {
	root := t.TempDir()
	vault := filepath.Join(root, "vault")
	writeFile(t, filepath.Join(vault, "docs", "a.md"), "# Biofilm protocol\n100 uL per well.")
	writeFile(t, filepath.Join(root, "secret.txt"), "TOPSECRET")
	r := NewRouter(RouterConfig{VaultRoot: vault})
	ctx := context.Background()

	rec, err := r.Read(ctx, "vault://docs/a.md")
	if err != nil {
		t.Fatalf("vault read: %v", err)
	}
	if rec.Trust != TrustAuthoritativeLocal || !strings.Contains(rec.FullText, "100 uL") {
		t.Fatalf("unexpected vault record: trust=%q full=%q", rec.Trust, rec.FullText)
	}
	if _, err := r.Read(ctx, "asset://docs/a.md"); err != nil {
		t.Fatalf("asset read: %v", err)
	}
	for _, bad := range []string{
		"vault://../secret.txt",
		"vault://docs/../../secret.txt",
		"vault://..\\secret.txt",
		"vault:///etc/passwd",
		"vault://docs/missing.md",
	} {
		if _, err := r.Read(ctx, bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	// Symlink escaping the vault must be rejected (skip where unsupported).
	link := filepath.Join(vault, "escape.md")
	if err := os.Symlink(filepath.Join(root, "secret.txt"), link); err == nil {
		if _, err := r.Read(ctx, "vault://escape.md"); err == nil {
			t.Fatal("expected symlink escape rejection")
		}
	} else {
		t.Logf("symlink creation unsupported here, skipping escape check: %v", err)
	}
	// No VaultRoot configured.
	if _, err := NewRouter(RouterConfig{}).Read(ctx, "vault://docs/a.md"); err == nil {
		t.Fatal("expected error without VaultRoot")
	}
}

func TestSpilloverAndPagination(t *testing.T) {
	vault := t.TempDir()
	big := strings.Repeat("0123456789", 60) // 600 bytes
	writeFile(t, filepath.Join(vault, "big.txt"), big)
	spill := filepath.Join(t.TempDir(), "spill")
	r := NewRouter(RouterConfig{VaultRoot: vault, SpillDir: spill, SpillThresholdBytes: 100})
	ctx := context.Background()

	rec, err := r.Read(ctx, "vault://big.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Truncated || rec.FullText != "" || !strings.HasPrefix(rec.SourceID, "source://ref-") {
		t.Fatalf("expected truncated spill envelope, got truncated=%v id=%q fullLen=%d", rec.Truncated, rec.SourceID, len(rec.FullText))
	}
	if rec.ByteLen != len(big) || rec.SHA256 == "" || !strings.HasPrefix(rec.Excerpt, "0123456789") {
		t.Fatalf("bad envelope: byteLen=%d sha=%q excerpt=%q", rec.ByteLen, rec.SHA256, rec.Excerpt[:20])
	}
	if _, err := os.Stat(filepath.Join(spill, spillFileName(rec.SourceID))); err != nil {
		t.Fatalf("spill file missing: %v", err)
	}
	// Full re-read of the spilled record.
	full, err := r.Read(ctx, rec.SourceID)
	if err != nil || full.FullText != big || full.Truncated {
		t.Fatalf("spilled full read: err=%v len=%d truncated=%v", err, len(full.FullText), full.Truncated)
	}
	// Range pagination.
	page, err := r.Read(ctx, rec.SourceID, ReadOptions{Offset: 10, Limit: 5})
	if err != nil || page.FullText != big[10:15] || !page.Truncated {
		t.Fatalf("range page: err=%v got=%q truncated=%v", err, page.FullText, page.Truncated)
	}
	// Paginated direct read of the original URI.
	page2, err := r.Read(ctx, "vault://big.txt", ReadOptions{Offset: 595, Limit: 10})
	if err != nil || page2.FullText != big[595:] {
		t.Fatalf("direct range: err=%v got=%q", err, page2.FullText)
	}
	// A fresh Router over the same SpillDir can load the spilled record.
	r2 := NewRouter(RouterConfig{VaultRoot: vault, SpillDir: spill, SpillThresholdBytes: 100})
	again, err := r2.Read(ctx, rec.SourceID)
	if err != nil || again.FullText != big {
		t.Fatalf("spill reload: err=%v len=%d", err, len(again.FullText))
	}
	if _, err := r.Read(ctx, "source://ref-999"); err == nil {
		t.Fatal("expected error for unknown ref")
	}
}

func TestSectionPaginationViaPMC(t *testing.T) {
	jats := `<article><front><article-meta><title-group><article-title>Biofilm Assay</article-title></title-group>` +
		`<abstract><p>Short abstract.</p></abstract></article-meta></front>` +
		`<body><sec><title>Materials and Methods</title><p>100 uL per well in 96-well plates.</p>` +
		`<sec><title>Strains</title><p>S. aureus ATCC 25923.</p></sec></sec>` +
		`<sec><title>Results</title><p>Growth inhibited &lt;i&gt;in vitro&lt;/i&gt;.</p></sec></body></article>`
	srv := staticServer(t, jats, "application/xml")
	r := NewRouter(RouterConfig{EuropePMCBase: srv.URL})
	ctx := context.Background()

	rec, err := r.Read(ctx, "pmc://PMC12345")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "Biofilm Assay" || rec.Metadata.PMCID != "PMC12345" || len(rec.Sections) < 3 {
		t.Fatalf("bad pmc record: title=%q pmcid=%q sections=%+v", rec.Title, rec.Metadata.PMCID, rec.Sections)
	}
	if rec.Sections[1].Title != "Materials and Methods" || !strings.Contains(rec.Sections[1].Content, "Strains") {
		t.Fatalf("nested sec should fold into parent: %+v", rec.Sections[1])
	}
	page, err := r.Read(ctx, rec.SourceID, ReadOptions{Section: "materials_and_methods", Limit: 6})
	if err != nil || page.FullText != "100 uL" {
		t.Fatalf("section page: err=%v got=%q", err, page.FullText)
	}
	if _, err := r.Read(ctx, rec.SourceID, ReadOptions{Section: "nope"}); err == nil {
		t.Fatal("expected error for unknown section")
	}
}

func TestDOIContainerRetractionAndOpenAlex(t *testing.T) {
	ctx := context.Background()
	idconv := staticServer(t, `{"records":[{"pmcid":"PMC999"}]}`, "application/json")
	oa := staticServer(t, `{"abstract_inverted_index":{"Vancomycin":[0],"inhibits":[1],"biofilm":[2],"growth.":[3]}}`, "application/json")

	mkRouter := func(crBody string) *Router {
		cr := staticServer(t, crBody, "application/json")
		return NewRouter(RouterConfig{CrossrefBase: cr.URL, OpenAlexBase: oa.URL, IDConvBase: idconv.URL})
	}

	// Happy path: article type, reconstructed abstract.
	r := mkRouter(`{"message":{"type":"journal-article","title":["Study of <i>S. aureus</i>"]}}`)
	rec, err := r.Read(ctx, "doi://10.1000/test.1")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Metadata.DOI != "10.1000/test.1" || rec.Metadata.PMCID != "PMC999" || rec.Metadata.Retracted {
		t.Fatalf("bad doi metadata: %+v", rec.Metadata)
	}
	if !strings.Contains(rec.FullText, "Vancomycin inhibits biofilm growth.") || rec.Title != "Study of S. aureus" {
		t.Fatalf("bad doi record: title=%q full=%q", rec.Title, rec.FullText)
	}
	if !rec.Metadata.PeerReviewed || rec.Metadata.IsPreprint {
		t.Fatalf("bad flags: %+v", rec.Metadata)
	}

	// Container types are rejected.
	rBad := mkRouter(`{"message":{"type":"journal-issue","title":["Supplement 1"]}}`)
	if _, err := rBad.Read(ctx, "doi://10.1000/issue.1"); err == nil || !strings.Contains(err.Error(), "DOI_IS_CONTAINER") {
		t.Fatalf("expected DOI_IS_CONTAINER, got %v", err)
	}

	// Retraction via update-to.
	rRet := mkRouter(`{"message":{"type":"journal-article","title":["Bad Study"],"update-to":[{"type":"retraction"}]}}`)
	recRet, err := rRet.Read(ctx, "doi://10.1000/retracted.1")
	if err != nil || !recRet.Metadata.Retracted {
		t.Fatalf("expected retracted=true, err=%v meta=%+v", err, recRet.Metadata)
	}
	// Retraction via relation.
	rRet2 := mkRouter(`{"message":{"type":"journal-article","title":["Bad2"],"relation":{"is-retracted-by":[{"id":"10.1/x"}]}}}`)
	recRet2, err := rRet2.Read(ctx, "doi://10.1000/retracted.2")
	if err != nil || !recRet2.Metadata.Retracted {
		t.Fatalf("expected retracted via relation, err=%v meta=%+v", err, recRet2.Metadata)
	}
	// Preprint flagging.
	rPre := mkRouter(`{"message":{"type":"posted-content","title":["Preprint X"]}}`)
	recPre, err := rPre.Read(ctx, "doi://10.1101/2024.01.01")
	if err != nil || !recPre.Metadata.IsPreprint || recPre.Metadata.PeerReviewed {
		t.Fatalf("preprint flags: err=%v meta=%+v", err, recPre.Metadata)
	}
}

func TestPMID(t *testing.T) {
	pmXML := `<PubmedArticleSet><PubmedArticle><MedlineCitation><Article>` +
		`<ArticleTitle>Effects on S. aureus</ArticleTitle>` +
		`<Abstract><AbstractText>Lead abstract text.</AbstractText>` +
		`<AbstractText Label="METHODS">Dose 10<sup>6</sup> CFU, H<sub>2</sub>O vehicle.</AbstractText></Abstract>` +
		`<PublicationType>Journal Article</PublicationType>` +
		`</Article></MedlineCitation></PubmedArticle></PubmedArticleSet>`
	pubmed := staticServer(t, pmXML, "application/xml")
	idconv := staticServer(t, `{"records":[{"pmcid":"PMC777"}]}`, "application/json")
	r := NewRouter(RouterConfig{PubMedBase: pubmed.URL, IDConvBase: idconv.URL})

	rec, err := r.Read(context.Background(), "pmid://12345678")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "Effects on S. aureus" || len(rec.Sections) != 2 {
		t.Fatalf("bad pmid parse: title=%q sections=%+v", rec.Title, rec.Sections)
	}
	if !strings.Contains(rec.Sections[1].Content, "10^6") || !strings.Contains(rec.Sections[1].Content, "H_2O") {
		t.Fatalf("sup/sub not preserved: %q", rec.Sections[1].Content)
	}
	if rec.Metadata.PMID != "12345678" || rec.Metadata.PMCID != "PMC777" || rec.Metadata.Retracted {
		t.Fatalf("bad pmid metadata: %+v", rec.Metadata)
	}
}

func TestRRIDAndPubChem(t *testing.T) {
	ctx := context.Background()
	sci := staticServer(t, `{"hits":{"hits":[{"_source":{"item":{"name":"Anti-Staph Antibody"}}}]}}`, "application/json")
	rr := NewRouter(RouterConfig{SciCrunchBase: sci.URL})
	rec, err := rr.Read(ctx, "rrid://AB_283153")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "Anti-Staph Antibody" || rec.Metadata.Extra["rrid"] != "RRID:AB_283153" {
		t.Fatalf("bad rrid: title=%q meta=%+v", rec.Title, rec.Metadata)
	}

	pc := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":2519,"MolecularFormula":"C8H10N4O2","MolecularWeight":"194.19"}]}}`, "application/json")
	rp := NewRouter(RouterConfig{PubChemBase: pc.URL})
	prec, err := rp.Read(ctx, "pubchem://caffeine")
	if err != nil {
		t.Fatal(err)
	}
	if prec.Metadata.Extra["formula"] != "C8H10N4O2" || prec.Metadata.Extra["cid"] != 2519 {
		t.Fatalf("bad pubchem meta: %+v", prec.Metadata)
	}
	if !strings.Contains(prec.FullText, "194.19") {
		t.Fatalf("bad pubchem full: %q", prec.FullText)
	}
}

func TestLitSearchQueryAndOptsQuery(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultList":{"result":[
			{"id":"1","source":"MED","pmid":"111","pmcid":"PMC111","doi":"10.1/a","title":"Biofilm &lt;i&gt;in vitro&lt;/i&gt; study","pubYear":"2024","inEPMC":"Y","pubType":"Journal Article"},
			{"id":"2","source":"PPR","doi":"10.1101/b","title":"Preprint findings","pubYear":"2025","pubType":"Preprint"}
		]}}`))
	}))
	defer srv.Close()
	r := NewRouter(RouterConfig{EuropePMCBase: srv.URL})
	ctx := context.Background()

	rec, err := r.Read(ctx, "source://search/lit?q=Staphylococcus+biofilm")
	if err != nil {
		t.Fatal(err)
	}
	if gotQuery != "Staphylococcus biofilm" {
		t.Fatalf("server saw query %q", gotQuery)
	}
	if !strings.HasPrefix(rec.SourceID, "source://s-") || rec.Kind != "search_results" {
		t.Fatalf("bad search envelope: id=%q kind=%q", rec.SourceID, rec.Kind)
	}
	hits, ok := rec.Metadata.Extra["hits"].([]LitHit)
	if !ok || len(hits) != 2 {
		t.Fatalf("bad hits: %T %+v", rec.Metadata.Extra["hits"], rec.Metadata.Extra["hits"])
	}
	if hits[0].URI != "pmc://PMC111" || !hits[0].PeerReviewed || hits[0].IsPreprint || hits[0].Title != "Biofilm in vitro study" {
		t.Fatalf("bad hit0: %+v", hits[0])
	}
	if !hits[1].IsPreprint || hits[1].PeerReviewed {
		t.Fatalf("bad hit1 flags: %+v", hits[1])
	}
	if hits[1].URI != "doi://10.1101/b" {
		t.Fatalf("bad hit1 uri: %+v", hits[1])
	}

	// Structured query wins over a missing ?q= parameter.
	rec2, err := r.Read(ctx, "source://search/lit", ReadOptions{Query: "vancomycin tolerance"})
	if err != nil || gotQuery != "vancomycin tolerance" {
		t.Fatalf("opts.Query: err=%v serverQuery=%q rec=%v", err, gotQuery, rec2)
	}
	// And overrides a conflicting ?q=.
	if _, err := r.Read(ctx, "source://search/lit?q=wrong", ReadOptions{Query: "right"}); err != nil || gotQuery != "right" {
		t.Fatalf("opts.Query override: err=%v serverQuery=%q", err, gotQuery)
	}
	if _, err := r.Read(ctx, "source://search/lit"); err == nil {
		t.Fatal("expected error when no query anywhere")
	}
}

func TestVaultAndWebSearch(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	writeFile(t, filepath.Join(vault, "notes", "staph.md"), "Staphylococcus aureus biofilm grows on catheters.")
	writeFile(t, filepath.Join(vault, "other.md"), "Unrelated cooking notes.")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, outside, "biofilm secret outside vault")
	_ = os.Symlink(outside, filepath.Join(vault, "escape.txt")) // skipped by containment if created
	r := NewRouter(RouterConfig{VaultRoot: vault})

	rec, err := r.Read(ctx, "source://search/vault", ReadOptions{Query: "biofilm"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Trust != TrustAuthoritativeLocal || rec.Metadata.Extra["count"] != 1 {
		t.Fatalf("bad vault search: trust=%q meta=%+v sections=%+v", rec.Trust, rec.Metadata, rec.Sections)
	}
	if len(rec.Sections) == 0 || rec.Sections[0].Title != "notes/staph.md" {
		t.Fatalf("bad vault search sections: %+v", rec.Sections)
	}

	webPage := `<html><body>` +
		`<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Fpaper">Biofilm Paper</a>` +
		`<a class="result__snippet">A study of biofilms.</a>` +
		`</body></html>`
	ws := staticServer(t, webPage, "text/html")
	rw := NewRouter(RouterConfig{WebSearchBase: ws.URL})
	wrec, err := rw.Read(ctx, "source://search/web?q=biofilm")
	if err != nil {
		t.Fatal(err)
	}
	hits, ok := wrec.Metadata.Extra["hits"].([]WebHit)
	if !ok || len(hits) != 1 || hits[0].URL != "https://example.org/paper" || hits[0].Title != "Biofilm Paper" {
		t.Fatalf("bad web hits: %T %+v", wrec.Metadata.Extra["hits"], wrec.Metadata.Extra["hits"])
	}
}

func TestSSRFLoopbackBlock(t *testing.T) {
	srv := staticServer(t, "secret-local", "text/plain")
	r := NewRouter(RouterConfig{}) // default SSRF-safe client, no injected client
	_, err := r.Read(context.Background(), srv.URL+"/")
	if err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
		t.Fatalf("expected ssrf blocked for %s, got %v", srv.URL, err)
	}
	for _, u := range []string{"https://127.0.0.1:9/x", "http://[::1]:9/x", "https://169.254.169.254/latest/meta-data/"} {
		if _, err := r.Read(context.Background(), u); err == nil || !strings.Contains(err.Error(), "ssrf blocked") {
			t.Fatalf("expected ssrf blocked for %s, got %v", u, err)
		}
	}
	if !IsBlockedIP(net.ParseIP("10.0.0.5")) || !IsBlockedIP(net.ParseIP("192.168.1.1")) || IsBlockedIP(net.ParseIP("8.8.8.8")) {
		t.Fatal("IsBlockedIP RFC1918 check failed")
	}
}

func TestFakePDFAndRealPDF(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/fake.pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Cloudflare challenge</html>"))
	})
	mux.HandleFunc("/real.pdf", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.4\n" + strings.Repeat("x", 11*1024)))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r := NewRouter(RouterConfig{HTTPClient: srv.Client()})
	ctx := context.Background()

	if _, err := r.Read(ctx, srv.URL+"/fake.pdf"); err == nil || !strings.Contains(err.Error(), "FAKE_PDF") {
		t.Fatalf("expected FAKE_PDF rejection, got %v", err)
	}
	rec, err := r.Read(ctx, srv.URL+"/real.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Kind != "pdf_doc" || rec.Metadata.Extra["pdf_bytes"] == 0 || rec.ByteLen != rec.Metadata.Extra["pdf_bytes"] {
		t.Fatalf("bad pdf record: kind=%q meta=%+v byteLen=%d", rec.Kind, rec.Metadata, rec.ByteLen)
	}
	if IsValidPDF([]byte("<html>challenge</html>")) || !IsValidPDF([]byte("%PDF-"+strings.Repeat("a", MinPDFBytes))) {
		t.Fatal("IsValidPDF check failed")
	}
}

func TestWebHTMLExtractionAndGarbleProbe(t *testing.T) {
	page := `<html><head><title>My &lt;Paper&gt; Title</title><style>.x{color:red}</style></head>` +
		`<body><script>alert(1)</script><h1>Heading</h1><p>Normal 正常实验文本 10 mg/mL works.</p></body></html>`
	srv := staticServer(t, page, "text/html")
	ctx := context.Background()

	r := NewRouter(RouterConfig{HTTPClient: srv.Client()})
	rec, err := r.Read(ctx, srv.URL+"/article")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Title != "My <Paper> Title" || !strings.Contains(rec.FullText, "正常实验文本") || strings.Contains(rec.FullText, "alert") {
		t.Fatalf("bad default extraction: title=%q text=%q", rec.Title, rec.FullText)
	}
	if rec.Metadata.Extra["readable"] != true {
		t.Fatalf("expected readable=true, meta=%+v", rec.Metadata)
	}

	// Custom extractor is honored.
	r2 := NewRouter(RouterConfig{
		HTTPClient: srv.Client(),
		HTMLExtractor: func(b []byte, u string) (string, string, error) {
			return "Custom", "custom text", nil
		},
	})
	crec, err := r2.Read(ctx, srv.URL+"/article")
	if err != nil || crec.Title != "Custom" || crec.FullText != "custom text" {
		t.Fatalf("custom extractor: err=%v title=%q text=%q", err, crec.Title, crec.FullText)
	}

	// Garble probe (unit).
	if ok, _ := ProbeTextReadability("Normal 正常实验文本 10 mg/mL"); !ok {
		t.Fatal("normal text should be readable")
	}
	if ok, ratio := ProbeTextReadability("\uE001\uE002\uE003\uFFFD\uE004\uE005"); ok || ratio < 0.9 {
		t.Fatalf("PUA mojibake should fail: ok=%v ratio=%v", ok, ratio)
	}
	if ok, _ := ProbeTextReadability("   "); ok {
		t.Fatal("empty text should not be readable")
	}

	// Pure helper checks mirroring the PoC.
	if got := ReconstructOpenAlexAbstract(map[string][]int{"Vancomycin": {0}, "works": {1}}); got != "Vancomycin works" {
		t.Fatalf("ReconstructOpenAlexAbstract: %q", got)
	}
	title, wt, ret, err := ParseCrossrefWork([]byte(`{"message":{"type":"journal-issue","title":["Supplement <i>1</i>"]}}`))
	if err != nil || wt != "journal-issue" || title != "Supplement 1" || ret {
		t.Fatalf("ParseCrossrefWork: %q %q %v %v", title, wt, ret, err)
	}
}

func TestRouterErrors(t *testing.T) {
	r := NewRouter(RouterConfig{})
	ctx := context.Background()
	if _, err := r.Read(ctx, ""); err == nil {
		t.Fatal("empty URI should error")
	}
	if _, err := r.Read(ctx, "ftp://example.org/file"); err == nil || !strings.Contains(err.Error(), "unsupported URI scheme") {
		t.Fatalf("unsupported scheme: %v", err)
	}
	if _, err := r.Read(ctx, "source://search/unknown?q=x"); err == nil {
		t.Fatal("unknown search/<kind> should not resolve as a stored ref")
	}
}

func makeZlibPDF(t *testing.T, contentStream string, padToMin bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write([]byte(contentStream)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	if padToMin {
		pdf.WriteString("%" + strings.Repeat("x", 11*1024) + "\n")
	}
	pdf.WriteString("1 0 obj << /Length " + fmt.Sprint(buf.Len()) + " /Filter /FlateDecode >> stream\n")
	pdf.Write(buf.Bytes())
	pdf.WriteString("\nendstream endobj\n%%EOF\n")
	return pdf.Bytes()
}

func TestContentSerialization(t *testing.T) {
	ctx := context.Background()
	srv := staticServer(t, "<html><head><title>T</title></head><body>Hello content world</body></html>", "text/html")
	r := NewRouter(RouterConfig{HTTPClient: srv.Client()})
	rec, err := r.Read(ctx, srv.URL+"/a")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Truncated {
		t.Fatal("small read should not truncate")
	}
	b, _ := json.Marshal(rec)
	if !strings.Contains(string(b), `"content":"`) || !strings.Contains(string(b), "Hello content world") {
		t.Fatalf("unspilled https marshal missing content: %s", b)
	}
	// Paginated ref read: spill a big vault record, then page by offset.
	vault := t.TempDir()
	big := strings.Repeat("0123456789", 60)
	writeFile(t, filepath.Join(vault, "big.txt"), big)
	r2 := NewRouter(RouterConfig{VaultRoot: vault, SpillThresholdBytes: 100})
	env, err := r2.Read(ctx, "vault://big.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !env.Truncated {
		t.Fatal("expected truncated envelope")
	}
	eb, _ := json.Marshal(env)
	if strings.Contains(string(eb), `"content":"`) {
		// Note sections may carry content in headersOnly? headers cleared, so top-level content must be absent/empty.
		var m map[string]any
		_ = json.Unmarshal(eb, &m)
		if c, ok := m["content"].(string); ok && c != "" {
			t.Fatalf("truncated envelope content should be empty, got %q", c)
		}
	}
	page, err := r2.Read(ctx, env.SourceID, ReadOptions{Offset: 10, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	pb, _ := json.Marshal(page)
	var pm map[string]any
	_ = json.Unmarshal(pb, &pm)
	if pm["content"] != "01234" {
		t.Fatalf("paginated marshal content=%v page=%s", pm["content"], pb)
	}
	// Direct paginated read also carries slice content.
	direct, err := r2.Read(ctx, "vault://big.txt", ReadOptions{Offset: 595, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if direct.Content != big[595:] || direct.Content == "" {
		t.Fatalf("direct paginated content=%q", direct.Content)
	}
}

func TestExaProviderAndWebSearch(t *testing.T) {
	ctx := context.Background()
	var gotKey, gotMethod string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotKey = req.Header.Get("x-api-key")
		gotMethod = req.Method
		_ = json.NewDecoder(req.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"title":"Exa Paper","url":"https://example.org/exa","text":"Exa snippet text","publishedDate":"2024-01-02","score":0.9}]}`))
	}))
	defer srv.Close()

	p := &ExaProvider{APIKey: "secret-key", BaseURL: srv.URL}
	hits, err := p.Search(ctx, "biofilm", 3)
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != "secret-key" || gotMethod != http.MethodPost {
		t.Fatalf("exa req key=%q method=%q", gotKey, gotMethod)
	}
	if gotBody["query"] != "biofilm" || gotBody["numResults"] == float64(0) {
		t.Fatalf("exa body=%v", gotBody)
	}
	if contents, ok := gotBody["contents"].(map[string]any); !ok || contents["text"] != true {
		t.Fatalf("exa contents=%v", gotBody["contents"])
	}
	if len(hits) != 1 || hits[0].URL != "https://example.org/exa" || hits[0].Snippet != "Exa snippet text" || hits[0].PublishedDate != "2024-01-02" || hits[0].Score != 0.9 {
		t.Fatalf("exa hits=%+v", hits)
	}

	// Via Router with ExaAPIKey/ExaBaseURL.
	r := NewRouter(RouterConfig{ExaAPIKey: "k2", ExaBaseURL: srv.URL})
	rec, err := r.Read(ctx, "source://search/web?q=biofilm")
	if err != nil {
		t.Fatal(err)
	}
	wh, ok := rec.Metadata.Extra["hits"].([]WebHit)
	if !ok || len(wh) != 1 || wh[0].Title != "Exa Paper" {
		t.Fatalf("router exa hits=%#v", rec.Metadata.Extra["hits"])
	}
	if gotKey != "k2" {
		t.Fatalf("router exa key=%q", gotKey)
	}

	// Explicit SearchProvider takes precedence.
	stub := stubProvider{}
	r2 := NewRouter(RouterConfig{SearchProvider: stub, ExaAPIKey: "unused", ExaBaseURL: srv.URL})
	rec2, err := r2.Read(ctx, "source://search/web", ReadOptions{Query: "x"})
	if err != nil {
		t.Fatal(err)
	}
	wh2, _ := rec2.Metadata.Extra["hits"].([]WebHit)
	if len(wh2) != 1 || wh2[0].URL != "https://stub.example/*" && wh2[0].URL != "https://stub.example/a" {
		t.Fatalf("stub hits=%+v", wh2)
	}
}

type stubProvider struct{}

func (stubProvider) Search(ctx context.Context, q string, n int) ([]SearchHit, error) {
	return []SearchHit{{Title: "Stub", URL: "https://stub.example/a", Snippet: "s"}}, nil
}

func TestPDFTextExtractionWebAndVault(t *testing.T) {
	ctx := context.Background()
	content := "BT /F1 24 Tf 100 700 Td (Hello PDF World) Tj [(Biofilm) 10 ( grows)] TJ ET"
	pdfBytes := makeZlibPDF(t, content, true)
	// Direct extractor.
	text, readable, _ := ExtractPDFText(pdfBytes)
	if !readable || !strings.Contains(text, "Hello PDF World") || !strings.Contains(text, "Biofilm") {
		t.Fatalf("extract text=%q readable=%v", text, readable)
	}
	// https://
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(pdfBytes)
	}))
	defer srv.Close()
	r := NewRouter(RouterConfig{HTTPClient: srv.Client()})
	rec, err := r.Read(ctx, srv.URL+"/paper.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if rec.Metadata.Extra["pdf_extraction"] != "text" || !strings.Contains(rec.FullText, "Hello PDF World") || !strings.Contains(rec.Content, "Hello PDF World") {
		t.Fatalf("web pdf rec full=%q content=%q meta=%+v", rec.FullText, rec.Content, rec.Metadata.Extra)
	}
	// vault://manual.pdf (small, no padding needed)
	vault := t.TempDir()
	small := makeZlibPDF(t, content, false)
	if err := os.WriteFile(filepath.Join(vault, "manual.pdf"), small, 0o644); err != nil {
		t.Fatal(err)
	}
	rv := NewRouter(RouterConfig{VaultRoot: vault})
	vrec, err := rv.Read(ctx, "vault://manual.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if vrec.Metadata.Extra["pdf_extraction"] != "text" || !strings.Contains(vrec.FullText, "Biofilm") {
		t.Fatalf("vault pdf full=%q meta=%+v", vrec.FullText, vrec.Metadata.Extra)
	}
	// Scanned/empty PDF -> needs_vision, and fallback fills text.
	empty := makeZlibPDF(t, "BT ET", true)
	if _, readable, _ := ExtractPDFText(empty); readable {
		t.Fatal("empty pdf should not be readable")
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write(empty)
	}))
	defer srv2.Close()
	r2 := NewRouter(RouterConfig{HTTPClient: srv2.Client()})
	srec, err := r2.Read(ctx, srv2.URL+"/scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if srec.Metadata.Extra["needs_vision"] != "true" {
		t.Fatalf("scanned meta=%+v", srec.Metadata.Extra)
	}
	r3 := NewRouter(RouterConfig{HTTPClient: srv2.Client(), PDFVisionFallback: func(ctx context.Context, raw []byte, uri string) (string, error) {
		if len(raw) == 0 || !strings.HasPrefix(uri, "http") {
			return "", fmt.Errorf("bad fallback args")
		}
		return "vision extracted text", nil
	}})
	frec, err := r3.Read(ctx, srv2.URL+"/scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(frec.FullText, "vision extracted text") {
		t.Fatalf("vision fallback full=%q meta=%+v", frec.FullText, frec.Metadata.Extra)
	}
	// Vault scanned.
	if err := os.WriteFile(filepath.Join(vault, "scan.pdf"), makeZlibPDF(t, "BT ET", false), 0o644); err != nil {
		t.Fatal(err)
	}
	vscan, err := rv.Read(ctx, "vault://scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if vscan.Metadata.Extra["needs_vision"] != "true" {
		t.Fatalf("vault scanned meta=%+v", vscan.Metadata.Extra)
	}
}

func TestLitSearchFallbackAndWarnings(t *testing.T) {
	ctx := context.Background()

	// 1. EuropePMC times out -> falls back to OpenAlex, records timeout warning.
	slowEPMC := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slowEPMC.Close()

	oaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"https://openalex.org/W1","doi":"https://doi.org/10.1000/oa1","title":"OpenAlex Biofilm","publication_year":2024,"type":"article"}]}`))
	}))
	defer oaSrv.Close()

	r1 := NewRouter(RouterConfig{
		EuropePMCBase: slowEPMC.URL,
		OpenAlexBase:  oaSrv.URL,
		HTTPClient:    &http.Client{Timeout: 40 * time.Millisecond},
	})
	rec1, err := r1.Read(ctx, "source://search/lit?q=biofilm")
	if err != nil {
		t.Fatalf("expected OpenAlex fallback, got err: %v", err)
	}
	if rec1.Metadata.Extra["backend"] != "openalex" {
		t.Fatalf("backend=%v, want openalex", rec1.Metadata.Extra["backend"])
	}
	warnings, ok := rec1.Metadata.Extra["warnings"].([]string)
	if !ok || len(warnings) == 0 || !strings.Contains(strings.ToLower(warnings[0]), "timed out") {
		t.Fatalf("expected timeout warning, got %+v", rec1.Metadata.Extra["warnings"])
	}
	hits1, _ := rec1.Metadata.Extra["hits"].([]LitHit)
	if len(hits1) != 1 || hits1[0].URI != "doi://10.1000/oa1" || hits1[0].Source != "OPENALEX" {
		t.Fatalf("bad OpenAlex hits: %+v", hits1)
	}

	// 2. EuropePMC + OpenAlex fail -> falls back to Crossref.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer errSrv.Close()

	crSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":{"items":[{"DOI":"10.1000/cr1","title":["Crossref Study"],"type":"journal-article","published":{"date-parts":[[2023,5,1]]}}]}}`))
	}))
	defer crSrv.Close()

	r2 := NewRouter(RouterConfig{
		EuropePMCBase: errSrv.URL,
		OpenAlexBase:  errSrv.URL,
		CrossrefBase:  crSrv.URL,
	})
	rec2, err := r2.Read(ctx, "source://search/lit?q=biofilm")
	if err != nil {
		t.Fatalf("expected Crossref fallback, got err: %v", err)
	}
	if rec2.Metadata.Extra["backend"] != "crossref" {
		t.Fatalf("backend=%v, want crossref", rec2.Metadata.Extra["backend"])
	}
	hits2, _ := rec2.Metadata.Extra["hits"].([]LitHit)
	if len(hits2) != 1 || hits2[0].URI != "doi://10.1000/cr1" || hits2[0].Year != 2023 {
		t.Fatalf("bad Crossref hits: %+v", hits2)
	}

	// 3. All HTTP lit backends fail -> falls back to SearchProvider (Exa).
	r3 := NewRouter(RouterConfig{
		EuropePMCBase:  errSrv.URL,
		OpenAlexBase:   errSrv.URL,
		CrossrefBase:   errSrv.URL,
		SearchProvider: stubProvider{},
	})
	rec3, err := r3.Read(ctx, "source://search/lit?q=biofilm")
	if err != nil {
		t.Fatalf("expected SearchProvider fallback, got err: %v", err)
	}
	if rec3.Metadata.Extra["backend"] != "search_provider" {
		t.Fatalf("backend=%v, want search_provider", rec3.Metadata.Extra["backend"])
	}
	hits3, _ := rec3.Metadata.Extra["hits"].([]LitHit)
	if len(hits3) != 1 || hits3[0].URI != "https://stub.example/a" || hits3[0].Title != "Stub" {
		t.Fatalf("bad SearchProvider hits: %+v", hits3)
	}
}
