package source

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWebJSONLDAndMetaBeforeStrip(t *testing.T) {
	page := `<!doctype html><html><head>
		<meta property="og:title" content="RIPA Lysis Buffer (Strong) | Beyotime" />
		<meta property="og:site_name" content="Beyotime" />
		<meta name="description" content="规格：100 mL，-20°C保存，有效期12个月。" />
		<script type="application/ld+json">
		{
			"@context": "https://schema.org",
			"@graph": [
				{"@type": "WebPage", "name": "Ignored"},
				{
					"@type": "Product",
					"name": "RIPA Lysis Buffer (Strong)",
					"sku": "P0013B",
					"brand": {"@type": "Brand", "name": "Beyotime"},
					"description": "Strong lysis buffer for Western Blot.",
					"additionalProperty": [
						{"@type": "PropertyValue", "name": "Storage", "value": "-20°C"},
						{"@type": "PropertyValue", "name": "Size", "value": "100 mL"}
					]
				}
			]
		}
		</script>
		<script>window.__noise__ = "should be stripped";</script>
	</head><body><h1>RIPA Lysis Buffer (Strong)</h1><p>Body text.</p></body></html>`

	products := ExtractJSONLDProducts([]byte(page))
	if len(products) != 1 {
		t.Fatalf("expected 1 JSON-LD product, got %d", len(products))
	}
	if products[0]["sku"] != "P0013B" {
		t.Fatalf("expected sku P0013B, got %v", products[0]["sku"])
	}
	meta := ExtractMetaTags([]byte(page))
	if meta["og:title"] != "RIPA Lysis Buffer (Strong) | Beyotime" {
		t.Fatalf("bad og:title: %q", meta["og:title"])
	}
	if !strings.Contains(meta["description"], "100 mL") {
		t.Fatalf("bad meta description: %q", meta["description"])
	}

	title, text, err := DefaultHTMLExtract([]byte(page), "https://www.beyotime.com/product/P0013B.htm")
	if err != nil {
		t.Fatal(err)
	}
	if title != "RIPA Lysis Buffer (Strong) | Beyotime" {
		t.Fatalf("expected og:title fallback when <title> empty, got %q", title)
	}
	if strings.Contains(text, "__noise__") {
		t.Fatalf("script noise leaked into text: %q", text)
	}

	// Verify readWebURL populates jsonld_products and meta.
	srv := staticServer(t, page, "text/html; charset=utf-8")
	r := NewRouter(RouterConfig{AllowPrivateIPs: true})
	rec, err := r.Read(context.Background(), srv.URL+"/product/P0013B.htm")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := rec.Metadata.Extra["jsonld_products"].([]map[string]any); !ok {
		t.Fatalf("expected jsonld_products in SourceRecord.Metadata.Extra, got %#v", rec.Metadata.Extra)
	}
	if _, ok := rec.Metadata.Extra["meta"].(map[string]string); !ok {
		t.Fatalf("expected meta in SourceRecord.Metadata.Extra, got %#v", rec.Metadata.Extra)
	}
}

