package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVendorRegistryCapabilitiesAndSkipHTTP(t *testing.T) {
	caps := ListVendorCapabilities()
	if len(caps) < 18 {
		t.Fatalf("expected >= 18 registered vendor capabilities, got %d", len(caps))
	}

	// Verify defensive copy (caller mutation must not affect global registry).
	caps[0].Name = "MUTATED"
	caps2 := ListVendorCapabilities()
	if caps2[0].Name == "MUTATED" {
		t.Fatal("ListVendorCapabilities returned shared slice; must return defensive copy")
	}

	// Ensure all 5 Tier 1/2 adapters and all 13 Tier 3 WAF/SPA sites are present.
	wantIDs := []string{
		"pubchem", "scicrunch", "cellosaurus", "addgene", "cst",
		"beyotime", "vazyme", "solarbio", "servicebio", "aladdin", "sangon",
		"sigma", "thermo", "abcam", "mce", "takara", "neb", "biolegend",
	}
	byID := map[string]VendorCapability{}
	for _, c := range caps2 {
		byID[c.ID] = c
		if c.Name == "" || c.Tier == "" {
			t.Errorf("incomplete capability entry: %+v", c)
		}
		if c.Tier != AdapterTierAPI && c.Tier != AdapterTierDirect && c.Tier != AdapterTierPaste {
			t.Errorf("unexpected tier %q on %s", c.Tier, c.ID)
		}
	}
	for _, id := range wantIDs {
		if _, ok := byID[id]; !ok {
			t.Errorf("missing registered vendor capability %q", id)
		}
	}

	// Tier 3 hosts MUST return true from isTierPasteHost.
	tier3Hosts := []string{
		"www.beyotime.com", "www.vazyme.com", "www.solarbio.com", "www.servicebio.cn",
		"www.aladdin-e.com", "www.sangon.com", "www.sigmaaldrich.com", "www.merckmillipore.com",
		"www.thermofisher.com", "www.gibco.com", "www.abcam.com", "www.medchemexpress.cn",
		"www.takarabio.com", "www.neb.com", "www.biolegend.com",
	}
	for _, h := range tier3Hosts {
		if !isTierPasteHost(h) {
			t.Errorf("expected %s to be classified as TierPaste (0ms HTTP skip)", h)
		}
	}
	// Tier 2 hosts (addgene, cst) must NOT be skipped.
	for _, h := range []string{"www.addgene.org", "www.cellsignal.com", "www.cellsignal.cn"} {
		if isTierPasteHost(h) {
			t.Errorf("expected Tier 2 direct host %s NOT to be skipped", h)
		}
	}
}

func TestPubChemSpaceAndCJKBugFix(t *testing.T) {
	ctx := context.Background()
	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":702,"Title":"Ethanol","IUPACName":"ethanol","MolecularFormula":"C2H6O","MolecularWeight":"46.07"}]}}`, "application/json")
	r := NewRouter(RouterConfig{PubChemBase: pcSrv.URL})

	// Space in chemical name must work via PathEscape without url.Parse host error.
	rec, err := r.Read(ctx, "pubchem://ethyl alcohol")
	if err != nil {
		t.Fatalf("expected pubchem:// with space to succeed, got: %v", err)
	}
	if rec.Kind != "compound_pubchem" || !strings.Contains(rec.FullText, "C2H6O") {
		t.Fatalf("unexpected pubchem record: %+v", rec)
	}

	// CJK free-text title must NOT crash url.Parse with "invalid character in host name".
	_, err = r.Read(ctx, "pubchem://CCK-8 细胞活性验证")
	if err == nil {
		t.Fatal("expected calm error for CJK non-PubChem query")
	}
	if strings.Contains(strings.ToLower(err.Error()), "invalid character") || strings.Contains(strings.ToLower(err.Error()), "host name") {
		t.Fatalf("raw url.Parse error leaked for CJK query: %v", err)
	}
	if !strings.Contains(err.Error(), "非英文") {
		t.Fatalf("expected calm Chinese error message, got: %v", err)
	}

	// Via ReagentLookupService too.
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: filepath.Join(t.TempDir(), "pc_cjk.json"),
	})
	_, err = svc.Lookup(ctx, "CCK-8 细胞活性验证")
	if err == nil || strings.Contains(strings.ToLower(err.Error()), "host name") {
		t.Fatalf("expected calm error from Lookup for CJK query, got: %v", err)
	}
}

