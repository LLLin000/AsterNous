package source

import (
	"net/url"
	"regexp"
	"strings"
)

// Adapter tier identifiers matching the cross-repo ReagentProfile contract.
const (
	AdapterTierAPI    = "api"
	AdapterTierDirect = "direct"
	AdapterTierPaste  = "paste"
)

// VendorCapability describes one registered scientific source or vendor adapter.
type VendorCapability struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Tier             string   `json:"tier"` // "api" | "direct" | "paste"
	Domains          []string `json:"domains,omitempty"`
	GuaranteedFields []string `json:"guaranteedFields,omitempty"`
	FallbackHint     string   `json:"fallbackHint,omitempty"`
}

type vendorSpec struct {
	Capability    VendorCapability
	ShortName     string // e.g. "碧云天", "MCE", "Sigma/Merck"
	CanonicalName string // matches canonicalVendor()
	SkipHTTP      bool   // true for Tier 3 SPA/WAF hosts (0ms skip, never bypass)
	PivotPubChem  bool   // true when URL chemical slug/CAS may pivot to PubChem API
	PivotRRID     bool   // true when antibody/cell catalogNo may pivot to SciCrunch RRID
}

// vendorRegistry enumerates all explicitly supported open APIs (Tier 1),
// verified direct HTML adapters (Tier 2), and WAF/SPA paste-assisted vendors (Tier 3).
// Direct HTTP GET is ALWAYS skipped for SkipHTTP=true entries (never bypassed).
var vendorRegistry = []vendorSpec{
	// --- Tier 1: Official / Verified Open Scientific APIs ---
	{
		Capability: VendorCapability{
			ID:               "pubchem",
			Name:             "PubChem API",
			Tier:             AdapterTierAPI,
			Domains:          []string{"pubchem.ncbi.nlm.nih.gov"},
			GuaranteedFields: []string{"name", "molecularFormula", "mw", "cas", "productUrl"},
			FallbackHint:     "可输入 CAS 号或英文化合物名直接查询 PubChem",
		},
		ShortName:     "PubChem",
		CanonicalName: "PubChem",
	},
	{
		Capability: VendorCapability{
			ID:               "scicrunch",
			Name:             "SciCrunch RRID",
			Tier:             AdapterTierAPI,
			Domains:          []string{"scicrunch.org", "rrid.site"},
			GuaranteedFields: []string{"name", "vendor", "catalogNo", "rrid", "notes"},
			FallbackHint:     "可输入 RRID:AB_xxx 或品牌+抗体货号查询 SciCrunch",
		},
		ShortName:     "SciCrunch",
		CanonicalName: "SciCrunch",
	},
	{
		Capability: VendorCapability{
			ID:               "cellosaurus",
			Name:             "Cellosaurus API",
			Tier:             AdapterTierAPI,
			Domains:          []string{"api.cellosaurus.org", "cellosaurus.org"},
			GuaranteedFields: []string{"itemType", "sampleKind", "name", "rrid", "storageTemp", "notes", "productUrl"},
			FallbackHint:     "可输入细胞系名（如 HEK293T、HeLa、A549）或 CVCL_xxxx 查询 Cellosaurus",
		},
		ShortName:     "Cellosaurus",
		CanonicalName: "Cellosaurus",
	},

	// --- Tier 2: Verified Direct HTML Adapters ---
	{
		Capability: VendorCapability{
			ID:               "addgene",
			Name:             "Addgene 直连",
			Tier:             AdapterTierDirect,
			Domains:          []string{"addgene.org"},
			GuaranteedFields: []string{"itemType", "sampleKind", "name", "vendor", "catalogNo", "storageTemp", "notes", "productUrl"},
			FallbackHint:     "可输入 Addgene #48138 或粘贴 addgene.org 质粒页面链接",
		},
		ShortName:     "Addgene",
		CanonicalName: "Addgene",
		PivotRRID:     true,
	},
	{
		Capability: VendorCapability{
			ID:               "cst",
			Name:             "CST 专精适配",
			Tier:             AdapterTierDirect,
			Domains:          []string{"cellsignal.com", "cellsignal.cn", "cst-c.com.cn"},
			GuaranteedFields: []string{"name", "vendor", "catalogNo", "storageTemp", "notes", "productUrl"},
			FallbackHint:     "若网络超时或触发验证，请在浏览器 Ctrl+A 复制商品页文字直接粘贴",
		},
		ShortName:     "CST",
		CanonicalName: "Cell Signaling Technology",
		PivotRRID:     true,
	},

	// --- Tier 3: Domestic SPA / Bounce Sites (0ms skip HTTP, local paste adapter) ---
	{
		Capability: VendorCapability{
			ID:               "beyotime",
			Name:             "碧云天 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"beyotime.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "shelfLifeDays"},
			FallbackHint:     "官网为动态前端/反爬页面，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "碧云天",
		CanonicalName: "Beyotime",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "vazyme",
			Name:             "诺唯赞 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"vazyme.com", "vazymebiotech.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "shelfLifeDays"},
			FallbackHint:     "官网为动态前端/反爬页面，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "诺唯赞",
		CanonicalName: "Vazyme",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "solarbio",
			Name:             "索莱宝 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"solarbio.com", "solarbio.net"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "shelfLifeDays", "cas"},
			FallbackHint:     "官网为动态前端/反爬页面，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "索莱宝",
		CanonicalName: "Solarbio",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "servicebio",
			Name:             "赛维尔 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"servicebio.cn", "servicebio.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp"},
			FallbackHint:     "官网为动态前端/反爬页面，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "赛维尔",
		CanonicalName: "Servicebio",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "aladdin",
			Name:             "阿拉丁 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"aladdin-e.com", "aladdinsci.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "cas", "molecularFormula", "mw", "storageTemp"},
			FallbackHint:     "官网为动态前端/反爬页面，已优先尝试 PubChem 补全；其余字段请 Ctrl+A 复制粘贴离线解析",
		},
		ShortName:     "阿拉丁",
		CanonicalName: "Aladdin",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "sangon",
			Name:             "生工 · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"sangon.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp"},
			FallbackHint:     "官网为动态前端/反爬页面，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "生工",
		CanonicalName: "Sangon",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},

	// --- Tier 3: International WAF Sites (0ms skip HTTP, sanctioned pivot + paste) ---
	{
		Capability: VendorCapability{
			ID:               "sigma",
			Name:             "Sigma/Merck · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"sigmaaldrich.com", "merckmillipore.com", "merckgroup.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "cas", "mw", "storageTemp", "packQty"},
			FallbackHint:     "该官网启用了反爬保护，已优先尝试 PubChem 补全；规格/保存条件请 Ctrl+A 复制粘贴离线解析",
		},
		ShortName:     "Sigma/Merck",
		CanonicalName: "Sigma-Aldrich",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "thermo",
			Name:             "Thermo/Gibco · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"thermofisher.com", "invitrogen.com", "gibco.com", "fishersci.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "notes"},
			FallbackHint:     "该官网启用了反爬保护，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "Thermo/Gibco",
		CanonicalName: "Thermo Fisher",
		SkipHTTP:      true,
		PivotPubChem:  true,
		PivotRRID:     true,
	},
	{
		Capability: VendorCapability{
			ID:               "abcam",
			Name:             "Abcam · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"abcam.com", "abcam.cn"},
			GuaranteedFields: []string{"vendor", "catalogNo", "rrid", "storageTemp", "notes"},
			FallbackHint:     "该官网启用了反爬保护，已尝试 SciCrunch RRID 补全；稀释比/保存条件请 Ctrl+A 粘贴离线解析",
		},
		ShortName:     "Abcam",
		CanonicalName: "Abcam",
		SkipHTTP:      true,
		PivotRRID:     true,
	},
	{
		Capability: VendorCapability{
			ID:               "mce",
			Name:             "MCE · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"medchemexpress.com", "medchemexpress.cn"},
			GuaranteedFields: []string{"vendor", "catalogNo", "cas", "molecularFormula", "mw", "storageTemp", "notes"},
			FallbackHint:     "该官网启用了反爬保护，已优先尝试 PubChem 补全；溶解度/保存条件请 Ctrl+A 复制粘贴离线解析",
		},
		ShortName:     "MCE",
		CanonicalName: "MedChemExpress",
		SkipHTTP:      true,
		PivotPubChem:  true,
	},
	{
		Capability: VendorCapability{
			ID:               "takara",
			Name:             "Takara · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"takarabio.com", "takarabiomed.com.cn", "clontech.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "shelfLifeDays"},
			FallbackHint:     "该官网启用了反爬保护，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "Takara/NEB",
		CanonicalName: "Takara",
		SkipHTTP:      true,
	},
	{
		Capability: VendorCapability{
			ID:               "neb",
			Name:             "NEB · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"neb.com", "neb-china.com", "neb.uk.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "packQty", "storageTemp", "notes"},
			FallbackHint:     "该官网启用了反爬保护，请在浏览器 Ctrl+A 复制商品页文字后粘贴到此框离线解析",
		},
		ShortName:     "Takara/NEB",
		CanonicalName: "NEB",
		SkipHTTP:      true,
	},
	{
		Capability: VendorCapability{
			ID:               "biolegend",
			Name:             "BioLegend · 本地粘贴解析",
			Tier:             AdapterTierPaste,
			Domains:          []string{"biolegend.com"},
			GuaranteedFields: []string{"vendor", "catalogNo", "rrid", "storageTemp", "notes"},
			FallbackHint:     "该官网启用了反爬保护，已尝试 SciCrunch RRID 补全；稀释比/保存条件请 Ctrl+A 粘贴离线解析",
		},
		ShortName:     "BioLegend",
		CanonicalName: "BioLegend",
		SkipHTTP:      true,
		PivotRRID:     true,
	},
}