func TestClassifyReagentInputAndVendorURLs(t *testing.T) {
	// Plain names should NOT be lookupable.
	for _, raw := range []string{"", "PBS缓冲液", "10% SDS", "自配封闭液", "BSA", "Tris-HCl pH 7.4", "2024-12-3"} {
		cls := ClassifyReagentInput(raw)
		if cls.Kind != InputKindPlainName || cls.Lookupable {
			t.Errorf("expected plain_name/non-lookupable for %q, got %+v", raw, cls)
		}
	}

	// CAS valid vs invalid check digit.
	if cls := ClassifyReagentInput("67-68-5"); cls.Kind != InputKindCAS || !cls.Lookupable || cls.CAS != "67-68-5" {
		t.Errorf("expected valid CAS for 67-68-5, got %+v", cls)
	}
	if cls := ClassifyReagentInput("CAS: 151-21-3"); cls.Kind != InputKindCAS || cls.CAS != "151-21-3" {
		t.Errorf("expected valid CAS for CAS: 151-21-3, got %+v", cls)
	}
	if cls := ClassifyReagentInput("67-68-9"); cls.Kind == InputKindCAS {
		t.Errorf("invalid CAS check digit should NOT classify as CAS: %+v", cls)
	}

	// RRID.
	if cls := ClassifyReagentInput("RRID:AB_2315049"); cls.Kind != InputKindRRID || !cls.Lookupable || cls.RRID != "RRID:AB_2315049" {
		t.Errorf("bad RRID classification: %+v", cls)
	}

	// Catalog numbers.
	catCases := []struct {
		raw    string
		vendor string
		cat    string
	}{
		{"Takara RR820A", "Takara", "RR820A"},
		{"CST #4060", "Cell Signaling Technology", "4060"},
		{"CST 4060", "Cell Signaling Technology", "4060"},
		{"ab8245", "Abcam", "ab8245"},
		{"sc-47778", "Santa Cruz", "sc-47778"},
		{"HY-10001", "MedChemExpress", "HY-10001"},
		{"P0013B", "", "P0013B"},
		{"M0202S", "", "M0202S"},
		{"Q711-02", "", "Q711-02"},
	}
	for _, tc := range catCases {
		cls := ClassifyReagentInput(tc.raw)
		if cls.Kind != InputKindCatalogNo || !cls.Lookupable {
			t.Errorf("%q: expected catalog_no/lookupable, got %+v", tc.raw, cls)
			continue
		}
		if tc.vendor != "" && cls.Vendor != tc.vendor {
			t.Errorf("%q: expected vendor %q, got %q", tc.raw, tc.vendor, cls.Vendor)
		}
		if cls.CatalogNo != tc.cat {
			t.Errorf("%q: expected catalogNo %q, got %q", tc.raw, tc.cat, cls.CatalogNo)
		}
	}

	// Pasted text must NOT trigger external lookup prompt.
	pasted := "RIPA 裂解液\n货号：P0013B\n规格：100 mL\n储存条件：-20°C 避光保存"
	if cls := ClassifyReagentInput(pasted); cls.Kind != InputKindPastedText || cls.Lookupable {
		t.Errorf("expected pasted_text/non-lookupable, got %+v", cls)
	}

	// All 15 vendor URL parsers.
	urlCases := []struct {
		u      string
		vendor string
		cat    string
	}{
		{"https://www.cellsignal.com/products/primary-antibodies/phospho-akt-ser473-d9e-xp-rabbit-mab/4060", "Cell Signaling Technology", "4060"},
		{"https://www.takarabio.com/products/pcr/real-time-pcr/RR820A", "Takara", "RR820A"},
		{"https://www.neb.com/en-us/products/m0202-q5-high-fidelity-dna-polymerase", "NEB", "M0202"},
		{"https://www.abcam.com/en-us/products/primary-antibodies/beta-actin-antibody-mabcam-8226-loading-control-ab8226", "Abcam", "ab8226"},
		{"https://www.sigmaaldrich.com/US/en/product/sigma/a5441", "Sigma-Aldrich", "A5441"},
		{"https://www.thermofisher.com/order/catalog/product/A21202", "Thermo Fisher", "A21202"},
		{"https://www.medchemexpress.com/inhibitor/HY-10001.html", "MedChemExpress", "HY-10001"},
		{"https://www.beyotime.com/product/P0013B.htm", "Beyotime", "P0013B"},
		{"https://www.solarbio.com/goods-6159.html", "Solarbio", "6159"},
		{"https://www.vazyme.com/product/Q711-02.html", "Vazyme", "Q711-02"},
		{"https://www.aladdin-e.com/zh_cn/D103281.html", "Aladdin", "D103281"},
		{"https://www.macklin.cn/products/D806645", "Macklin", "D806645"},
		{"https://www.sangon.com/productDetail?productInfo.code=B548118", "Sangon", "B548118"},
		{"https://www.addgene.org/12260/", "Addgene", "12260"},
		{"https://www.atcc.org/products/htb-37", "ATCC", "HTB-37"},
	}
	for _, tc := range urlCases {
		cls := ClassifyReagentInput(tc.u)
		if cls.Kind != InputKindURL || !cls.Lookupable {
			t.Errorf("URL %s: expected url/lookupable, got %+v", tc.u, cls)
			continue
		}
		if cls.Vendor != tc.vendor {
			t.Errorf("URL %s: expected vendor %q, got %q", tc.u, tc.vendor, cls.Vendor)
		}
		if cls.CatalogNo != tc.cat {
			t.Errorf("URL %s: expected catalogNo %q, got %q", tc.u, tc.cat, cls.CatalogNo)
		}
	}
}

func TestReagentLookupCASAndRRIDAPIs(t *testing.T) {
	ctx := context.Background()
	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":679,"MolecularFormula":"C2H6OS","MolecularWeight":"78.13"}]}}`, "application/json")
	sciSrv := staticServer(t, `{"hits":{"hits":[{"_source":{
		"item":{
			"name":"Anti-Actin antibody [mAbcam 8226]",
			"curie":"RRID:AB_306371",
			"vendor":{"name":"Abcam"},
			"catalogNumber":"ab8226",
			"url":"https://www.abcam.com/ab8226"
		},
		"antibodies":{
			"host_organism":"mouse",
			"clonality":"monoclonal",
			"target_gene":"ACTB"
		}
	}}]}}`, "application/json")

	r := NewRouter(RouterConfig{
		PubChemBase:   pcSrv.URL,
		SciCrunchBase: sciSrv.URL,
	})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: filepath.Join(t.TempDir(), "reagent_cache.json"),
		Mode:      LookupModeManual,
	})

	// CAS -> PubChem.
	p, err := svc.Lookup(ctx, "67-68-5")
	if err != nil {
		t.Fatalf("CAS lookup failed: %v", err)
	}
	if p.CAS != "67-68-5" || p.MolecularFormula != "C2H6OS" || p.MolecularWeight != "78.13 g/mol" {
		t.Fatalf("unexpected PubChem profile: %+v", p)
	}
	if p.Sources["mw"] != ProvAPI || p.Sources["molecularFormula"] != ProvAPI || p.Sources["cas"] != ProvAPI {
		t.Fatalf("expected ProvAPI sources, got %+v", p.Sources)
	}

	// RRID -> SciCrunch.
	pr, err := svc.Lookup(ctx, "RRID:AB_306371")
	if err != nil {
		t.Fatalf("RRID lookup failed: %v", err)
	}
	if pr.RRID != "RRID:AB_306371" || pr.Vendor != "Abcam" || pr.CatalogNo != "ab8226" {
		t.Fatalf("unexpected RRID profile: %+v", pr)
	}
	if !strings.Contains(pr.Notes, "mouse") || !strings.Contains(pr.Notes, "monoclonal") {
		t.Fatalf("expected antibody notes, got %q", pr.Notes)
	}
	if pr.Sources["name"] != ProvAPI || pr.Sources["rrid"] != ProvAPI {
		t.Fatalf("expected ProvAPI sources for RRID, got %+v", pr.Sources)
	}

	// Router reagent:// dispatch (including raw RRID: with colon).
	rec, err := r.Read(ctx, "reagent://67-68-5")
	if err != nil {
		t.Fatalf("reagent:// dispatch failed: %v", err)
	}
	if rec.Kind != "reagent_profile" || !strings.Contains(rec.FullText, "C2H6OS") {
		t.Fatalf("unexpected reagent:// record: kind=%q full=%s", rec.Kind, rec.FullText)
	}
	recR, err := r.Read(ctx, "reagent://RRID:AB_306371")
	if err != nil {
		t.Fatalf("reagent://RRID: dispatch failed: %v", err)
	}
	if recR.Kind != "reagent_profile" || !strings.Contains(recR.FullText, "AB_306371") {
		t.Fatalf("unexpected reagent://RRID record: kind=%q full=%s", recR.Kind, recR.FullText)
	}
}