func TestCellosaurusAPIAdapterAndAutoDetect(t *testing.T) {
	ctx := context.Background()
	var lastQuery atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastQuery.Store(r.URL.Query().Get("q"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"Cellosaurus": {
				"cell-line-list": [{
					"accession-list": [{"value": "CVCL_0063", "type": "primary"}],
					"name-list": [{"value": "HEK293T", "type": "identifier"}, {"value": "293T", "type": "synonym"}],
					"category": "Transformed cell line",
					"sex": "Female",
					"species-list": [{"label": "Homo sapiens (Human)"}],
					"disease-list": [{"label": "Embryonic kidney"}],
					"comment-list": [{"category": "Problematic cell line", "text": "Originally thought to be a different lineage; verify STR."}]
				}]
			}
		}`))
	}))
	defer srv.Close()

	r := NewRouter(RouterConfig{CellosaurusBase: srv.URL, AllowPrivateIPs: true})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: filepath.Join(t.TempDir(), "cello.json"),
	})

	// Auto-detect classification checks.
	for _, q := range []string{"HEK293T", "HeLa", "A549", "MCF-7", "RAW 264.7", "NIH/3T3", "Jurkat", "THP-1", "U87", "CVCL_0063", "RRID:CVCL_0063"} {
		cls := ClassifyReagentInput(q)
		if !cls.Lookupable {
			t.Errorf("expected cell line %q to be Lookupable=true, got %+v", q, cls)
		}
	}

	// Direct cellosaurus:// with space (RAW 264.7) must not fail url.Parse.
	rec, err := r.Read(ctx, "cellosaurus://RAW 264.7")
	if err != nil {
		t.Fatalf("cellosaurus:// with space failed: %v", err)
	}
	if rec.Kind != "cell_line_cellosaurus" || rec.Title != "HEK293T" {
		t.Fatalf("unexpected cellosaurus record: %+v", rec)
	}
	if lastQuery.Load() != "RAW 264.7" {
		t.Fatalf("expected raw query 'RAW 264.7', got %v", lastQuery.Load())
	}

	// Lookup via auto-detect ("HEK293T") and accession ("CVCL_0063").
	for _, q := range []string{"HEK293T", "CVCL_0063"} {
		p, err := svc.Lookup(ctx, q)
		if err != nil {
			t.Fatalf("Cellosaurus lookup %q failed: %v", q, err)
		}
		if p.ItemType != "biosample" || p.SampleKind != "细胞株" {
			t.Errorf("%q: expected biosample/细胞株, got %q/%q", q, p.ItemType, p.SampleKind)
		}
		if p.Name != "HEK293T" || p.RRID != "CVCL_0063" {
			t.Errorf("%q: unexpected name/RRID: %q/%q", q, p.Name, p.RRID)
		}
		if p.StorageTemp != "-196°C" {
			t.Errorf("%q: expected -196°C LN2 storage, got %q", q, p.StorageTemp)
		}
		if p.ProductURL != "https://www.cellosaurus.org/CVCL_0063" {
			t.Errorf("%q: unexpected ProductURL %q", q, p.ProductURL)
		}
		if p.AdapterName != "Cellosaurus API" || p.AdapterTier != AdapterTierAPI {
			t.Errorf("%q: unexpected adapter %q/%q", q, p.AdapterName, p.AdapterTier)
		}
		if !strings.Contains(p.Notes, "Homo sapiens") || !strings.Contains(p.Notes, "Problematic") {
			t.Errorf("%q: expected species & problematic warning in Notes, got %q", q, p.Notes)
		}
	}
}

func TestAddgeneDirectAdapter(t *testing.T) {
	ctx := context.Background()
	addgeneHTML := `<!doctype html><html><head><title>Addgene: pSpCas9(BB)-2A-Puro (PX459)</title></head><body>
		<h1><span class="plasmid-name">pSpCas9(BB)-2A-Puro (PX459) V2.0</span></h1>
		<ul class="list-unstyled">
			<li class="field"><div class="field-label">Vector Backbone</div><div class="field-content">pSpCas9(BB)-2A-Puro</div></li>
			<li class="field"><div class="field-label">Total Vector Size (bp)</div><div class="field-content">9175</div></li>
			<li class="field"><div class="field-label">Insert Size (bp)</div><div class="field-content">20</div></li>
			<li class="field"><div class="field-label">Bacterial Resistance(s)</div><div class="field-content">Ampicillin, 100 μg/mL</div></li>
			<li class="field"><div class="field-label">Growth Temperature</div><div class="field-content">37°C</div></li>
			<li class="field"><div class="field-label">Growth Strain(s)</div><div class="field-content">Stbl3</div></li>
			<li class="field"><div class="field-label">Depositing Lab</div><div class="field-content">Feng Zhang</div></li>
		</ul>
	</body></html>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/48138/" && r.URL.Path != "/62988/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(addgeneHTML))
	}))
	defer srv.Close()

	r := NewRouter(RouterConfig{AddgeneBase: srv.URL, AllowPrivateIPs: true})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:          r,
		CachePath:       filepath.Join(t.TempDir(), "addgene.json"),
		MinHostInterval: 10 * time.Millisecond,
	})

	// Shorthand "Addgene #48138" and URL "https://www.addgene.org/62988/".
	for _, tc := range []struct {
		query  string
		wantNo string
	}{
		{"Addgene #48138", "#48138"},
		{"Addgene 48138", "#48138"},
		{"https://www.addgene.org/62988/", "#62988"},
	} {
		p, err := svc.Lookup(ctx, tc.query)
		if err != nil {
			t.Fatalf("Addgene lookup %q failed: %v", tc.query, err)
		}
		if p.ItemType != "biosample" || p.SampleKind != "质粒" {
			t.Errorf("%q: expected biosample/质粒, got %q/%q", tc.query, p.ItemType, p.SampleKind)
		}
		if p.Vendor != "Addgene" || p.CatalogNo != tc.wantNo {
			t.Errorf("%q: expected Addgene %s, got %s %s", tc.query, tc.wantNo, p.Vendor, p.CatalogNo)
		}
		if p.StorageTemp != "-20°C" {
			t.Errorf("%q: expected -20°C, got %q", tc.query, p.StorageTemp)
		}
		if !strings.Contains(p.Name, "pSpCas9(BB)-2A-Puro") {
			t.Errorf("%q: unexpected plasmid name %q", tc.query, p.Name)
		}
		if p.AdapterName != "Addgene 直连" || p.AdapterTier != AdapterTierDirect {
			t.Errorf("%q: unexpected adapter %q/%q", tc.query, p.AdapterName, p.AdapterTier)
		}
		for _, want := range []string{"Ampicillin", "37°C", "Stbl3", "9175 bp", "20 bp", "Feng Zhang", "Backbone"} {
			if !strings.Contains(p.Notes, want) {
				t.Errorf("%q: Notes missing %q: %s", tc.query, want, p.Notes)
			}
		}
	}
}