// ListVendorCapabilities returns a defensive copy of all registered vendor capabilities.
func ListVendorCapabilities() []VendorCapability {
	out := make([]VendorCapability, len(vendorRegistry))
	for i, s := range vendorRegistry {
		c := s.Capability
		if len(s.Capability.Domains) > 0 {
			c.Domains = append([]string(nil), s.Capability.Domains...)
		}
		if len(s.Capability.GuaranteedFields) > 0 {
			c.GuaranteedFields = append([]string(nil), s.Capability.GuaranteedFields...)
		}
		out[i] = c
	}
	return out
}

func normalizeRegistryHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	return strings.TrimSuffix(h, ".")
}

func lookupVendorSpecByHost(host string) (vendorSpec, bool) {
	h := normalizeRegistryHost(host)
	if h == "" {
		return vendorSpec{}, false
	}
	for _, spec := range vendorRegistry {
		for _, d := range spec.Capability.Domains {
			if h == d || strings.HasSuffix(h, "."+d) {
				return spec, true
			}
		}
	}
	return vendorSpec{}, false
}

func lookupVendorSpecByID(id string) (vendorSpec, bool) {
	target := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range vendorRegistry {
		if strings.ToLower(spec.Capability.ID) == target {
			return spec, true
		}
	}
	return vendorSpec{}, false
}