func TestBotWallSkipNeverHitsDirectHost(t *testing.T) {
	var hits atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if isHardBotWallHost(req.URL.Hostname()) {
				hits.Add(1)
				return nil, fmt.Errorf("BUG: attempted direct GET to bot-wall host %s", req.URL.Hostname())
			}
			// Simulate SciCrunch miss.
			return &http.Response{
				StatusCode: 404,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       http.NoBody,
			}, nil
		}),
	}
	r := NewRouter(RouterConfig{HTTPClient: client, SciCrunchBase: "https://mock-scicrunch.invalid"})
	svc := NewReagentLookupService(ReagentLookupConfig{Router: r})

	blockedURLs := []struct {
		u      string
		vendor string
		cat    string
	}{
		{"https://www.sigmaaldrich.com/US/en/product/sigma/a5441", "Sigma-Aldrich", "A5441"},
		{"https://www.merckmillipore.com/US/en/product/sigma/10744", "Sigma-Aldrich", "10744"},
		{"https://www.thermofisher.com/order/catalog/product/A21202", "Thermo Fisher", "A21202"},
		{"https://www.abcam.com/en-us/products/primary-antibodies/beta-actin-ab8226", "Abcam", "ab8226"},
		{"https://www.abcam.cn/products/primary-antibodies/beta-actin-ab8226.html", "Abcam", "ab8226"},
		{"https://www.fishersci.com/shop/products/demo/BP3991", "Thermo Fisher", "BP3991"},
	}
	for _, tc := range blockedURLs {
		p, err := svc.Lookup(context.Background(), tc.u)
		if err != nil {
			t.Fatalf("bot-wall fallback should not error for %s: %v", tc.u, err)
		}
		if !p.NeedsTextPaste {
			t.Errorf("%s: expected NeedsTextPaste=true", tc.u)
		}
		if p.Notice == "" || !strings.Contains(p.Notice, "反爬") {
			t.Errorf("%s: expected calm Chinese anti-bot notice, got %q", tc.u, p.Notice)
		}
		if p.Vendor != tc.vendor || p.CatalogNo != tc.cat {
			t.Errorf("%s: expected URL-parsed %s/%s, got %s/%s", tc.u, tc.vendor, tc.cat, p.Vendor, p.CatalogNo)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 direct GETs to hard bot-wall hosts, got %d", hits.Load())
	}
}

func TestOfflineModeZeroNetworkAndCacheWorks(t *testing.T) {
	var netCalls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			netCalls.Add(1)
			return nil, fmt.Errorf("unexpected outbound call to %s", req.URL.String())
		}),
	}
	cacheFile := filepath.Join(t.TempDir(), "reagent.json")
	r := NewRouter(RouterConfig{HTTPClient: client})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: cacheFile,
		Mode:      LookupModeOffline,
	})
	if svc.Mode() != LookupModeOffline {
		t.Fatalf("expected offline mode")
	}

	for _, q := range []string{
		"67-68-5",
		"RRID:AB_2315049",
		"https://www.beyotime.com/product/P0013B.htm",
		"Takara RR820A",
		"DMSO",
	} {
		p, err := svc.Lookup(context.Background(), q)
		if err != nil {
			t.Fatalf("offline lookup %q errored: %v", q, err)
		}
		if !strings.Contains(p.Notice, "离线模式") {
			t.Errorf("offline lookup %q missing notice, got %q", q, p.Notice)
		}
	}
	// Pasted text works fully offline without network.
	p, err := svc.Lookup(context.Background(), "名称：蛋白酶抑制剂\n规格：5×1 mL\n储存条件：-20°C 避光保存")
	if err != nil || p.StorageTemp != "-20°C" || !p.LightSensitive || p.PackQty != 5 || p.PackUnit != "mL" {
		t.Fatalf("offline pasted text failed: err=%v p=%+v", err, p)
	}
	if netCalls.Load() != 0 {
		t.Fatalf("expected 0 network calls in offline mode, got %d", netCalls.Load())
	}

	// Switch to manual, prime cache from mock PubChem, then verify disk cache hit in offline mode.
	svc.SetMode(LookupModeManual)
	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":679,"MolecularFormula":"C2H6OS","MolecularWeight":"78.13"}]}}`, "application/json")
	r2 := NewRouter(RouterConfig{PubChemBase: pcSrv.URL})
	svc2 := NewReagentLookupService(ReagentLookupConfig{Router: r2, CachePath: cacheFile, Mode: LookupModeManual})
	if _, err := svc2.Lookup(context.Background(), "67-68-5"); err != nil {
		t.Fatal(err)
	}
	// Fresh service reading same cachePath in OFFLINE mode must hit cache!
	svc3 := NewReagentLookupService(ReagentLookupConfig{Router: r, CachePath: cacheFile, Mode: LookupModeOffline})
	cached, err := svc3.Lookup(context.Background(), "67-68-5")
	if err != nil {
		t.Fatal(err)
	}
	if !cached.FromCache || cached.MolecularFormula != "C2H6OS" {
		t.Fatalf("expected disk cache hit in offline mode, got %+v", cached)
	}
	if netCalls.Load() != 0 {
		t.Fatalf("expected 0 calls on blocked client, got %d", netCalls.Load())
	}
}