func TestCSTVerifiedDirectAdapter(t *testing.T) {
	cstHTML := `<!doctype html><html><head>
		<title>Phospho-Akt (Ser473) (D9E) XP Rabbit mAb | Cell Signaling Technology</title>
		<script type="application/ld+json">
		{
			"@context": "https://schema.org",
			"@type": "Product",
			"name": "Phospho-Akt (Ser473) (D9E) XP Rabbit mAb",
			"productID": "4060",
			"brand": {"@type": "Brand", "name": "Cell Signaling Technology"},
			"offers": [
				{"@type": "Offer", "sku": "4060T"},
				{"@type": "Offer", "sku": "4060S"},
				{"@type": "Offer", "sku": "4060L"}
			],
			"additionalProperty": [
				{"@type": "PropertyValue", "name": "MW(kDa)", "value": "60"},
				{"@type": "PropertyValue", "name": "SOURCE", "value": "Rabbit"},
				{"@type": "PropertyValue", "name": "REACTIVITY", "value": "Human, Mouse, Rat"},
				{"@type": "PropertyValue", "name": "APPLICATIONS", "value": "WB, IHC-P, IF-IC, FC"},
				{"@type": "PropertyValue", "name": "SENSITIVITY", "value": "Endogenous"}
			]
		}
		</script>
	</head><body>
		<div class="storage-block"><h3>Storage</h3><p>Store at -20°C. Supplied in 10 mM sodium HEPES (pH 7.5), 150 mM NaCl, 50% glycerol.</p></div>
	</body></html>`

	p := extractCSTProfile([]byte(cstHTML), "https://www.cellsignal.com/products/primary-antibodies/phospho-akt-ser473-d9e-xp-rabbit-mab/4060")
	if p.Vendor != "CST" || p.CatalogNo != "4060" {
		t.Fatalf("expected CST 4060, got %s %s", p.Vendor, p.CatalogNo)
	}
	if p.StorageTemp != "-20°C" {
		t.Fatalf("expected -20°C storage from Storage section, got %q", p.StorageTemp)
	}
	if p.MolecularWeight != "60 kDa" {
		t.Fatalf("expected MolecularWeight '60 kDa' (NOT g/mol!), got %q", p.MolecularWeight)
	}
	if p.AdapterName != "CST 专精适配" || p.AdapterTier != AdapterTierDirect {
		t.Fatalf("unexpected CST adapter meta: %q/%q", p.AdapterName, p.AdapterTier)
	}
	for _, want := range []string{"Host: Rabbit", "MW: 60 kDa", "Reactivity: Human, Mouse, Rat", "Applications: WB, IHC-P, IF-IC, FC", "4060T/4060S/4060L"} {
		if !strings.Contains(p.Notes, want) {
			t.Errorf("CST Notes missing %q: %s", want, p.Notes)
		}
	}
}

