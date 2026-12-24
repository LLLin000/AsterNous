package source

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func zlibCompress(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeUTF16BEHex(s string) string {
	u16 := utf16.Encode([]rune(s))
	raw := make([]byte, len(u16)*2)
	for i, c := range u16 {
		raw[i*2] = byte(c >> 8)
		raw[i*2+1] = byte(c)
	}
	return strings.ToUpper(hex.EncodeToString(raw))
}

func buildPDFWithObjects(objs []struct {
	num    int
	header string
	stream []byte
}) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	for _, o := range objs {
		fmt.Fprintf(&buf, "%d 0 obj\n%s\n", o.num, o.header)
		if o.stream != nil {
			buf.WriteString("stream\n")
			buf.Write(o.stream)
			buf.WriteString("\nendstream\n")
		}
		buf.WriteString("endobj\n")
	}
	buf.WriteString("%%EOF\n")
	return buf.Bytes()
}

func buildEnglishCOAPDF(t *testing.T) []byte {
	t.Helper()
	content := strings.Join([]string{
		"BT",
		"/F1 12 Tf",
		"(MedChemExpress Certificate of Analysis) Tj",
		"(Product Name: Rapamycin) Tj",
		"(Catalog No.: HY-10219) Tj",
		"(Lot No.: AJF1042A) Tj",
		"(Expiry Date: 06/2028) Tj",
		"(CAS: 53123-88-9) Tj",
		"(Molecular Weight: 914.17 g/mol) Tj",
		"(Size: 5 mg) Tj",
		"(Storage: Store at -20°C, protect from light) Tj",
		"(Page 1 of 2) Tj",
		"ET",
	}, "\n")
	comp := zlibCompress(t, []byte(content))
	return buildPDFWithObjects([]struct {
		num    int
		header string
		stream []byte
	}{
		{1, "<< /Type /Catalog /Pages 2 0 R >>", nil},
		{2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil},
		{3, "<< /Type /Page /Parent 2 0 R /Contents 4 0 R >>", nil},
		{4, fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>", len(comp)), comp},
	})
}

func buildChineseCIDToUnicodePDF(t *testing.T) []byte {
	t.Helper()
	lines := []string{
		"碧云天 RIPA裂解液(强)",
		"货号: P0013B",
		"规格: 100 mL",
		"批号: 20260318A",
		"保存条件: -20℃避光保存",
		"有效期至: 2027年12月",
		"分子量: 78.13 g/mol",
		"CAS: 67-68-5",
	}

	// Build a realistic CID map using BOTH beginbfrange (contiguous ASCII range)
	// and beginbfchar (CJK glyphs + ℃).
	runeToCID := map[rune]uint16{}
	var bfChars []string
	nextCID := uint16(0x0100)

	// Map ASCII 0x20..0x7E via beginbfrange (<0001> <005F> <0020>).
	for r := rune(0x20); r <= 0x7E; r++ {
		runeToCID[r] = uint16(1 + (r - 0x20))
	}

	// Map every non-ASCII rune used in lines via beginbfchar.
	for _, ln := range lines {
		for _, r := range ln {
			if r <= 0x7E {
				continue
			}
			if _, ok := runeToCID[r]; !ok {
				cid := nextCID
				nextCID++
				runeToCID[r] = cid
				bfChars = append(bfChars, fmt.Sprintf("<%04X> <%s>", cid, encodeUTF16BEHex(string(r))))
			}
		}
	}

	// Include an array-form bfrange entry too so both forms are exercised.
	cmapText := "/CIDInit /ProcSet findresource begin\n" +
		"12 dict begin\n" +
		"begincmap\n" +
		"1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n" +
		"1 beginbfrange\n<0001> <005F> <0020>\nendbfrange\n" +
		fmt.Sprintf("%d beginbfchar\n%s\nendbfchar\n", len(bfChars), strings.Join(bfChars, "\n")) +
		"endcmap\nend\nend\n"
	cmapComp := zlibCompress(t, []byte(cmapText))

	var content strings.Builder
	content.WriteString("BT\n/F2 10 Tf\n")
	for _, ln := range lines {
		var hexLine strings.Builder
		for _, r := range ln {
			fmt.Fprintf(&hexLine, "%04X", runeToCID[r])
		}
		fmt.Fprintf(&content, "<%s> Tj\n", hexLine.String())
	}
	content.WriteString("ET\n")
	contentComp := zlibCompress(t, []byte(content.String()))

	return buildPDFWithObjects([]struct {
		num    int
		header string
		stream []byte
	}{
		{1, "<< /Type /Catalog /Pages 2 0 R >>", nil},
		{2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", nil},
		{3, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F2 5 0 R >> >> /Contents 4 0 R >>", nil},
		{4, fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>", len(contentComp)), contentComp},
		{5, "<< /Type /Font /Subtype /Type0 /BaseFont /NotoSansCJK /ToUnicode 6 0 R >>", nil},
		{6, fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>", len(cmapComp)), cmapComp},
	})
}

func TestExtractReagentFromEnglishCOAPDF(t *testing.T) {
	pdf := buildEnglishCOAPDF(t)
	p, err := ExtractReagentFromPDF(pdf, "HY-10219_COA.pdf")
	if err != nil {
		t.Fatalf("ExtractReagentFromPDF failed: %v", err)
	}
	if p.NeedsTextPaste {
		t.Fatalf("expected readable English COA PDF, got fallback: %+v", p)
	}
	if p.Vendor != "MedChemExpress" || p.CatalogNo != "HY-10219" {
		t.Errorf("expected MedChemExpress HY-10219, got %s %s", p.Vendor, p.CatalogNo)
	}
	if p.LotNo != "AJF1042A" {
		t.Errorf("expected LotNo AJF1042A, got %q", p.LotNo)
	}
	if p.ExpiresOn != "2028-06-30" {
		t.Errorf("expected ExpiresOn 2028-06-30, got %q", p.ExpiresOn)
	}
	if p.StorageTemp != "-20°C" || !p.LightSensitive {
		t.Errorf("expected -20°C + lightSensitive, got temp=%q light=%v", p.StorageTemp, p.LightSensitive)
	}
	if p.CAS != "53123-88-9" || p.MolecularWeight != "914.17 g/mol" {
		t.Errorf("expected CAS/MW, got cas=%q mw=%q", p.CAS, p.MolecularWeight)
	}
	if p.PackQty != 5 || p.PackUnit != "mg" {
		t.Errorf("expected 5 mg, got %.3g %q", p.PackQty, p.PackUnit)
	}
	if p.AdapterName != "MCE · 说明书 PDF" || p.AdapterTier != AdapterTierDirect {
		t.Errorf("unexpected adapter: %q/%q", p.AdapterName, p.AdapterTier)
	}
	if p.SourceLabel != "PDF 说明书解析" {
		t.Errorf("unexpected SourceLabel: %q", p.SourceLabel)
	}
}

func TestExtractReagentFromChineseCIDToUnicodePDF(t *testing.T) {
	pdf := buildChineseCIDToUnicodePDF(t)

	// Verify ExtractPDFText itself decodes CMap correctly.
	txt, readable, _ := ExtractPDFText(pdf)
	if !readable {
		t.Fatalf("expected readable Chinese PDF text, got unreadable: %q", txt)
	}
	for _, want := range []string{"碧云天", "P0013B", "-20℃避光保存", "20260318A", "2027年12月"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("ExtractPDFText missing %q in decoded output:\n%s", want, txt)
		}
	}

	p, err := ExtractReagentFromPDF(pdf, "Beyotime_P0013B_说明书.pdf")
	if err != nil {
		t.Fatalf("ExtractReagentFromPDF failed: %v", err)
	}
	if p.NeedsTextPaste {
		t.Fatalf("expected readable Chinese PDF profile, got fallback: %+v", p)
	}
	if p.Vendor != "Beyotime" || p.CatalogNo != "P0013B" {
		t.Errorf("expected Beyotime P0013B, got %s %s", p.Vendor, p.CatalogNo)
	}
	if p.StorageTemp != "-20°C" || !p.LightSensitive {
		t.Errorf("expected -20°C + lightSensitive, got temp=%q light=%v", p.StorageTemp, p.LightSensitive)
	}
	if p.PackQty != 100 || p.PackUnit != "mL" {
		t.Errorf("expected 100 mL, got %.3g %q", p.PackQty, p.PackUnit)
	}
	if p.LotNo != "20260318A" {
		t.Errorf("expected LotNo 20260318A, got %q", p.LotNo)
	}
	if p.ExpiresOn != "2027-12-31" {
		t.Errorf("expected ExpiresOn 2027-12-31, got %q", p.ExpiresOn)
	}
	if p.CAS != "67-68-5" || p.MolecularWeight != "78.13 g/mol" {
		t.Errorf("expected CAS/MW, got cas=%q mw=%q", p.CAS, p.MolecularWeight)
	}
	if p.AdapterName != "碧云天 · 说明书 PDF" || p.AdapterTier != AdapterTierDirect {
		t.Errorf("unexpected adapter: %q/%q", p.AdapterName, p.AdapterTier)
	}
	if p.SourceLabel != "PDF 说明书解析" {
		t.Errorf("unexpected SourceLabel: %q", p.SourceLabel)
	}
}

func TestExtractPDFUTF16BEBOM(t *testing.T) {
	hexStr := "FEFF" + encodeUTF16BEHex("保存条件: -80°C 避光保存")
	content := "BT\n/F1 12 Tf\n<" + hexStr + "> Tj\nET\n"
	pdf := buildPDFWithObjects([]struct {
		num    int
		header string
		stream []byte
	}{
		{1, "<< /Type /Catalog >>", nil},
		{2, fmt.Sprintf("<< /Length %d >>", len(content)), []byte(content)},
	})
	txt, readable, _ := ExtractPDFText(pdf)
	if !readable || !strings.Contains(txt, "保存条件: -80°C 避光保存") {
		t.Fatalf("UTF-16BE BOM decode failed: readable=%v txt=%q", readable, txt)
	}
}

func TestExtractReagentFromScannedPDFFallback(t *testing.T) {
	// Fake scanned PDF with no text operators (only binary image stream placeholder).
	scanned := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n2 0 obj\n<< /Subtype /Image /Length 16 >>\nstream\n\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\nendstream\nendobj\n%%EOF\n")
	p, err := ExtractReagentFromPDF(scanned, "Beyotime_P0013B_COA.pdf")
	if err != nil {
		t.Fatalf("scanned PDF should degrade calmly without error, got: %v", err)
	}
	if !p.NeedsTextPaste {
		t.Fatalf("expected NeedsTextPaste=true for scanned PDF")
	}
	if p.AdapterName != "说明书 PDF" || p.AdapterTier != AdapterTierPaste || p.SourceLabel != "PDF 说明书解析" {
		t.Errorf("unexpected fallback metadata: %+v", p)
	}
	if !strings.Contains(p.Notice, "扫描图片") {
		t.Errorf("expected calm Chinese scanned-PDF notice, got %q", p.Notice)
	}
	if p.Vendor != "Beyotime" || p.CatalogNo != "P0013B" {
		t.Errorf("expected filename hints Beyotime/P0013B, got %q/%q", p.Vendor, p.CatalogNo)
	}
}

func TestCOADateNormalizationAndLotNo(t *testing.T) {
	cases := []struct {
		line    string
		wantLot string
		wantExp string
	}{
		{"Lot: AJF1042A | Expiry Date: 2028-06-30", "AJF1042A", "2028-06-30"},
		{"Batch No.: SLCD9981 | Exp: 02/2028", "SLCD9981", "2028-02-29"},
		{"批号：20260318A | 有效期至：2027年2月", "20260318A", "2027-02-28"},
		{"Production Lot: B2603-01 | Best Before: 15 Jun 2028", "B2603-01", "2028-06-15"},
		{"Lot No.: see label | Exp Date: 2027/12/05", "", "2027-12-05"},
	}
	for _, tc := range cases {
		lines := []string{tc.line}
		if got := extractCOALotNo(lines); got != tc.wantLot {
			t.Errorf("%q LotNo: got %q, want %q", tc.line, got, tc.wantLot)
		}
		if got := extractCOAExpiresOn(lines); got != tc.wantExp {
			t.Errorf("%q ExpiresOn: got %q, want %q", tc.line, got, tc.wantExp)
		}
	}
}

func TestRouterFinishPDFAttachesReagentProfile(t *testing.T) {
	vaultDir := t.TempDir()
	pdf := buildChineseCIDToUnicodePDF(t)
	pdfPath := filepath.Join(vaultDir, "P0013B_datasheet.pdf")
	if err := os.WriteFile(pdfPath, pdf, 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewRouter(RouterConfig{VaultRoot: vaultDir})
	rec, err := r.Read(context.Background(), "vault://P0013B_datasheet.pdf")
	if err != nil {
		t.Fatalf("Router.Read vault PDF failed: %v", err)
	}
	rp, ok := rec.Metadata.Extra["reagent_profile"].(ReagentProfile)
	if !ok {
		t.Fatalf("expected reagent_profile in Metadata.Extra, got %#v", rec.Metadata.Extra)
	}
	if rp.CatalogNo != "P0013B" || rp.LotNo != "20260318A" || rp.ExpiresOn != "2027-12-31" {
		t.Fatalf("unexpected attached reagent_profile: %+v", rp)
	}
	if !strings.HasPrefix(rec.Excerpt, "[Reagent Profile]\n") {
		t.Fatalf("expected [Reagent Profile] prefix in Excerpt, got %q", rec.Excerpt)
	}
}

func TestStressFixesP0P1P2(t *testing.T) {
	ctx := context.Background()

	// P0: Cross-instance shared disk cache reload & merge (zero stale overwrite).
	cacheFile := filepath.Join(t.TempDir(), "shared_reagent_cache.json")
	pcSrv := staticServer(t, `{"PropertyTable":{"Properties":[{"CID":679,"Title":"DMSO","MolecularFormula":"C2H6OS","MolecularWeight":"78.13"}]}}`, "application/json")
	csSrv := staticServer(t, `{"Cellosaurus":{"cell-line-list":[{"accession-list":[{"value":"CVCL_0063","type":"primary"}],"name-list":[{"value":"HEK293T","type":"identifier"}],"category":"Transformed cell line"}]}}`, "application/json")
	r1 := NewRouter(RouterConfig{PubChemBase: pcSrv.URL, CellosaurusBase: csSrv.URL})
	r2 := NewRouter(RouterConfig{PubChemBase: pcSrv.URL, CellosaurusBase: csSrv.URL})
	svc1 := NewReagentLookupService(ReagentLookupConfig{Router: r1, CachePath: cacheFile})
	svc2 := NewReagentLookupService(ReagentLookupConfig{Router: r2, CachePath: cacheFile})

	// Prime svc1 & svc2 with first entry so BOTH have cacheLoaded == true.
	if _, err := svc1.Lookup(ctx, "67-68-5"); err != nil {
		t.Fatal(err)
	}
	p2a, err := svc2.Lookup(ctx, "67-68-5")
	if err != nil || !p2a.FromCache {
		t.Fatalf("expected initial disk cache hit on svc2, got err=%v fromCache=%v", err, p2a.FromCache)
	}
	// Now svc1 writes a brand-new entry (HEK293T). svc2 MUST reload it on next read!
	if _, err := svc1.Lookup(ctx, "HEK293T"); err != nil {
		t.Fatal(err)
	}
	p2b, err := svc2.Lookup(ctx, "HEK293T")
	if err != nil || !p2b.FromCache || p2b.RRID != "CVCL_0063" {
		t.Fatalf("expected fresh cross-instance disk cache hit for HEK293T on svc2, got err=%v p=%+v", err, p2b)
	}

	// P1: COA patterns (Retest Date, 2-digit lot, 控制号, 31-Dec-2027, MM/YY, split 2-column lines).
	coaCases := []struct {
		lines   []string
		wantLot string
		wantExp string
	}{
		{[]string{"Lot: 26", "Retest Date: 2028/03/15"}, "26", "2028-03-15"},
		{[]string{"控制号：CTL-908", "复验日期：2027-11-30"}, "CTL-908", "2027-11-30"},
		{[]string{"Control No.: CN882", "Use By: 31-Dec-2027"}, "CN882", "2027-12-31"},
		{[]string{"Batch No.: AB-22", "Exp: 03/28"}, "AB-22", "2028-03-31"},
		{[]string{"Lot No.:", "GR3412890-1", "Expiry Date:", "2028-06-30"}, "GR3412890-1", "2028-06-30"},
	}
	for _, tc := range coaCases {
		if got := extractCOALotNo(tc.lines); got != tc.wantLot {
			t.Errorf("%v LotNo: got %q, want %q", tc.lines, got, tc.wantLot)
		}
		if got := extractCOAExpiresOn(tc.lines); got != tc.wantExp {
			t.Errorf("%v ExpiresOn: got %q, want %q", tc.lines, got, tc.wantExp)
		}
	}

	// P1: Thousands-separator commas in pack sizes (10,000 units -> 10000 U).
	pe := ExtractReagentFromPastedText("T4 DNA Ligase\nCatalog No.: M0202S\nSize: 10,000 units\nStorage: -20°C", "")
	if pe.PackQty != 10000 || pe.PackUnit != "U" {
		t.Errorf("expected 10000 U for '10,000 units', got %.3g %q", pe.PackQty, pe.PackUnit)
	}

	// P2: Filename catalog extraction edge cases.
	fnCases := []struct {
		fn      string
		wantVen string
		wantCat string
	}{
		{"Vazyme_Q711-02_20260318.pdf", "Vazyme", "Q711-02"},
		{"CST_4060_datasheet.pdf", "Cell Signaling Technology", "4060"},
		{"Beyotime_P0013B_COA.pdf", "Beyotime", "P0013B"},
		{"Abcam_ab8245_COA.pdf", "Abcam", "ab8245"},
		{"MCE_HY-10219_MSDS.pdf", "MedChemExpress", "HY-10219"},
	}
	for _, tc := range fnCases {
		v, c := parseReagentHintsFromFilename(tc.fn)
		if v != tc.wantVen || c != tc.wantCat {
			t.Errorf("filename %q: got (%q, %q), want (%q, %q)", tc.fn, v, c, tc.wantVen, tc.wantCat)
		}
	}

	// P2: Ultra-short valid label PDF ("Batch: B2902 | Exp: 02/2029").
	shortContent := "BT\n/F1 12 Tf\n(Batch: B2902 | Exp: 02/2029) Tj\nET\n"
	shortPDF := buildPDFWithObjects([]struct {
		num    int
		header string
		stream []byte
	}{
		{1, "<< /Type /Catalog >>", nil},
		{2, fmt.Sprintf("<< /Length %d >>", len(shortContent)), []byte(shortContent)},
	})
	ps, err := ExtractReagentFromPDF(shortPDF, "label.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if ps.NeedsTextPaste || ps.LotNo != "B2902" || ps.ExpiresOn != "2029-02-28" {
		t.Errorf("expected ultra-short label PDF parsed cleanly, got %+v", ps)
	}
}