func TestFriendlyHTMLJSONLDPlusKBAndChallengeAndRateLimit(t *testing.T) {
	htmlPage := `<!doctype html><html><head>
		<title>SYBR Green qPCR Mix | Vazyme</title>
		<script type="application/ld+json">
		{"@context":"https://schema.org","@type":"Product","name":"ChamQ SYBR qPCR Master Mix","sku":"Q711-02","brand":{"@type":"Brand","name":"Vazyme"}}
		</script>
	</head><body>
		<table>
			<tr><th>规格</th><td>5×1 mL</td></tr>
			<tr><th>运输条件</th><td>冰袋（4°C）</td></tr>
			<tr><th>储存条件</th><td>-20°C 避光保存</td></tr>
			<tr><th>有效期</th><td>12个月，开封后30天内用完</td></tr>
			<tr><th>分子量</th><td>78.13 g/mol</td></tr>
			<tr><th>CAS</th><td>67-68-5</td></tr>
		</table>
		<p>浓度：10 mg/mL。孵育温度 37°C，变性 95°C。</p>
		<a href="/sds/Q711-02.pdf">安全技术说明书 (SDS)</a>
	</body></html>`

	var reqCount atomic.Int32
	var reqTimes []time.Time
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqTimes = append(reqTimes, time.Now())
		mu.Unlock()
		reqCount.Add(1)
		if strings.Contains(r.URL.Path, "blocked") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<html><title>Attention Required! | Cloudflare</title></html>"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(htmlPage))
	}))
	defer srv.Close()

	r := NewRouter(RouterConfig{AllowPrivateIPs: true})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:          r,
		MinHostInterval: 120 * time.Millisecond, // fast deterministic test interval
		Mode:            LookupModeManual,
	})

	// 1. Friendly HTML -> JSON-LD + KB extraction + relative SDS link.
	p, err := svc.Lookup(context.Background(), srv.URL+"/product/Q711-02.html")
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "ChamQ SYBR qPCR Master Mix" || p.CatalogNo != "Q711-02" || p.Vendor != "Vazyme" {
		t.Fatalf("JSON-LD identity mismatch: %+v", p)
	}
	if p.Sources["name"] != ProvJSONLD || p.Sources["catalogNo"] != ProvJSONLD {
		t.Fatalf("expected ProvJSONLD for name/catalogNo, got %+v", p.Sources)
	}
	if p.StorageTemp != "-20°C" || !p.LightSensitive {
		t.Fatalf("expected -20°C + lightSensitive (ignoring shipping 4°C & assay 37°C), got temp=%q light=%v", p.StorageTemp, p.LightSensitive)
	}
	if p.PackQty != 5 || p.PackUnit != "mL" || !strings.Contains(p.VolumeNote, "5×1 mL") {
		t.Fatalf("expected 5 mL (5×1 mL) ignoring 10 mg/mL conc, got qty=%v unit=%q note=%q", p.PackQty, p.PackUnit, p.VolumeNote)
	}
	if p.ShelfLifeDays != 360 || p.OpenedShelfLifeDays != 30 {
		t.Fatalf("expected shelf=360 open=30, got shelf=%d open=%d", p.ShelfLifeDays, p.OpenedShelfLifeDays)
	}
	if p.CAS != "67-68-5" || p.MolecularWeight != "78.13 g/mol" {
		t.Fatalf("expected CAS/MW, got cas=%q mw=%q", p.CAS, p.MolecularWeight)
	}
	if p.SDSURL != srv.URL+"/sds/Q711-02.pdf" {
		t.Fatalf("expected resolved SDS URL, got %q", p.SDSURL)
	}
	if p.Sources["storageTemp"] != ProvKBModel || p.Sources["packQty"] != ProvKBModel {
		t.Fatalf("expected ProvKBModel for extracted specs, got %+v", p.Sources)
	}
	if !strings.Contains(p.SourceLabel, "JSON-LD") || !strings.Contains(p.SourceLabel, "KB解析") {
		t.Fatalf("unexpected sourceLabel: %q", p.SourceLabel)
	}

	// 2. HTTP 403 / Cloudflare challenge -> no retry, calm NeedsTextPaste fallback.
	beforeBlocked := reqCount.Load()
	pb, err := svc.Lookup(context.Background(), srv.URL+"/product/blocked.html")
	if err != nil {
		t.Fatalf("challenge page should degrade gracefully: %v", err)
	}
	if !pb.NeedsTextPaste || !strings.Contains(pb.Notice, "反爬") {
		t.Fatalf("expected NeedsTextPaste on 403 challenge, got %+v", pb)
	}
	if reqCount.Load()-beforeBlocked != 1 {
		t.Fatalf("expected exactly 1 request (no retry) on 403, got %d", reqCount.Load()-beforeBlocked)
	}

	// 3. Per-host rate limiter enforces >= MinHostInterval between consecutive hits.
	mu.Lock()
	if len(reqTimes) >= 2 {
		gap := reqTimes[1].Sub(reqTimes[0])
		if gap < 100*time.Millisecond {
			mu.Unlock()
			t.Fatalf("expected rate-limiter gap >= ~120ms, got %v", gap)
		}
	}
	mu.Unlock()

	// 4. Singleflight in-flight deduplication.
	beforeSF := reqCount.Load()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.Lookup(context.Background(), srv.URL+"/product/concurrent.html"); err != nil {
				t.Errorf("concurrent lookup failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if diff := reqCount.Load() - beforeSF; diff != 1 {
		t.Fatalf("expected singleflight dedupe (1 request for 5 concurrent callers), got %d", diff)
	}
}