func TestTier3SkipHTTPAndPubChemCrossSourcePivot(t *testing.T) {
	ctx := context.Background()
	var blockedHits atomic.Int32
	var pubchemHits atomic.Int32

	client := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "pubchem-mock.invalid") {
				pubchemHits.Add(1)
				body := `{"PropertyTable":{"Properties":[{"CID":5284616,"Title":"Sirolimus","IUPACName":"rapamycin","MolecularFormula":"C51H79NO13","MolecularWeight":"914.2"}]}}`
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       ioNopCloser(body),
				}, nil
			}
			if strings.Contains(req.URL.Host, "scicrunch-mock.invalid") {
				return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
			}
			blockedHits.Add(1)
			return nil, context.DeadlineExceeded
		}),
	}

	r := NewRouter(RouterConfig{
		HTTPClient:    client,
		PubChemBase:   "https://pubchem-mock.invalid/name",
		SciCrunchBase: "https://scicrunch-mock.invalid",
	})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:    r,
		CachePath: filepath.Join(t.TempDir(), "tier3.json"),
	})

	// 1. MCE URL with recognizable chemical name slug pivots to PubChem API!
	p, err := svc.Lookup(ctx, "https://www.medchemexpress.cn/inhibitor/rapamycin.html")
	if err != nil {
		t.Fatalf("MCE pivot lookup failed: %v", err)
	}
	if blockedHits.Load() != 0 {
		t.Fatalf("BUG: sent %d direct HTTP GETs to Tier 3 host", blockedHits.Load())
	}
	if pubchemHits.Load() != 1 {
		t.Fatalf("expected 1 PubChem pivot hit, got %d", pubchemHits.Load())
	}
	if p.Name != "Sirolimus" || p.MolecularFormula != "C51H79NO13" || p.MolecularWeight != "914.2 g/mol" {
		t.Fatalf("expected PubChem-filled molecular fields, got %+v", p)
	}
	if !p.NeedsTextPaste {
		t.Fatalf("expected NeedsTextPaste=true so user knows paste fills storage/pack/shelf-life")
	}
	if p.AdapterName != "MCE · PubChem+粘贴" || p.AdapterTier != AdapterTierPaste {
		t.Fatalf("unexpected pivot adapter meta: %q/%q", p.AdapterName, p.AdapterTier)
	}
	if !strings.Contains(p.Notice, "PubChem") || !strings.Contains(p.Notice, "Ctrl+A") {
		t.Fatalf("expected calm PubChem+Ctrl+A guidance notice, got %q", p.Notice)
	}

	// 2. Domestic SPA hosts (Beyotime, Vazyme, Solarbio, Servicebio, Aladdin, Sangon) also 0ms skip HTTP.
	for _, u := range []string{
		"https://www.beyotime.com/product/P0013B.htm",
		"https://www.vazyme.com/product/Q711-02.html",
		"https://www.solarbio.com/goods-6159.html",
		"https://www.servicebio.cn/goodsdetail?id=123",
		"https://www.aladdin-e.com/zh_cn/D103281.html",
		"https://www.sangon.com/productDetail?productInfo.code=B548118",
		"https://www.takarabio.com/products/pcr/real-time-pcr/RR820A",
		"https://www.neb.com/en-us/products/m0202-q5-high-fidelity-dna-polymerase",
		"https://www.biolegend.com/en-us/products/fitc-anti-human-cd4-antibody-824",
	} {
		pr, err := svc.Lookup(ctx, u)
		if err != nil {
			t.Fatalf("Tier 3 lookup %s errored: %v", u, err)
		}
		if !pr.NeedsTextPaste || pr.AdapterTier != AdapterTierPaste {
			t.Errorf("%s: expected NeedsTextPaste=true/paste tier, got %+v", u, pr)
		}
	}
	if blockedHits.Load() != 0 {
		t.Fatalf("BUG: sent %d direct HTTP GETs to Tier 3 hosts", blockedHits.Load())
	}
}