func isTierPasteHost(host string) bool {
	spec, ok := lookupVendorSpecByHost(host)
	return ok && spec.SkipHTTP
}

// --- Cross-source chemical slug / CAS extraction for Tier 3 -> PubChem pivot ---

var (
	reSlugGenericWords = map[string]bool{
		"product": true, "products": true, "productdetail": true, "detail": true, "details": true,
		"goods": true, "item": true, "items": true, "order": true, "catalog": true, "catalogue": true,
		"inhibitor": true, "inhibitors": true, "agonist": true, "agonists": true, "antagonist": true,
		"activator": true, "reagent": true, "reagents": true, "chemical": true, "chemicals": true,
		"compound": true, "compounds": true, "molecule": true, "small-molecule": true, "biochemicals": true,
		"search": true, "index": true, "home": true, "shop": true, "store": true, "buy": true,
		"p": true, "s": true, "en": true, "us": true, "cn": true, "zh": true, "uk": true, "de": true,
		"fr": true, "jp": true, "en-us": true, "zh-cn": true, "zh_cn": true, "en_us": true,
		"sigma": true, "aldrich": true, "sial": true, "merck": true, "supelco": true, "millipore": true,
		"roche": true, "abcam": true, "beyotime": true, "vazyme": true, "solarbio": true, "aladdin": true,
		"sangon": true, "mce": true, "medchemexpress": true, "thermo": true, "gibco": true, "invitrogen": true,
		"primary-antibodies": true, "secondary-antibodies": true, "antibodies": true, "antibody": true,
		"elisa-kits": true, "kits": true, "assay-kits": true, "proteins": true, "buffers": true,
		"life-science": true, "molecular-biology": true, "cell-culture": true,
	}
	reSlugCatalogLike = regexp.MustCompile(`(?i)^(?:hy[-_]?\d+[a-z0-9]*|ab\d{3,7}|sc-\d+[a-z]*|[a-z]{1,4}[-_]?\d{3,8}[a-z0-9]*|\d+(?:[-_]\d+)*)$`)
	reSlugAlphaChem   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{2,48}$`)
)

// extractChemicalPivotFromURL returns a valid CAS number and/or chemical name
// slug embedded in a Tier 3 vendor URL for sanctioned PubChem API pivot.
// It returns ("", "") for pure catalog-code URLs or antibody/kit pages.
func extractChemicalPivotFromURL(rawURL string) (cas string, chemName string) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", ""
	}
	full := u.Path
	if u.RawQuery != "" {
		full += "?" + u.RawQuery
	}

	// 1. Valid CAS number anywhere in path or query.
	for _, m := range reCASCandidate.FindAllStringSubmatch(full, -1) {
		if isValidCAS(m[1]) {
			cas = m[1]
			break
		}
	}

	// 2. Explicit query parameter (e.g. ?q=rapamycin, ?keyword=dmso).
	q := u.Query()
	for _, key := range []string{"cas", "casno", "cas_no"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" && isValidCAS(val) {
			cas = val
			break
		}
	}
	for _, key := range []string{"q", "keyword", "name", "chemical"} {
		if val := strings.TrimSpace(q.Get(key)); val != "" {
			if cand := cleanChemSlug(val); cand != "" {
				return cas, cand
			}
		}
	}

	// 3. Walk path segments from right to left to grab the product slug.
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := len(segs) - 1; i >= 0; i-- {
		seg := segs[i]
		if unesc, err := url.PathUnescape(seg); err == nil {
			seg = unesc
		}
		// Strip trailing file extension.
		for _, ext := range []string{".html", ".htm", ".aspx", ".php", ".jsp"} {
			if strings.HasSuffix(strings.ToLower(seg), ext) {
				seg = seg[:len(seg)-len(ext)]
				break
			}
		}
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if cand := cleanChemSlug(seg); cand != "" {
			return cas, cand
		}
	}
	return cas, ""
}

func cleanChemSlug(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	if reSlugGenericWords[low] {
		return ""
	}
	if strings.Contains(low, "antibod") || strings.Contains(low, "elisa") ||
		strings.Contains(low, "qpcr") || strings.Contains(low, "pcr-mix") ||
		strings.Contains(low, "polymerase") || strings.Contains(low, "plasmid") ||
		strings.Contains(low, "lysis-buffer") {
		return ""
	}
	// Reject catalog-like codes, pure digits, or short 1-2 char segments.
	if len(s) < 3 || reSlugCatalogLike.MatchString(s) {
		return ""
	}
	// Skip non-ASCII segments (PubChem name API requires English/ASCII names).
	for i := 0; i < len(s); i++ {
		if s[i] > 127 {
			return ""
		}
	}
	// Skip obvious SKU suffixes like "d8418-500ml" or "a5441".
	parts := strings.Split(s, "-")
	if len(parts) == 2 && reSlugCatalogLike.MatchString(parts[0]) {
		return ""
	}
	if !reSlugAlphaChem.MatchString(strings.ReplaceAll(s, " ", "-")) {
		return ""
	}
	// Convert hyphens to spaces for multi-word names like "dimethyl-sulfoxide".
	if strings.Contains(s, "-") && !isChemicalHyphenatedName(low) {
		return strings.ReplaceAll(s, "-", " ")
	}
	return s
}

// vendorCatalogURL builds a direct official product/search URL for registered
// Tier 3 vendors when a user enters a bare catalog number (e.g. "Beyotime P0013B",
// "ab8245", "Takara RR820A", "sc-47778").
func vendorCatalogURL(canonicalVendorName, catalogNo string) (officialURL string, shortName string, ok bool) {
	cat := strings.TrimPrefix(strings.TrimSpace(catalogNo), "#")
	if cat == "" {
		return "", "", false
	}
	esc := url.QueryEscape(cat)
	pathEsc := url.PathEscape(cat)
	switch canonicalVendorName {
	case "Beyotime":
		return "https://www.beyotime.com/product/" + pathEsc + ".htm", "碧云天", true
	case "Vazyme":
		return "https://www.vazyme.com/product/" + pathEsc + ".html", "诺唯赞", true
	case "Solarbio":
		return "https://www.solarbio.com/search.php?q=" + esc, "索莱宝", true
	case "Servicebio":
		return "https://www.servicebio.cn/search?keyword=" + esc, "赛维尔", true
	case "Aladdin":
		return "https://www.aladdin-e.com/zh_cn/" + pathEsc + ".html", "阿拉丁", true
	case "Sangon":
		return "https://www.sangon.com/productDetail?productInfo.code=" + esc, "生工", true
	case "Sigma-Aldrich":
		return "https://www.sigmaaldrich.com/US/en/search/" + pathEsc, "Sigma/Merck", true
	case "Thermo Fisher":
		return "https://www.thermofisher.com/order/catalog/product/" + pathEsc, "Thermo/Gibco", true
	case "Abcam":
		return "https://www.abcam.com/en-us/search?keywords=" + esc, "Abcam", true
	case "Santa Cruz":
		return "https://www.scbt.com/p/" + strings.ToLower(pathEsc), "Santa Cruz", true
	case "MedChemExpress":
		return "https://www.medchemexpress.cn/search.html?q=" + esc, "MCE", true
	case "Takara":
		return "https://www.takarabiomed.com.cn/Search.aspx?keywords=" + esc, "Takara", true
	case "NEB":
		return "https://www.neb.com/en-us/products/" + strings.ToLower(pathEsc), "NEB", true
	case "BioLegend":
		return "https://www.biolegend.com/en-us/search-results?Keywords=" + esc, "BioLegend", true
	default:
		return "", "", false
	}
}

func isChemicalHyphenatedName(low string) bool {
	// Keep chemical prefixes like "l-", "d-", "n-", "2-", "cis-", "trans-".
	for _, p := range []string{"l-", "d-", "dl-", "n-", "o-", "s-", "cis-", "trans-", "alpha-", "beta-", "gamma-"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