func TestExtractorSpecsAndPerformance(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		wantTemp  string
		wantLight bool
		wantQty   float64
		wantUnit  string
		wantShelf int
		wantOpen  int
		wantCAS   string
		wantMW    string
	}{
		{
			name:      "Chinese LN2 cells",
			text:      "HeLa 细胞株\n品牌: ATCC\n货号: CCL-2\n规格: 5 vials\n储存条件: 液氮 (-196°C) 冻存\n有效期: 2年",
			wantTemp:  "-196°C",
			wantQty:   5,
			wantUnit:  "管",
			wantShelf: 730,
		},
		{
			name:      "English shipping vs storage",
			text:      "Anti-AKT Antibody\nCat. No.: 4060S\nShipped on dry ice (-80°C). Upon receipt, store at -20°C. Protect from light.\nSize: 100 μL\nConcentration: 1 mg/mL\nShelf life: 12 months. Once opened, stable for 30 days.",
			wantTemp:  "-20°C",
			wantLight: true,
			wantQty:   100,
			wantUnit:  "μL",
			wantShelf: 360,
			wantOpen:  30,
		},
		{
			name:      "4C non-light-sensitive",
			text:      "PBS Buffer\n规格: 500 mL\n储存条件: 2~8°C 冷藏，无需避光\n保质期: 6 months",
			wantTemp:  "4°C",
			wantLight: false,
			wantQty:   500,
			wantUnit:  "mL",
			wantShelf: 180,
		},
		{
			name:     "RT small molecule with MW & CAS",
			text:     "DMSO (Molecular Biology Grade)\nCAS: 67-68-5\nMolecular Weight: 78.13 Da\nShipping Weight: 1.5 kg\nPack Size: 25 mg\nStore at room temperature (15-25°C) in amber bottle.",
			wantTemp: "RT",
			wantLight: true,
			wantQty:  25,
			wantUnit: "mg",
			wantCAS:  "67-68-5",
			wantMW:   "78.13 g/mol",
		},
		{
			name:     "Protocol temp must NOT pollute StorageTemp",
			text:     "Custom Protocol Note\nIncubate at 37°C for 30 min, heat inactivate at 95°C.\n推荐用量: 2 μL per well.\n浓度: 5 U/μL.",
			wantTemp: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ExtractReagentFromPastedText(tc.text, "")
			if p.StorageTemp != tc.wantTemp {
				t.Errorf("StorageTemp: got %q, want %q", p.StorageTemp, tc.wantTemp)
			}
			if p.LightSensitive != tc.wantLight {
				t.Errorf("LightSensitive: got %v, want %v", p.LightSensitive, tc.wantLight)
			}
			if tc.wantUnit != "" && (p.PackQty != tc.wantQty || p.PackUnit != tc.wantUnit) {
				t.Errorf("Pack: got %v %q, want %v %q", p.PackQty, p.PackUnit, tc.wantQty, tc.wantUnit)
			}
			if tc.wantShelf > 0 && p.ShelfLifeDays != tc.wantShelf {
				t.Errorf("ShelfLifeDays: got %d, want %d", p.ShelfLifeDays, tc.wantShelf)
			}
			if tc.wantOpen > 0 && p.OpenedShelfLifeDays != tc.wantOpen {
				t.Errorf("OpenedShelfLifeDays: got %d, want %d", p.OpenedShelfLifeDays, tc.wantOpen)
			}
			if tc.wantCAS != "" && p.CAS != tc.wantCAS {
				t.Errorf("CAS: got %q, want %q", p.CAS, tc.wantCAS)
			}
			if tc.wantMW != "" && p.MolecularWeight != tc.wantMW {
				t.Errorf("MW: got %q, want %q", p.MolecularWeight, tc.wantMW)
			}
		})
	}

	// Sub-ms per extraction sanity check.
	// Warm up once and take the best of 3 runs so cold init or transient OS/GC
	// scheduling spikes under high parallel load do not trigger false failures.
	sample := "ChamQ SYBR qPCR Master Mix\n货号: Q711-02\n规格: 2×500 μL\n储存条件: -20°C 避光保存\n有效期: 12个月\nCAS: 67-68-5\nMW: 78.13"
	_ = ExtractReagentFromPastedText(sample, "")
	var avg time.Duration
	for attempt := 0; attempt < 3; attempt++ {
		start := time.Now()
		for i := 0; i < 100; i++ {
			_ = ExtractReagentFromPastedText(sample, "")
		}
		cur := time.Since(start) / 100
		if attempt == 0 || cur < avg {
			avg = cur
		}
	}
	limit := 2 * time.Millisecond
	if raceDetectorEnabled {
		limit = 30 * time.Millisecond
	}
	if avg > limit {
		t.Fatalf("extractor too slow: avg %v per call (limit %v)", avg, limit)
	}
	t.Logf("avg KB extraction latency: %v", avg)
}

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestReagentModelMetadata(t *testing.T) {
	meta := ReagentModelMetadata()
	if meta.ModelVersion == "" {
		t.Fatal("expected non-empty ModelVersion")
	}
	if meta.WeightBytes <= 0 || meta.WeightBytes >= 80*1024 {
		t.Fatalf("expected compact weights < 80 KB, got %d bytes", meta.WeightBytes)
	}
	if meta.QuantizationBits != 8 {
		t.Fatalf("expected 8-bit quantization, got %d", meta.QuantizationBits)
	}
	if meta.NumTasks != 4 {
		t.Fatalf("expected 4 tasks, got %d", meta.NumTasks)
	}
	if meta.VendorsCount < 20 {
		t.Fatalf("expected >= 20 vendors, got %d", meta.VendorsCount)
	}
	if meta.TrainedSamples < 350 || meta.HeldOutSamples < 90 {
		t.Fatalf("unexpected train/test counts: train=%d test=%d", meta.TrainedSamples, meta.HeldOutSamples)
	}
	if meta.HeldOutMacroF1 < 0.92 {
		t.Fatalf("expected HeldOutMacroF1 >= 0.92, got %.4f", meta.HeldOutMacroF1)
	}
	t.Logf("Model metadata: %+v (%.2f KB)", meta, float64(meta.WeightBytes)/1024.0)
}