func TestNineVendorCtrlAPasteAdapters(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		url         string
		wantAdapter string
		wantVendor  string
		wantCat     string
		wantTemp    string
		wantCAS     string
		wantNote    string
	}{
		{
			name: "Beyotime messy Ctrl+A",
			raw: "首页\n登录\n注册\n购物车\nRIPA裂解液(强)\n品牌: Beyotime 碧云天\n货号: P0013B\n规格: 100 mL\n储存条件: -20°C 避光保存\n有效期: 12个月\nCopyright © 2026 Beyotime ICP备12345678号",
			wantAdapter: "碧云天 · 本地粘贴解析",
			wantVendor:  "Beyotime",
			wantCat:     "P0013B",
			wantTemp:    "-20°C",
		},
		{
			name: "Vazyme messy Ctrl+A",
			raw: "首页\n关于我们\nChamQ Universal SYBR qPCR Master Mix\n诺唯赞 Vazyme\n货号: Q711-02\n包装规格: 5×1 mL\n储存条件: -20°C 避光保存\n有效期: 24个月\n联系我们",
			wantAdapter: "诺唯赞 · 本地粘贴解析",
			wantVendor:  "Vazyme",
			wantCat:     "Q711-02",
			wantTemp:    "-20°C",
		},
		{
			name: "Solarbio messy Ctrl+A",
			raw: "首页\n登录\nSolarbio 索莱宝 DMSO\n货号: D8371\nCAS: 67-68-5\n纯度: ≥99.9%\n规格: 500 mL\n保存条件: 室温避光保存\n有效期: 3年\n微信扫码关注公众号",
			wantAdapter: "索莱宝 · 本地粘贴解析",
			wantVendor:  "Solarbio",
			wantCat:     "D8371",
			wantTemp:    "RT",
			wantCAS:     "67-68-5",
			wantNote:    "Purity:",
		},
		{
			name: "MCE messy Ctrl+A",
			raw: "Sign In\nCart\nRapamycin (Sirolimus)\nMedChemExpress\nCat. No.: HY-10219\nCAS: 53123-88-9\nMolecular Weight: 914.17\nPurity: 99.82%\nSolubility: DMSO : 50 mg/mL\nTarget: mTOR\nStorage: -20°C, 3 years\nPrivacy Policy",
			wantAdapter: "MCE · 本地粘贴解析",
			wantVendor:  "MedChemExpress",
			wantCat:     "HY-10219",
			wantTemp:    "-20°C",
			wantCAS:     "53123-88-9",
			wantNote:    "Solubility:",
		},
		{
			name: "Aladdin messy Ctrl+A",
			raw: "首页\n注册\n二甲基亚砜 (DMSO)\n阿拉丁 Aladdin\n货号: D103281\nCAS: 67-68-5\n纯度: 99.5%\n规格: 500 mL\n储存条件: 室温保存\nCopyright © Aladdin",
			wantAdapter: "阿拉丁 · 本地粘贴解析",
			wantVendor:  "Aladdin",
			wantCat:     "D103281",
			wantTemp:    "RT",
			wantCAS:     "67-68-5",
			wantNote:    "Purity:",
		},
		{
			name: "Sigma/Merck messy Ctrl+A",
			raw: "Skip to main content\nCookie Policy\nMonoclonal Anti-β-Actin antibody\nSigma-Aldrich\nCat. No.: A5441\nHost: Mouse\nReactivity: Human, Mouse, Rat\nSize: 200 μL\nStorage Temp: -20°C\nAll Rights Reserved",
			wantAdapter: "Sigma/Merck · 本地粘贴解析",
			wantVendor:  "Sigma-Aldrich",
			wantCat:     "A5441",
			wantTemp:    "-20°C",
			wantNote:    "Host: Mouse",
		},
		{
			name: "Thermo/Gibco messy Ctrl+A",
			raw: "My Account\nShopping Cart\nDMEM, high glucose\nGibco Thermo Fisher\nCatalog No.: 11965092\nPack Size: 500 mL\nStorage: 2-8°C, protect from light\nShelf life: 12 months\nTerms of Use",
			wantAdapter: "Thermo/Gibco · 本地粘贴解析",
			wantVendor:  "Thermo Fisher",
			wantCat:     "11965092",
			wantTemp:    "4°C",
		},
		{
			name: "Abcam messy Ctrl+A",
			raw: "Sign In\nRegister\nAnti-GAPDH antibody [6C5]\nAbcam\nCatalog No.: ab8245\nHost: Mouse\nClonality: Monoclonal\nReactivity: Human, Mouse, Rat\nApplications: WB: 1/5000, IHC-P: 1/200\nStorage: -20°C\nWe use cookies",
			wantAdapter: "Abcam · 本地粘贴解析",
			wantVendor:  "Abcam",
			wantCat:     "ab8245",
			wantTemp:    "-20°C",
			wantNote:    "App/Dilution:",
		},
		{
			name: "Takara/NEB messy Ctrl+A",
			raw: "Sign In\nCart\nQ5 High-Fidelity DNA Polymerase\nNew England Biolabs\nCatalog No.: M0202S\nBuffer: 5X Q5 Reaction Buffer\nSize: 500 U\nStorage: -20°C\nShelf life: 24 months\nPrivacy Policy",
			wantAdapter: "Takara/NEB · 本地粘贴解析",
			wantVendor:  "NEB",
			wantCat:     "M0202S",
			wantTemp:    "-20°C",
			wantNote:    "Buffer:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ExtractReagentFromPastedText(tc.raw, tc.url)
			if p.AdapterName != tc.wantAdapter || p.AdapterTier != AdapterTierPaste {
				t.Errorf("adapter mismatch: got %q/%q, want %q/paste", p.AdapterName, p.AdapterTier, tc.wantAdapter)
			}
			if p.Vendor != tc.wantVendor {
				t.Errorf("vendor mismatch: got %q, want %q", p.Vendor, tc.wantVendor)
			}
			if tc.wantCat != "" && p.CatalogNo != tc.wantCat {
				t.Errorf("catalogNo mismatch: got %q, want %q", p.CatalogNo, tc.wantCat)
			}
			if tc.wantTemp != "" && p.StorageTemp != tc.wantTemp {
				t.Errorf("storageTemp mismatch: got %q, want %q", p.StorageTemp, tc.wantTemp)
			}
			if tc.wantCAS != "" && p.CAS != tc.wantCAS {
				t.Errorf("CAS mismatch: got %q, want %q", p.CAS, tc.wantCAS)
			}
			if tc.wantNote != "" && !strings.Contains(p.Notes, tc.wantNote) {
				t.Errorf("Notes missing %q: %q", tc.wantNote, p.Notes)
			}
			// Nav noise must NOT become the product name.
			for _, bad := range []string{"首页", "登录", "Sign In", "Skip to main content", "My Account"} {
				if p.Name == bad {
					t.Errorf("nav noise %q leaked into Name", bad)
				}
			}
			if p.SourceLabel != "本地文本解析" {
				t.Errorf("expected preserved SourceLabel '本地文本解析', got %q", p.SourceLabel)
			}
		})
	}
}

