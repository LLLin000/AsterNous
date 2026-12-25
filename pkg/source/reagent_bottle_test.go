package source

import (
	"testing"
)

func TestBottleTempNoFalseNeg20FromCatalogOrDate(t *testing.T) {
	// P1 regression: D2650-100ML contains "-10", dates contain "-10"/"-15"/"-20"/"-25".
	// Room-temperature DMSO MUST resolve to RT, never -20°C.
	dmso := `Sigma-Aldrich
Dimethyl sulfoxide (DMSO)
Cat. No. D2650-100ML
CAS 67-68-5
Lot 2026-10-15
Store at Room Temperature
100 mL`
	p := ExtractReagentFromPastedText(dmso, "")
	if p.StorageTemp != "RT" {
		t.Fatalf("DMSO room-temp bottle misclassified: got StorageTemp=%q, want RT (profile=%+v)", p.StorageTemp, p)
	}
	if p.CatalogNo != "D2650-100ML" {
		t.Fatalf("expected CatalogNo=D2650-100ML, got %q", p.CatalogNo)
	}
	if p.Vendor != "Sigma-Aldrich" {
		t.Fatalf("expected Vendor=Sigma-Aldrich, got %q", p.Vendor)
	}
	if p.CAS != "67-68-5" {
		t.Fatalf("expected CAS=67-68-5, got %q", p.CAS)
	}
	if p.Name != "Dimethyl sulfoxide (DMSO)" {
		t.Fatalf("expected Name=Dimethyl sulfoxide (DMSO), got %q", p.Name)
	}

	// Ensure catalog codes and ISO dates never emit T:NEG20 feature bucket.
	falseNegCases := []string{
		"Cat. No. D2650-100ML",
		"Cat No HY-10219",
		"Catalog SC-2004",
		"Item AB-20",
		"Exp 2026-10-15",
		"Lot 2026-03-20",
		"保存条件: 室温 D2650-100ML",
		"Store at RT, Cat. No. AB-20",
		"CAS 10-20-3",
	}
	for _, s := range falseNegCases {
		feats := []string{}
		addMLTempBuckets(toLowerTrim(s), &feats)
		for _, f := range feats {
			if f == "T:NEG20" {
				t.Errorf("unexpected T:NEG20 bucket for %q", s)
			}
		}
	}

	// Real negative temperatures with unit or storage context MUST still emit T:NEG20.
	trueNegCases := []string{
		"-20°C",
		"-20℃",
		"-20 C",
		"-20度",
		"Store at -20",
		"储存 -15",
		"-20~-10°C",
		"Storage: -25°C",
		"保存温度: -20",
		"(-20°C)",
	}
	for _, s := range trueNegCases {
		feats := []string{}
		addMLTempBuckets(toLowerTrim(s), &feats)
		found := false
		for _, f := range feats {
			if f == "T:NEG20" {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected T:NEG20 bucket for %q, got %v", s, feats)
		}
	}
}

func toLowerTrim(s string) string {
	return lowerASCIIAndTrim(normalizeLineText(s))
}

func lowerASCIIAndTrim(s string) string {
	b := []byte(s)
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
		}
	}
	return string(b)
}

func TestBottleColonlessCatalogAndNamePriority(t *testing.T) {
	// Sinopharm ethanol bottle label: company header MUST NOT beat product name "无水乙醇".
	ethanol := `国药集团化学试剂有限公司
无水乙醇
分析纯 AR
货号 10009218
CAS 64-17-5
500 mL
常温密闭保存`
	p1 := ExtractReagentFromPastedText(ethanol, "")
	if p1.Vendor != "Sinopharm" {
		t.Errorf("expected Vendor=Sinopharm, got %q", p1.Vendor)
	}
	if p1.Name != "无水乙醇" {
		t.Errorf("expected Name=无水乙醇 (company header must not win), got %q", p1.Name)
	}
	if p1.CatalogNo != "10009218" {
		t.Errorf("expected CatalogNo=10009218, got %q", p1.CatalogNo)
	}
	if p1.CAS != "64-17-5" {
		t.Errorf("expected CAS=64-17-5, got %q", p1.CAS)
	}
	if p1.PackQty != 500 || p1.PackUnit != "mL" {
		t.Errorf("expected 500 mL, got %.3g %q", p1.PackQty, p1.PackUnit)
	}
	if p1.StorageTemp != "RT" {
		t.Errorf("expected StorageTemp=RT, got %q", p1.StorageTemp)
	}

	// CST antibody tube with bare #4060S catalog number.
	cst := `Cell Signaling Technology
Phospho-Akt (Ser473) (D9E) XP #4060S
100 μL
Store at -20°C`
	p2 := ExtractReagentFromPastedText(cst, "")
	if p2.Vendor != "Cell Signaling Technology" {
		t.Errorf("expected CST vendor, got %q", p2.Vendor)
	}
	if p2.CatalogNo != "4060S" {
		t.Errorf("expected CatalogNo=4060S, got %q", p2.CatalogNo)
	}
	if p2.StorageTemp != "-20°C" {
		t.Errorf("expected StorageTemp=-20°C, got %q", p2.StorageTemp)
	}

	// Colon-less catalog variants.
	catCases := []struct {
		line string
		want string
	}{
		{"Cat. No. D2650-100ML", "D2650-100ML"},
		{"Cat No D2650", "D2650"},
		{"#4060S", "4060S"},
		{"货号 10009218", "10009218"},
		{"Cat#HY-10219", "HY-10219"},
		{"Catalog Number P0013B", "P0013B"},
		{"REF 10009218", "10009218"},
		{"Lot #202603", ""},   // must not confuse lot with catalog
		{"Batch #12345", ""},  // must not confuse batch with catalog
		{"Tube #1", ""},       // too short
		{"Cat No label", ""},  // stopword
	}
	for _, tc := range catCases {
		if got := extractUnlabeledCatalog(tc.line); got != tc.want {
			t.Errorf("extractUnlabeledCatalog(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestDomesticVendorAliases(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"国药集团化学试剂有限公司", "Sinopharm"},
		{"Sinopharm Chemical Reagent", "Sinopharm"},
		{"阿拉丁", "Aladdin"},
		{"Aladdin Scientific", "Aladdin"},
		{"麦克林", "Macklin"},
		{"Macklin Biochemical", "Macklin"},
		{"索莱宝", "Solarbio"},
		{"Solarbio", "Solarbio"},
		{"碧云天生物技术", "Beyotime"},
		{"Beyotime", "Beyotime"},
		{"诺唯赞", "Vazyme"},
		{"Vazyme", "Vazyme"},
		{"生工生物工程", "Sangon"},
		{"Sangon Biotech", "Sangon"},
		{"迈瑞生物医疗", "Mindray"},
		{"Mindray", "Mindray"},
		{"上海泰坦科技", "Titan"},
		{"Titan Scientific", "Titan"},
		{"毕得医药", "Bidepharm"},
		{"Bidepharm", "Bidepharm"},
	}
	for _, tc := range cases {
		if got := detectVendorInText(tc.input); got != tc.want {
			t.Errorf("detectVendorInText(%q) = %q, want %q", tc.input, got, tc.want)
		}
		if got := canonicalVendor(tc.input); got != tc.want {
			t.Errorf("canonicalVendor(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