func TestReagentModelHeldOutEval(t *testing.T) {
	dsPath := filepath.Join("reagent_model_train", "dataset.jsonl")
	f, err := os.Open(dsPath)
	if err != nil {
		t.Fatalf("open dataset.jsonl: %v", err)
	}
	defer f.Close()

	type dsLabels struct {
		StorageTemp         string  `json:"storage_temp"`
		LightSensitive      bool    `json:"light_sensitive"`
		PackQty             float64 `json:"pack_qty"`
		PackUnit            string  `json:"pack_unit"`
		ShelfLifeDays       int     `json:"shelf_life_days"`
		OpenedShelfLifeDays int     `json:"opened_shelf_life_days"`
		CAS                 string  `json:"cas"`
		MW                  string  `json:"mw"`
	}
	type dsSample struct {
		ID     string   `json:"id"`
		Vendor string   `json:"vendor"`
		Split  string   `json:"split"`
		URL    string   `json:"url"`
		Raw    string   `json:"raw"`
		Labels dsLabels `json:"labels"`
	}

	var total int
	var okTemp, okLight, okPack, okShelf, okOpen, okCAS, okMW int
	var lightTP, lightFP, lightFN int
	var tempErrs []string
	var otherErrs []string

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s dsSample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("unmarshal sample: %v", err)
		}
		if s.Split != "test" {
			continue
		}
		total++

		var p ReagentProfile
		if strings.Contains(s.Raw, "<") && strings.Contains(s.Raw, ">") {
			p = ExtractReagentFromHTML([]byte(s.Raw), s.URL)
		} else {
			p = ExtractReagentFromPastedText(s.Raw, s.URL)
		}

		gotTemp := p.StorageTemp
		if gotTemp == "" {
			gotTemp = "none"
		}
		if gotTemp == s.Labels.StorageTemp {
			okTemp++
		} else if len(tempErrs) < 5 {
			tempErrs = append(tempErrs, fmt.Sprintf("%s(gt=%s,got=%s)", s.ID, s.Labels.StorageTemp, gotTemp))
		}

		if p.LightSensitive == s.Labels.LightSensitive {
			okLight++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("light %s(gt=%v,got=%v)", s.ID, s.Labels.LightSensitive, p.LightSensitive))
		}
		switch {
		case s.Labels.LightSensitive && p.LightSensitive:
			lightTP++
		case !s.Labels.LightSensitive && p.LightSensitive:
			lightFP++
		case s.Labels.LightSensitive && !p.LightSensitive:
			lightFN++
		}

		packMatch := math.Abs(p.PackQty-s.Labels.PackQty) < 1e-3 && p.PackUnit == s.Labels.PackUnit
		if packMatch {
			okPack++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("pack %s(gt=%.3g%s,got=%.3g%s)", s.ID, s.Labels.PackQty, s.Labels.PackUnit, p.PackQty, p.PackUnit))
		}

		if p.ShelfLifeDays == s.Labels.ShelfLifeDays {
			okShelf++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("shelf %s(gt=%d,got=%d)", s.ID, s.Labels.ShelfLifeDays, p.ShelfLifeDays))
		}

		if p.OpenedShelfLifeDays == s.Labels.OpenedShelfLifeDays {
			okOpen++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("open %s(gt=%d,got=%d)", s.ID, s.Labels.OpenedShelfLifeDays, p.OpenedShelfLifeDays))
		}

		if p.CAS == s.Labels.CAS {
			okCAS++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("cas %s(gt=%s,got=%s)", s.ID, s.Labels.CAS, p.CAS))
		}

		if p.MolecularWeight == s.Labels.MW {
			okMW++
		} else if len(otherErrs) < 8 {
			otherErrs = append(otherErrs, fmt.Sprintf("mw %s(gt=%s,got=%s)", s.ID, s.Labels.MW, p.MolecularWeight))
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan dataset.jsonl: %v", err)
	}
	if total < 90 {
		t.Fatalf("expected >= 90 held-out test samples, got %d", total)
	}

	pct := func(n int) float64 { return float64(n) / float64(total) }
	lightPrec := float64(lightTP) / math.Max(1, float64(lightTP+lightFP))
	lightRec := float64(lightTP) / math.Max(1, float64(lightTP+lightFN))
	lightF1 := 0.0
	if lightPrec+lightRec > 0 {
		lightF1 = 2 * lightPrec * lightRec / (lightPrec + lightRec)
	}

	t.Logf("Go held-out exact-match (N=%d):", total)
	t.Logf("  StorageTemp:         %.4f (%d/%d) errs=%v", pct(okTemp), okTemp, total, tempErrs)
	t.Logf("  LightSensitive:      %.4f (%d/%d) F1=%.4f", pct(okLight), okLight, total, lightF1)
	t.Logf("  PackQty+PackUnit:    %.4f (%d/%d)", pct(okPack), okPack, total)
	t.Logf("  ShelfLifeDays:       %.4f (%d/%d)", pct(okShelf), okShelf, total)
	t.Logf("  OpenedShelfLifeDays: %.4f (%d/%d)", pct(okOpen), okOpen, total)
	t.Logf("  CAS:                 %.4f (%d/%d)", pct(okCAS), okCAS, total)
	t.Logf("  MolecularWeight:     %.4f (%d/%d)", pct(okMW), okMW, total)
	if len(otherErrs) > 0 {
		t.Logf("  Other errs: %v", otherErrs)
	}

	for name, acc := range map[string]float64{
		"StorageTemp":         pct(okTemp),
		"LightSensitive":      pct(okLight),
		"PackQty+PackUnit":    pct(okPack),
		"ShelfLifeDays":       pct(okShelf),
		"OpenedShelfLifeDays": pct(okOpen),
		"CAS":                 pct(okCAS),
		"MolecularWeight":     pct(okMW),
	} {
		if acc < 0.92 {
			t.Errorf("Go held-out %s accuracy %.4f < 0.92 threshold", name, acc)
		}
	}
}