type stringReadCloser struct{ *strings.Reader }

func (stringReadCloser) Close() error { return nil }

func ioNopCloser(s string) stringReadCloser { return stringReadCloser{strings.NewReader(s)} }

func TestLiveNetworkBugFixes(t *testing.T) {
	ctx := context.Background()

	// 1. Bare catalog numbers MUST NOT hit SciCrunch resolver.
	// 2. CST 4060 / CST #4060 / CST 4060S directly hit CSTBase/products/4060 and keep MW = 60 kDa.
	var sciHits atomic.Int32
	var cstHits atomic.Int32
	cstHTML := `<!doctype html><html><head>
		<script type="application/ld+json">
		{
			"@context": "https://schema.org",
			"@type": "Product",
			"name": "Phospho-Akt (Ser473) (D9E) XP Rabbit mAb",
			"productID": "4060",
			"url": "https://www.cellsignal.com/products/primary-antibodies/phospho-akt-ser473-d9e-xp-rabbit-mab/4060",
			"offers": [{"@type":"Offer","sku":"4060T"},{"@type":"Offer","sku":"4060S"}],
			"additionalProperty": [
				{"@type":"PropertyValue","name":"MW(kDa)","value":"60"},
				{"@type":"PropertyValue","name":"SOURCE","value":"Rabbit"}
			]
		}
		</script>
	</head><body><div><h3>Storage</h3><p>Store at -20°C.</p></div></body></html>`

	cstSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/products/4060" {
			cstHits.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(cstHTML))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer cstSrv.Close()

	sciSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sciHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":{"hits":[{"_source":{"item":{"name":"WRONG_NEBRASKA_MATCH","curie":"RRID:SCR_012465"}}}]}}`))
	}))
	defer sciSrv.Close()

	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[]}}`, "application/json")
	r := NewRouter(RouterConfig{
		CSTBase:         cstSrv.URL,
		SciCrunchBase:   sciSrv.URL,
		PubChemBase:     pcSrv.URL,
		AllowPrivateIPs: true,
	})
	svc := NewReagentLookupService(ReagentLookupConfig{
		Router:          r,
		CachePath:       filepath.Join(t.TempDir(), "livefix.json"),
		MinHostInterval: 5 * time.Millisecond,
	})

	// CST bare catalog direct lookup.
	for _, q := range []string{"CST 4060", "CST #4060", "CST 4060S"} {
		p, err := svc.Lookup(ctx, q)
		if err != nil {
			t.Fatalf("%q failed: %v", q, err)
		}
		if p.Vendor != "CST" || p.CatalogNo != "4060" {
			t.Errorf("%q: expected CST 4060, got %s %s", q, p.Vendor, p.CatalogNo)
		}
		if p.MolecularWeight != "60 kDa" {
			t.Errorf("%q: expected MW '60 kDa', got %q", q, p.MolecularWeight)
		}
		if p.StorageTemp != "-20°C" {
			t.Errorf("%q: expected StorageTemp -20°C, got %q", q, p.StorageTemp)
		}
		if p.AdapterName != "CST 专精适配" || p.AdapterTier != AdapterTierDirect {
			t.Errorf("%q: unexpected adapter %q/%q", q, p.AdapterName, p.AdapterTier)
		}
		if p.ProductURL != "https://www.cellsignal.com/products/primary-antibodies/phospho-akt-ser473-d9e-xp-rabbit-mab/4060" {
			t.Errorf("%q: expected canonical JSON-LD ProductURL, got %q", q, p.ProductURL)
		}
	}
	if cstHits.Load() == 0 {
		t.Fatal("expected CSTBase /products/4060 to be fetched")
	}

	// 3. Tier 3 bare catalog numbers must NOT hit SciCrunch and MUST return AdapterName/Tier/NeedsTextPaste/ProductURL.
	tier3Cats := []struct {
		query       string
		wantURLPart string
		wantAdapter string
	}{
		{"ab8245", "abcam.com/en-us/search?keywords=ab8245", "Abcam · 货号+粘贴"},
		{"sc-47778", "scbt.com/p/sc-47778", "Santa Cruz · 货号+粘贴"},
		{"Takara RR820A", "takarabiomed.com.cn/Search.aspx?keywords=RR820A", "Takara · 货号+粘贴"},
		{"Beyotime P0013B", "beyotime.com/product/P0013B.htm", "碧云天 · 货号+粘贴"},
		{"MCE HY-10249", "medchemexpress.cn/search.html?q=HY-10249", "MCE · 货号+粘贴"},
	}
	for _, tc := range tier3Cats {
		p, err := svc.Lookup(ctx, tc.query)
		if err != nil {
			t.Fatalf("%q failed: %v", tc.query, err)
		}
		if p.AdapterName != tc.wantAdapter || p.AdapterTier != AdapterTierPaste || !p.NeedsTextPaste {
			t.Errorf("%q: expected (%q, paste, NeedsTextPaste=true), got (%q, %q, %v)",
				tc.query, tc.wantAdapter, p.AdapterName, p.AdapterTier, p.NeedsTextPaste)
		}
		if !strings.Contains(p.ProductURL, tc.wantURLPart) {
			t.Errorf("%q: expected ProductURL containing %q, got %q", tc.query, tc.wantURLPart, p.ProductURL)
		}
	}
	if sciHits.Load() != 0 {
		t.Fatalf("BUG: bare catalog numbers hit SciCrunch resolver %d times!", sciHits.Load())
	}

	// 4. Canonical RRID normalization ("RRID:ab:2315049" -> "RRID:AB_2315049").
	for _, in := range []string{"RRID:AB_2315049", "RRID:ab_2315049", "RRID:ab:2315049", "ab:2315049", "  RRID: ab_2315049 "} {
		if got := normalizeRRID(in); got != "RRID:AB_2315049" {
			t.Errorf("normalizeRRID(%q) = %q, want RRID:AB_2315049", in, got)
		}
	}
	if cls := ClassifyReagentInput("RRID:ab:2315049"); cls.Kind != InputKindRRID || cls.RRID != "RRID:AB_2315049" {
		t.Errorf("ClassifyReagentInput(RRID:ab:2315049) = %+v", cls)
	}
}