func TestReagentModelOODHardNegatives(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		isHTML    bool
		wantTemp  string
		wantLight bool
		wantQty   float64
		wantUnit  string
		wantShelf int
		wantOpen  int
	}{
		{
			name:      "Novel shipping dry ice vs -20 storage and amber vial",
			raw:       "Enzyme Mix\nCatalog No.: ZY-991\nDelivered on dry ice (-80°C). Upon receipt, keep at -20°C in amber glass vial.\nNet Volume: 2×25 mL\nGross Weight: 2.3 kg\nConcentration: 10 mg/mL\nShelf life: 18 months. After opening, use within 45 days.",
			wantTemp:  "-20°C",
			wantLight: true,
			wantQty:   50,
			wantUnit:  "mL",
			wantShelf: 540,
			wantOpen:  45,
		},
		{
			name:      "Novel Chinese light negation + heat caution",
			raw:       "Tris-HCl 缓冲液\n货号: TH-500\n净含量: 500 mL\n运输条件: 冰袋冷链 (4°C)\n保存条件: 常温 (15-25°C) 干燥密封，远离热源，无需遮光保存\n保质期: 24个月\n推荐用量: 10 μL/rxn",
			wantTemp:  "RT",
			wantLight: false,
			wantQty:   500,
			wantUnit:  "mL",
			wantShelf: 720,
		},
		{
			name:      "Novel HTML dl with reaction temp distractors",
			isHTML:    true,
			raw:       "<dl><dt>产品名称</dt><dd>HiFi PCR 预混酶</dd><dt>规格</dt><dd>200 rxns</dd><dt>浓度</dt><dd>5 U/μL</dd><dt>运输温度</dt><dd>干冰运输 (-80°C)</dd><dt>储存条件</dt><dd>-20°C 保存，不必避光</dd><dt>有效期</dt><dd>2年，拆封后4周内用完</dd></dl><p>PCR 变性 95°C，退火 62°C，延伸 72°C。</p>",
			wantTemp:  "-20°C",
			wantLight: false,
			wantQty:   200,
			wantUnit:  "T",
			wantShelf: 730,
			wantOpen:  28,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var p ReagentProfile
			if tc.isHTML {
				p = ExtractReagentFromHTML([]byte(tc.raw), "")
			} else {
				p = ExtractReagentFromPastedText(tc.raw, "")
			}
			if p.StorageTemp != tc.wantTemp {
				t.Errorf("StorageTemp: got %q, want %q", p.StorageTemp, tc.wantTemp)
			}
			if p.LightSensitive != tc.wantLight {
				t.Errorf("LightSensitive: got %v, want %v", p.LightSensitive, tc.wantLight)
			}
			if p.PackQty != tc.wantQty || p.PackUnit != tc.wantUnit {
				t.Errorf("Pack: got %.3g %q, want %.3g %q", p.PackQty, p.PackUnit, tc.wantQty, tc.wantUnit)
			}
			if p.ShelfLifeDays != tc.wantShelf {
				t.Errorf("ShelfLifeDays: got %d, want %d", p.ShelfLifeDays, tc.wantShelf)
			}
			if p.OpenedShelfLifeDays != tc.wantOpen {
				t.Errorf("OpenedShelfLifeDays: got %d, want %d", p.OpenedShelfLifeDays, tc.wantOpen)
			}
		})
	}
}

func BenchmarkExtractReagentPastedText(b *testing.B) {
	sample := "ChamQ Universal SYBR qPCR Master Mix\n品牌: Vazyme\n货号: Q711-02\n包装规格: 5×1 mL\n浓度: 10 mg/mL\n运输条件: 干冰运输 (-80°C)\n储存条件: -20°C 避光保存\n有效期: 12个月，开封后30天内用完\nCAS: 67-68-5\n分子量: 78.13 g/mol\n孵育温度 37°C，变性 95°C。"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ExtractReagentFromPastedText(sample, "https://www.vazyme.com/product/Q711-02.html")
	}
}

func BenchmarkExtractReagentHTML(b *testing.B) {
	page := []byte(`<!doctype html><html><head><title>SYBR Green qPCR Mix | Vazyme</title></head><body><table><tr><th>货号</th><td>Q711-02</td></tr><tr><th>包装规格</th><td>5×1 mL</td></tr><tr><th>浓度</th><td>10 mg/mL</td></tr><tr><th>运输条件</th><td>干冰运输 (-80°C)</td></tr><tr><th>储存条件</th><td>-20°C 避光保存</td></tr><tr><th>有效期</th><td>12个月，开封后30天内用完</td></tr><tr><th>CAS</th><td>67-68-5</td></tr><tr><th>分子量</th><td>78.13 g/mol</td></tr></table><p>孵育温度 37°C，变性 95°C。</p><a href="/sds/Q711-02.pdf">SDS</a></body></html>`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ExtractReagentFromHTML(page, "https://www.vazyme.com/product/Q711-02.html")
	}
}

func TestExtractReagentFlattenedSingleLinePaste(t *testing.T) {
	flat := "Beyotime 碧云天 RIPA裂解液(强) 货号: P0013B  CAS: 67-68-5 规格: 100 mL (干冰运输 / 冰袋运输，切勿37°C孵育) 保存条件: -20℃避光保存，有效期12个月，开封后30天内用完 分子量: 78.13 g/mol"
	p := ExtractReagentFromPastedText(flat, "")
	if p.Name != "Beyotime 碧云天 RIPA裂解液(强)" {
		t.Errorf("Name: got %q, want %q", p.Name, "Beyotime 碧云天 RIPA裂解液(强)")
	}
	if p.Vendor != "Beyotime" {
		t.Errorf("Vendor: got %q, want %q", p.Vendor, "Beyotime")
	}
	if p.CatalogNo != "P0013B" {
		t.Errorf("CatalogNo: got %q, want %q", p.CatalogNo, "P0013B")
	}
	if p.CAS != "67-68-5" {
		t.Errorf("CAS: got %q, want %q", p.CAS, "67-68-5")
	}
	if p.PackQty != 100 || p.PackUnit != "mL" {
		t.Errorf("Pack: got %.3g %q, want 100 mL", p.PackQty, p.PackUnit)
	}
	if p.StorageTemp != "-20°C" {
		t.Errorf("StorageTemp: got %q, want -20°C", p.StorageTemp)
	}
	if !p.LightSensitive {
		t.Errorf("LightSensitive: got false, want true")
	}
	if p.ShelfLifeDays != 360 || p.OpenedShelfLifeDays != 30 {
		t.Errorf("ShelfLife: got %d/%d, want 360/30", p.ShelfLifeDays, p.OpenedShelfLifeDays)
	}
	if p.MolecularWeight != "78.13 g/mol" {
		t.Errorf("MW: got %q, want 78.13 g/mol", p.MolecularWeight)
	}

	// English flattened paste check too.
	flatEN := "Q5 High-Fidelity DNA Polymerase Cat. No.: M0202S Size: 500 U Concentration: 2000 U/mL Shipping: Shipped on dry ice (-80°C) Storage Temp: -20°C, not light sensitive Shelf Life: 24 months"
	pe := ExtractReagentFromPastedText(flatEN, "")
	if pe.Name != "Q5 High-Fidelity DNA Polymerase" || pe.CatalogNo != "M0202S" || pe.PackQty != 500 || pe.PackUnit != "U" || pe.StorageTemp != "-20°C" || pe.LightSensitive || pe.ShelfLifeDays != 720 {
		t.Errorf("English flattened paste mismatch: %+v", pe)
	}
}

func TestPubChemTitleAndCatalogSourceLabel(t *testing.T) {
	ctx := context.Background()
	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":679,"Title":"Dimethyl Sulfoxide","IUPACName":"methylsulfinylmethane","MolecularFormula":"C2H6OS","MolecularWeight":"78.13"}]}}`, "application/json")
	r := NewRouter(RouterConfig{PubChemBase: pcSrv.URL})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: filepath.Join(t.TempDir(), "pc.json"),
		Mode:      LookupModeManual,
	})
	p, err := svc.Lookup(ctx, "67-68-5")
	if err != nil {
		t.Fatalf("CAS lookup failed: %v", err)
	}
	if p.Name != "Dimethyl Sulfoxide" {
		t.Errorf("expected PubChem Title 'Dimethyl Sulfoxide' instead of CAS, got %q", p.Name)
	}

	// Fallback when Title is raw CAS -> prefer IUPACName.
	pcSrv2 := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":679,"Title":"67-68-5","IUPACName":"methylsulfinylmethane","MolecularFormula":"C2H6OS","MolecularWeight":"78.13"}]}}`, "application/json")
	r2 := NewRouter(RouterConfig{PubChemBase: pcSrv2.URL})
	svc2 := NewReagentLookupService(ReagentLookupConfig{
		Router:    r2,
		CachePath: filepath.Join(t.TempDir(), "pc2.json"),
		Mode:      LookupModeManual,
	})
	p2, err := svc2.Lookup(ctx, "67-68-5")
	if err != nil {
		t.Fatalf("CAS lookup2 failed: %v", err)
	}
	if p2.Name != "methylsulfinylmethane" {
		t.Errorf("expected IUPACName fallback when Title is CAS, got %q", p2.Name)
	}

	// Plain catalog fallback label must be "货号规则解析", not "URL规则解析".
	pCat, err := svc.Lookup(ctx, "Takara RR820A")
	if err != nil {
		t.Fatalf("catalog lookup failed: %v", err)
	}
	if pCat.SourceLabel != "货号规则解析" {
		t.Errorf("expected SourceLabel '货号规则解析' for plain catalog fallback, got %q", pCat.SourceLabel)
	}
	if lbl := buildSourceLabel(map[string]FieldProvenance{"productUrl": ProvURLRule, "vendor": ProvURLRule}); lbl != "URL规则解析" {
		t.Errorf("expected 'URL规则解析' when productUrl is ProvURLRule, got %q", lbl)
	}
}
