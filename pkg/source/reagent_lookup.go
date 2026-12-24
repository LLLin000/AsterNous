package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ExternalLookupMode controls whether ReagentLookupService may hit the network.
type ExternalLookupMode string

const (
	LookupModeManual  ExternalLookupMode = "manual"  // 默认：仅显式点击/Enter 才允许出网
	LookupModeOffline ExternalLookupMode = "offline" // 离线模式：禁止任何外网请求，仅本地缓存+文本解析
)

// InputKind classifies user input inside pantry/switcher fields.
type InputKind string

const (
	InputKindPlainName  InputKind = "plain_name"  // 普通中文/英文自配名称（不点亮外查提示）
	InputKindCatalogNo  InputKind = "catalog_no"  // 品牌+货号 或 典型货号格式（如 Takara RR820A, CST 4060, ab8245, P0013B）
	InputKindCAS        InputKind = "cas"         // CAS 登记号（如 67-68-5）
	InputKindRRID       InputKind = "rrid"        // RRID（如 RRID:AB_2315049）
	InputKindURL        InputKind = "url"         // http(s):// 产品页链接
	InputKindPastedText InputKind = "pasted_text" // 多行/包含规格标签的网页复制文本（走纯本地 KB 解析）
)

// InputClassification is the 0ms pure-local result of ClassifyReagentInput.
type InputClassification struct {
	Kind       InputKind `json:"kind"`
	Vendor     string    `json:"vendor,omitempty"`
	CatalogNo  string    `json:"catalogNo,omitempty"`
	CAS        string    `json:"cas,omitempty"`
	RRID       string    `json:"rrid,omitempty"`
	ProductURL string    `json:"productUrl,omitempty"`
	Lookupable bool      `json:"lookupable"` // true 时 UI 才亮起 ✦ 补全/查档案 胶囊
}

// FieldProvenance records where each ReagentProfile field originated.
type FieldProvenance string

const (
	ProvAPI     FieldProvenance = "api"      // PubChem / SciCrunch RRID 等权威 API（绿点）
	ProvJSONLD  FieldProvenance = "jsonld"   // schema.org/Product JSON-LD / OpenGraph（绿点）
	ProvKBModel FieldProvenance = "kb_model" // KB 级纯 Go 轻量模型抽取（琥珀点）
	ProvURLRule FieldProvenance = "url_rule" // 本地 URL 规则拆解（绿点）
)

// ReagentProfile is the unified output returned by ReagentLookupService.
type ReagentProfile struct {
	Name                string                     `json:"name,omitempty"`
	Vendor              string                     `json:"vendor,omitempty"`
	CatalogNo           string                     `json:"catalogNo,omitempty"`
	CAS                 string                     `json:"cas,omitempty"`
	RRID                string                     `json:"rrid,omitempty"`
	MolecularFormula    string                     `json:"molecularFormula,omitempty"`
	MolecularWeight     string                     `json:"molecularWeight,omitempty"` // 如 "78.13 g/mol"
	StorageTemp         string                     `json:"storageTemp,omitempty"`     // "-196°C" | "-80°C" | "-20°C" | "4°C" | "RT"
	LightSensitive      bool                       `json:"lightSensitive,omitempty"`
	PackQty             float64                    `json:"packQty,omitempty"`
	PackUnit            string                     `json:"packUnit,omitempty"` // "μL"|"mL"|"L"|"mg"|"g"|"kg"|"管"|"盒"|"U"|"T"
	VolumeNote          string                     `json:"volumeNote,omitempty"`
	ShelfLifeDays       int                        `json:"shelfLifeDays,omitempty"`
	OpenedShelfLifeDays int                        `json:"openedShelfLifeDays,omitempty"`
	LotNo               string                     `json:"lotNo,omitempty"`     // COA 批次号，如 "AJF1042A" / "20260318A"
	ExpiresOn           string                     `json:"expiresOn,omitempty"` // COA 规范到期日 "YYYY-MM-DD"
	ProductURL          string                     `json:"productUrl,omitempty"`
	SDSURL              string                     `json:"sdsUrl,omitempty"`
	Notes               string                     `json:"notes,omitempty"`
	ItemType            string                     `json:"itemType,omitempty"`    // "" | "reagent" | "biosample"
	SampleKind          string                     `json:"sampleKind,omitempty"`  // "" | "细胞株" | "质粒" | "菌株" | "组织"
	AdapterName         string                     `json:"adapterName,omitempty"` // 如 "PubChem API" / "CST 专精适配" / "碧云天 · 本地粘贴解析"
	AdapterTier         string                     `json:"adapterTier,omitempty"` // "api" | "direct" | "paste"
	Sources             map[string]FieldProvenance `json:"sources,omitempty"`     // key: 字段名如 "name","storageTemp","packQty","cas","mw"
	SourceLabel         string                     `json:"sourceLabel,omitempty"`  // 如 "PubChem API" / "JSON-LD + KB解析" / "本地文本解析"
	FromCache           bool                       `json:"fromCache,omitempty"`
	NeedsTextPaste      bool                       `json:"needsTextPaste,omitempty"` // true 表示目标官网启用了反爬保护，引导复制页面文字本地解析
	Notice              string                     `json:"notice,omitempty"`         // 冷静的一句话说明
}

// ReagentLookupConfig configures ReagentLookupService.
type ReagentLookupConfig struct {
	Router          *Router
	CachePath       string        // 默认 <vault>/.asterlab/cache/reagent_lookup.json
	CacheTTL        time.Duration // 默认 30 * 24h
	MinHostInterval time.Duration // 单域名最小间隔，默认 2s
	Mode            ExternalLookupMode
}

const (
	defaultReagentCacheTTL    = 30 * 24 * time.Hour
	defaultMinHostInterval    = 2 * time.Second
	noticeOfflineMode         = "当前为离线模式，仅执行本地解析"
	noticeBotWallPasteSuggest = "该官网启用了反爬保护，可在浏览器复制商品页文字后直接粘贴到此框，本地离线解析填入"
)

func isHardBotWallHost(host string) bool {
	return isTierPasteHost(host)
}

// --- Input classification & local URL parser (0ms) ----------------------------

var (
	rePureCAS   = regexp.MustCompile(`(?i)^(?:cas(?:\s*(?:no\.?|#|:))?\s*)?(\d{2,7}-\d{2}-\d)$`)
	rePureRRID  = regexp.MustCompile(`(?i)^(RRID:\s*[A-Za-z]+[:_][A-Za-z0-9-]+)$`)
	reCatAbcam  = regexp.MustCompile(`(?i)\b(ab\d{3,7})\b`)
	reCatSC     = regexp.MustCompile(`(?i)\b(sc-\d{3,7}[A-Za-z]*)\b`)
	reCatMCE    = regexp.MustCompile(`(?i)\b(HY-[A-Za-z0-9]+)\b`)
	reCatSKU    = regexp.MustCompile(`^[A-Za-z]{1,4}[-_]?\d{3,8}(?:[-_][A-Za-z0-9]{1,4}|[A-Za-z]{0,3})?$`)
	reCatHash   = regexp.MustCompile(`^#(\d{3,7}[A-Za-z]?)$`)
	reBrandCat  = regexp.MustCompile(`(?i)^(takara|cst|cell\s+signaling|abcam|sigma|sigma-aldrich|merck|thermo|thermofisher|invitrogen|gibco|fisher|mce|medchemexpress|beyotime|碧云天|solarbio|索莱宝|vazyme|诺唯赞|neb|aladdin|阿拉丁|macklin|麦克林|sangon|生工|addgene|atcc|santa\s+cruz|proteintech|selleck|yeasen|翌圣|servicebio|赛维尔|tiangen|天根|transgen|全式金|abbkine|abclonal)\s+#?([A-Za-z0-9][A-Za-z0-9_-]{2,20})$`)
	pastedCues  = []string{
		"货号", "产品编号", "目录号", "规格", "包装", "储存", "保存", "存储",
		"有效期", "保质期", "分子量", "分子式", "避光",
		"catalog", "cat#", "cat. no", "cat no", "storage", "store at",
		"pack size", "size:", "molecular weight", "shelf life", "rrid:", "cas:", "cas no",
	}
)

// ClassifyReagentInput classifies raw user text locally in 0ms without any network I/O.
func ClassifyReagentInput(raw string) InputClassification {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return InputClassification{Kind: InputKindPlainName, Lookupable: false}
	}

	// 1. Pasted multi-line or spec-rich web text -> local KB extraction only (no network).
	if isLikelyPastedText(trimmed) {
		cls := InputClassification{Kind: InputKindPastedText, Lookupable: false}
		if m := reCASCandidate.FindStringSubmatch(trimmed); m != nil && isValidCAS(m[1]) {
			cls.CAS = m[1]
		}
		if m := reRRIDCandidate.FindStringSubmatch(trimmed); m != nil {
			cls.RRID = normalizeRRID(m[1])
		}
		if v := detectVendorInText(trimmed); v != "" {
			cls.Vendor = v
		}
		return cls
	}

	// 2. Product URL -> parse vendor & catalogNo locally.
	if (strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://")) &&
		!strings.ContainsAny(trimmed, " \t\r\n") {
		cls := parseProductURL(trimmed)
		cls.Kind = InputKindURL
		cls.ProductURL = trimmed
		cls.Lookupable = true
		return cls
	}

	// 3. RRID (including CVCL_xxxx cell line accessions).
	if m := rePureRRID.FindStringSubmatch(trimmed); m != nil {
		return InputClassification{
			Kind:       InputKindRRID,
			RRID:       normalizeRRID(m[1]),
			Lookupable: true,
		}
	}
	if m := rePureCVCL.FindStringSubmatch(trimmed); m != nil {
		return InputClassification{
			Kind:       InputKindRRID,
			RRID:       strings.ToUpper(m[1]),
			Lookupable: true,
		}
	}

	// 4. CAS number (strict official check digit).
	if m := rePureCAS.FindStringSubmatch(trimmed); m != nil && isValidCAS(m[1]) {
		return InputClassification{
			Kind:       InputKindCAS,
			CAS:        m[1],
			Lookupable: true,
		}
	}

	// 4b. Addgene plasmid shorthand ("Addgene #48138", "Addgene 48138").
	if id, ok := detectAddgeneID(trimmed); ok {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			Vendor:     "Addgene",
			CatalogNo:  id,
			Lookupable: true,
		}
	}

	// 4c. Known biomedical cell line names (HEK293T, HeLa, A549, RAW 264.7, etc.).
	if _, ok := detectCellLineQuery(trimmed); ok {
		return InputClassification{
			Kind:       InputKindPlainName,
			Lookupable: true,
		}
	}

	// 5. Catalog number: Brand + Cat#.
	if m := reBrandCat.FindStringSubmatch(trimmed); m != nil {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			Vendor:     canonicalVendor(m[1]),
			CatalogNo:  strings.TrimSpace(m[2]),
			Lookupable: true,
		}
	}

	// 5b. Characteristic vendor catalog prefixes.
	if m := reCatAbcam.FindStringSubmatch(trimmed); m != nil && strings.EqualFold(trimmed, m[1]) {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			Vendor:     "Abcam",
			CatalogNo:  strings.ToLower(m[1]),
			Lookupable: true,
		}
	}
	if m := reCatSC.FindStringSubmatch(trimmed); m != nil && strings.EqualFold(trimmed, m[1]) {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			Vendor:     "Santa Cruz",
			CatalogNo:  m[1],
			Lookupable: true,
		}
	}
	if m := reCatMCE.FindStringSubmatch(trimmed); m != nil && strings.EqualFold(trimmed, m[1]) {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			Vendor:     "MedChemExpress",
			CatalogNo:  strings.ToUpper(m[1]),
			Lookupable: true,
		}
	}
	if m := reCatHash.FindStringSubmatch(trimmed); m != nil {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			CatalogNo:  m[1],
			Lookupable: true,
		}
	}
	if !strings.ContainsAny(trimmed, " \t") && reCatSKU.MatchString(trimmed) && hasDigit(trimmed) && hasASCIILetter(trimmed) {
		return InputClassification{
			Kind:       InputKindCatalogNo,
			CatalogNo:  trimmed,
			Lookupable: true,
		}
	}

	// 6. Plain reagent name (local / self-prepared; do not prompt external lookup).
	return InputClassification{Kind: InputKindPlainName, Lookupable: false}
}

func isLikelyPastedText(s string) bool {
	lower := strings.ToLower(s)
	if strings.ContainsAny(s, "\r\n") {
		nonEmpty := 0
		for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(ln) != "" {
				nonEmpty++
			}
		}
		if nonEmpty >= 2 && len([]rune(s)) >= 10 {
			return true
		}
		if cueCount(lower, pastedCues) >= 1 && len([]rune(s)) >= 8 {
			return true
		}
		return false
	}
	// Single long pasted row containing >= 2 spec labels.
	return len([]rune(s)) >= 40 && cueCount(lower, pastedCues) >= 2
}

func cueCount(lower string, cues []string) int {
	n := 0
	for _, c := range cues {
		if strings.Contains(lower, c) {
			n++
		}
	}
	return n
}

var reCanonicalRRID = regexp.MustCompile(`(?i)^(AB|CVCL|SCR|ADDGENE|IMSR|BDSC|ZFIN|RGD|MGI|WB|WB-STRAIN|EXBIO|MMRRC|NXR|DGGR|FLYBASE|NCBITAXON|SAMN)[:_]([A-Za-z0-9-]+)$`)

func isRealRRID(raw string) bool {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, " ", "")
	if strings.HasPrefix(strings.ToUpper(s), "RRID:") {
		s = s[5:]
	}
	return reCanonicalRRID.MatchString(s)
}

func normalizeRRID(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, " ", "")
	if strings.HasPrefix(strings.ToUpper(s), "RRID:") {
		s = s[5:]
	}
	if m := reCanonicalRRID.FindStringSubmatch(s); m != nil {
		return "RRID:" + strings.ToUpper(m[1]) + "_" + m[2]
	}
	return "RRID:" + s
}

func hasDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') {
			return true
		}
	}
	return false
}

// Local vendor URL parsers covering all 15 standard life-science vendors.
var (
	reURLCST      = regexp.MustCompile(`(?i)/products?/[^/]+/[^/]+/(\d{3,6}[A-Za-z]?)`)
	reURLCSTAlt   = regexp.MustCompile(`(?i)/(\d{3,6}[A-Za-z]?)(?:$|[/?#])`)
	reURLTakara   = regexp.MustCompile(`(?i)(?:/product/|/goods/|/detail/|/)([A-Za-z]{1,4}\d{3,6}[A-Za-z0-9]*)`)
	reURLNEB      = regexp.MustCompile(`(?i)/products/([a-z]\d{4}[a-z]?)`)
	reURLAbcam    = regexp.MustCompile(`(?i)[-/](ab\d{3,7})(?:[/?#.-]|$)`)
	reURLSigma    = regexp.MustCompile(`(?i)/product/[^/]+/([A-Za-z0-9][A-Za-z0-9-]+)`)
	reURLThermo   = regexp.MustCompile(`(?i)(?:/order/catalog/product/|/product/)([A-Za-z0-9-]+)`)
	reURLFisher   = regexp.MustCompile(`(?i)/shop/products/[^/]+/([A-Za-z0-9-]+)`)
	reURLBeyotime = regexp.MustCompile(`(?i)/product/([A-Za-z0-9-]+?)(?:\.html?|\.aspx)?(?:$|[/?#])`)
	reURLSolarbio = regexp.MustCompile(`(?i)(?:/goods-|/product/)([A-Za-z0-9-]+)`)
	reURLVazyme   = regexp.MustCompile(`(?i)(?:/product/|/detail/)([A-Za-z0-9-]+?)(?:\.html?)?(?:$|[/?#])`)
	reURLAladdin  = regexp.MustCompile(`(?i)/([A-Za-z]\d{6,8})(?:\.html?)?(?:$|[/?#])`)
	reURLMacklin  = regexp.MustCompile(`(?i)/products/([A-Za-z]\d{6,8})(?:\.html?)?(?:$|[/?#])`)
	reURLSangon   = regexp.MustCompile(`(?i)/productDetail\?[^#]*productInfo\.code=([A-Za-z0-9-]+)|/([A-Z]\d{6})(?:\.html?)?(?:$|[/?#])`)
	reURLAddgene  = regexp.MustCompile(`(?i)/(\d{3,7})/?(?:$|[?#])`)
	reURLATCC     = regexp.MustCompile(`(?i)/products/([A-Za-z0-9-]+)`)
)

func hostMatches(host string, domains ...string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(h, ':'); i >= 0 {
		h = h[:i]
	}
	for _, d := range domains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func parseProductURL(rawURL string) InputClassification {
	cls := InputClassification{ProductURL: rawURL}
	u, err := url.Parse(rawURL)
	if err != nil {
		return cls
	}
	host := strings.ToLower(u.Hostname())
	path := u.Path
	pathAndQuery := path
	if u.RawQuery != "" {
		pathAndQuery = path + "?" + u.RawQuery
	}

	switch {
	case hostMatches(host, "cellsignal.com", "cellsignal.cn", "cst-c.com.cn"):
		cls.Vendor = "Cell Signaling Technology"
		if m := reURLCST.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		} else if m := reURLCSTAlt.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "takarabio.com", "takarabiomed.com.cn", "clontech.com"):
		cls.Vendor = "Takara"
		if code := u.Query().Get("code"); code != "" {
			cls.CatalogNo = strings.ToUpper(code)
		} else if m := reURLTakara.FindStringSubmatch(path); m != nil && hasDigit(m[1]) {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "neb.com", "neb-china.com", "neb.uk.com"):
		cls.Vendor = "NEB"
		if m := reURLNEB.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "abcam.com", "abcam.cn"):
		cls.Vendor = "Abcam"
		if m := reURLAbcam.FindStringSubmatch(path); m != nil && m[1] != "" {
			cls.CatalogNo = strings.ToLower(m[1])
		}
	case hostMatches(host, "sigmaaldrich.com", "merckmillipore.com", "merckgroup.com"):
		cls.Vendor = "Sigma-Aldrich"
		if m := reURLSigma.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "thermofisher.com", "invitrogen.com", "gibco.com"):
		cls.Vendor = "Thermo Fisher"
		if m := reURLThermo.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "fishersci.com"):
		cls.Vendor = "Thermo Fisher"
		if m := reURLFisher.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "medchemexpress.com", "medchemexpress.cn"):
		cls.Vendor = "MedChemExpress"
		if m := reCatMCE.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "beyotime.com"):
		cls.Vendor = "Beyotime"
		if m := reURLBeyotime.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "solarbio.com", "solarbio.net"):
		cls.Vendor = "Solarbio"
		if m := reURLSolarbio.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "vazyme.com", "vazymebiotech.com"):
		cls.Vendor = "Vazyme"
		if m := reURLVazyme.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "aladdin-e.com", "aladdinsci.com"):
		cls.Vendor = "Aladdin"
		if m := reURLAladdin.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "macklin.cn", "macklin.com"):
		cls.Vendor = "Macklin"
		if m := reURLMacklin.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "sangon.com"):
		cls.Vendor = "Sangon"
		if m := reURLSangon.FindStringSubmatch(pathAndQuery); m != nil {
			if m[1] != "" {
				cls.CatalogNo = strings.ToUpper(m[1])
			} else if m[2] != "" {
				cls.CatalogNo = strings.ToUpper(m[2])
			}
		}
	case hostMatches(host, "addgene.org"):
		cls.Vendor = "Addgene"
		if m := reURLAddgene.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = m[1]
		}
	case hostMatches(host, "atcc.org"):
		cls.Vendor = "ATCC"
		if m := reURLATCC.FindStringSubmatch(path); m != nil {
			cls.CatalogNo = strings.ToUpper(m[1])
		}
	case hostMatches(host, "servicebio.cn", "servicebio.com"):
		cls.Vendor = "Servicebio"
	case hostMatches(host, "biolegend.com"):
		cls.Vendor = "BioLegend"
	}
	return cls
}

// --- Persistent cache & per-host polite rate limiter --------------------------

type reagentCacheEntry struct {
	Profile   ReagentProfile `json:"profile"`
	ExpiresAt time.Time      `json:"expiresAt"`
}

type inflightLookup struct {
	done    chan struct{}
	profile ReagentProfile
	err     error
}

// hostRateLimiter enforces a minimum interval between consecutive requests to the same host.
type hostRateLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

var defaultHostLimiter = &hostRateLimiter{last: map[string]time.Time{}}

func (l *hostRateLimiter) wait(ctx context.Context, host string, minInterval time.Duration) error {
	if minInterval <= 0 || host == "" {
		return nil
	}
	h := strings.ToLower(host)
	for {
		l.mu.Lock()
		if l.last == nil {
			l.last = map[string]time.Time{}
		}
		prev, ok := l.last[h]
		now := time.Now()
		if !ok || now.Sub(prev) >= minInterval {
			l.last[h] = now
			l.mu.Unlock()
			return nil
		}
		waitDur := minInterval - now.Sub(prev)
		l.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// --- ReagentLookupService -----------------------------------------------------

// ReagentLookupService provides unified, polite, cache-backed reagent lookup
// across local rules, open scientific APIs (PubChem, SciCrunch RRID), and
// friendly vendor HTML pages (JSON-LD + OpenGraph + KB extractor).
type ReagentLookupService struct {
	router          *Router
	cachePath       string
	cacheTTL        time.Duration
	minHostInterval time.Duration
	limiter         *hostRateLimiter

	mu           sync.Mutex
	mode         ExternalLookupMode
	cache        map[string]reagentCacheEntry
	cacheLoaded  bool
	cacheModTime time.Time
	cacheSize    int64
	inflight     map[string]*inflightLookup
}

// NewReagentLookupService creates a ReagentLookupService from cfg.
func NewReagentLookupService(cfg ReagentLookupConfig) *ReagentLookupService {
	mode := cfg.Mode
	if mode != LookupModeOffline {
		mode = LookupModeManual
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = defaultReagentCacheTTL
	}
	interval := cfg.MinHostInterval
	if interval <= 0 {
		interval = defaultMinHostInterval
	}
	router := cfg.Router
	if router == nil {
		router = NewRouter(RouterConfig{})
	}
	cachePath := strings.TrimSpace(cfg.CachePath)
	if cachePath == "" && router.Config.VaultRoot != "" {
		cachePath = filepath.Join(router.Config.VaultRoot, ".asterlab", "cache", "reagent_lookup.json")
	}
	return &ReagentLookupService{
		router:          router,
		cachePath:       cachePath,
		cacheTTL:        ttl,
		minHostInterval: interval,
		limiter:         &hostRateLimiter{last: map[string]time.Time{}},
		mode:            mode,
		cache:           map[string]reagentCacheEntry{},
		inflight:        map[string]*inflightLookup{},
	}
}

// SetMode updates the external lookup mode (manual or offline).
func (s *ReagentLookupService) SetMode(mode ExternalLookupMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mode == LookupModeOffline {
		s.mode = LookupModeOffline
	} else {
		s.mode = LookupModeManual
	}
}

// Mode returns the current external lookup mode.
func (s *ReagentLookupService) Mode() ExternalLookupMode {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *ReagentLookupService) cacheKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		if u, err := url.Parse(trimmed); err == nil {
			q := u.Query()
			for k := range q {
				kl := strings.ToLower(k)
				if strings.HasPrefix(kl, "utm_") || kl == "fbclid" || kl == "gclid" {
					q.Del(k)
				}
			}
			u.Fragment = ""
			u.RawQuery = q.Encode()
			u.Host = strings.ToLower(u.Host)
			return "url:" + u.String()
		}
	}
	sum := sha256.Sum256([]byte(strings.ToLower(trimmed)))
	return "q:" + hex.EncodeToString(sum[:16])
}

func (s *ReagentLookupService) ensureCacheLoadedLocked() {
	if s.cachePath == "" {
		s.cacheLoaded = true
		return
	}
	info, err := os.Stat(s.cachePath)
	if err != nil {
		s.cacheLoaded = true
		return
	}
	if s.cacheLoaded && info.ModTime().Equal(s.cacheModTime) && info.Size() == s.cacheSize {
		return
	}
	s.cacheLoaded = true
	data, err := os.ReadFile(s.cachePath)
	if err != nil {
		return
	}
	var disk map[string]reagentCacheEntry
	if err := json.Unmarshal(data, &disk); err == nil && disk != nil {
		now := time.Now()
		for k, v := range disk {
			if !now.Before(v.ExpiresAt) {
				continue
			}
			if cur, exists := s.cache[k]; !exists || v.ExpiresAt.After(cur.ExpiresAt) {
				s.cache[k] = v
			}
		}
		s.cacheModTime = info.ModTime()
		s.cacheSize = info.Size()
	}
}

func (s *ReagentLookupService) getCache(key string) (ReagentProfile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureCacheLoadedLocked()
	ent, ok := s.cache[key]
	if !ok {
		return ReagentProfile{}, false
	}
	if time.Now().After(ent.ExpiresAt) {
		delete(s.cache, key)
		return ReagentProfile{}, false
	}
	p := cloneProfile(ent.Profile)
	p.FromCache = true
	return p, true
}

func (s *ReagentLookupService) setCache(key string, p ReagentProfile) {
	if s.cacheTTL <= 0 || p.NeedsTextPaste {
		return
	}
	if p.Name == "" && p.CatalogNo == "" && p.CAS == "" && p.RRID == "" {
		return
	}
	stored := cloneProfile(p)
	stored.FromCache = false
	s.mu.Lock()
	s.ensureCacheLoadedLocked()
	s.cache[key] = reagentCacheEntry{
		Profile:   stored,
		ExpiresAt: time.Now().Add(s.cacheTTL),
	}
	cachePath := s.cachePath
	snapshot := make(map[string]reagentCacheEntry, len(s.cache))
	now := time.Now()
	for k, v := range s.cache {
		if now.Before(v.ExpiresAt) {
			snapshot[k] = v
		}
	}
	s.mu.Unlock()

	if cachePath == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
	if data, err := json.MarshalIndent(snapshot, "", "  "); err == nil {
		tmp := fmt.Sprintf("%s.%d.tmp", cachePath, time.Now().UnixNano())
		if err := os.WriteFile(tmp, data, 0o644); err == nil {
			if err := os.Rename(tmp, cachePath); err == nil {
				if info, serr := os.Stat(cachePath); serr == nil {
					s.mu.Lock()
					s.cacheModTime = info.ModTime()
					s.cacheSize = info.Size()
					s.mu.Unlock()
				}
			} else {
				_ = os.Remove(tmp)
			}
		}
	}
}

func cloneProfile(p ReagentProfile) ReagentProfile {
	c := p
	if p.Sources != nil {
		c.Sources = make(map[string]FieldProvenance, len(p.Sources))
		for k, v := range p.Sources {
			c.Sources[k] = v
		}
	}
	return c
}

// Lookup resolves rawQuery through the deterministic waterfall:
// Step 0: local pasted text / cache / offline guard / URL rule parser
// Step 1: open scientific APIs first (PubChem for CAS/small molecules, SciCrunch RRID for RRID/antibodies)
// Step 2: polite HTML fetch (hard bot-wall skip, SSRF check, >=2s per-host limit) -> JSON-LD + OG -> KB extractor
func (s *ReagentLookupService) Lookup(ctx context.Context, rawQuery string) (ReagentProfile, error) {
	trimmed := strings.TrimSpace(rawQuery)
	if trimmed == "" {
		return ReagentProfile{}, errors.New("empty reagent query")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	cls := ClassifyReagentInput(trimmed)

	// Step 0A: Pasted text is ALWAYS pure-local KB extraction (0 network calls).
	if cls.Kind == InputKindPastedText {
		return ExtractReagentFromPastedText(trimmed, ""), nil
	}

	// Step 0B: 30-day persistent JSON cache (0ms local).
	key := s.cacheKey(trimmed)
	if cached, ok := s.getCache(key); ok {
		return cached, nil
	}

	// Step 0C: Strict offline mode guard (0 outbound HTTP calls).
	if s.Mode() == LookupModeOffline {
		return offlineFallbackProfile(cls), nil
	}

	// In-flight singleflight dedupe.
	s.mu.Lock()
	if call, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ReagentProfile{}, ctx.Err()
		case <-call.done:
			return cloneProfile(call.profile), call.err
		}
	}
	call := &inflightLookup{done: make(chan struct{})}
	s.inflight[key] = call
	s.mu.Unlock()

	profile, err := s.executeLookup(ctx, trimmed, cls)
	if err == nil && !profile.NeedsTextPaste {
		s.setCache(key, profile)
	}

	s.mu.Lock()
	call.profile = cloneProfile(profile)
	call.err = err
	close(call.done)
	delete(s.inflight, key)
	s.mu.Unlock()

	return profile, err
}

func offlineFallbackProfile(cls InputClassification) ReagentProfile {
	p := ReagentProfile{
		Sources: map[string]FieldProvenance{},
		Notice:  noticeOfflineMode,
	}
	seedFromClassification(&p, cls)
	if len(p.Sources) == 0 {
		p.Sources = nil
	} else {
		p.SourceLabel = "本地规则解析"
	}
	return p
}

func seedFromClassification(p *ReagentProfile, cls InputClassification) {
	if cls.Vendor != "" {
		p.Vendor = cls.Vendor
		setField(p, "vendor", ProvURLRule, true)
	}
	if cls.CatalogNo != "" {
		p.CatalogNo = cls.CatalogNo
		setField(p, "catalogNo", ProvURLRule, true)
	}
	if cls.CAS != "" {
		p.CAS = cls.CAS
		setField(p, "cas", ProvURLRule, true)
	}
	if cls.RRID != "" {
		p.RRID = cls.RRID
		setField(p, "rrid", ProvURLRule, true)
	}
	if cls.ProductURL != "" {
		p.ProductURL = cls.ProductURL
		setField(p, "productUrl", ProvURLRule, true)
	}
}

func (s *ReagentLookupService) executeLookup(ctx context.Context, rawQuery string, cls InputClassification) (ReagentProfile, error) {
	p := ReagentProfile{Sources: map[string]FieldProvenance{}}
	seedFromClassification(&p, cls)

	switch cls.Kind {
	case InputKindCAS:
		if err := s.fetchPubChem(ctx, cls.CAS, &p); err != nil {
			if len(p.Sources) == 0 {
				return p, err
			}
		} else {
			p.AdapterName = "PubChem API"
			p.AdapterTier = AdapterTierAPI
		}
		p.SourceLabel = buildSourceLabel(p.Sources)
		return p, nil

	case InputKindRRID:
		bare := strings.TrimPrefix(strings.ToUpper(cls.RRID), "RRID:")
		if strings.HasPrefix(bare, "CVCL_") {
			if err := s.fetchCellosaurus(ctx, bare, &p); err != nil {
				if len(p.Sources) == 0 {
					return p, err
				}
			}
			return p, nil
		}
		if err := s.fetchRRID(ctx, cls.RRID, &p); err != nil {
			if len(p.Sources) == 0 {
				return p, err
			}
		} else {
			p.AdapterName = "SciCrunch RRID"
			p.AdapterTier = AdapterTierAPI
		}
		p.SourceLabel = buildSourceLabel(p.Sources)
		return p, nil

	case InputKindURL:
		u, err := url.Parse(cls.ProductURL)
		if err != nil {
			return p, fmt.Errorf("invalid product URL %q: %w", cls.ProductURL, err)
		}
		// Tier 2: Addgene plasmid direct adapter.
		if hostMatches(u.Hostname(), "addgene.org") {
			if id, ok := detectAddgeneID(cls.ProductURL); ok {
				if err := s.fetchAddgene(ctx, id, &p); err != nil {
					if errors.Is(err, errSSRFBlocked) {
						return ReagentProfile{}, err
					}
					p.NeedsTextPaste = true
					p.Notice = noticeBotWallPasteSuggest
					p.AdapterName = "Addgene 直连"
					p.AdapterTier = AdapterTierDirect
				}
				return p, nil
			}
		}
		// Tier 3: explicit SPA/WAF registry (0ms skip of doomed HTTP GET + sanctioned cross-source pivot).
		if spec, ok := lookupVendorSpecByHost(u.Hostname()); ok && spec.SkipHTTP {
			s.executeTierPasteLookup(ctx, spec, cls, &p)
			p.SourceLabel = buildSourceLabel(p.Sources)
			return p, nil
		}
		if err := s.fetchFriendlyHTML(ctx, cls.ProductURL, &p); err != nil {
			if errors.Is(err, errSSRFBlocked) {
				return ReagentProfile{}, err
			}
			p.NeedsTextPaste = true
			p.Notice = noticeBotWallPasteSuggest
		}
		if isCSTHost(u.Hostname()) && p.AdapterName == "" {
			p.AdapterName = "CST 专精适配"
			p.AdapterTier = AdapterTierDirect
		}
		if p.SourceLabel == "" {
			p.SourceLabel = buildSourceLabel(p.Sources)
		}
		return p, nil

	case InputKindCatalogNo:
		// Tier 2: Addgene plasmid shorthand ("Addgene #48138", "Addgene 48138").
		if cls.Vendor == "Addgene" && reAddgeneNum.MatchString(cls.CatalogNo) {
			if err := s.fetchAddgene(ctx, cls.CatalogNo, &p); err != nil {
				if errors.Is(err, errSSRFBlocked) {
					return ReagentProfile{}, err
				}
				p.NeedsTextPaste = true
				p.Notice = noticeBotWallPasteSuggest
				p.AdapterName = "Addgene 直连"
				p.AdapterTier = AdapterTierDirect
			}
			return p, nil
		}
		// Tier 2: CST bare catalog numbers ("CST 4060", "CST #4060") redirect 301 on cellsignal.com/products/<num>.
		if cls.Vendor == "Cell Signaling Technology" {
			if numID, ok := stripCSTSizeSuffix(cls.CatalogNo); ok {
				if err := s.fetchCSTByCatalog(ctx, numID, &p); err != nil {
					if errors.Is(err, errSSRFBlocked) {
						return ReagentProfile{}, err
					}
					p.NeedsTextPaste = true
					p.Notice = noticeBotWallPasteSuggest
				}
				if p.SourceLabel == "" {
					p.SourceLabel = buildSourceLabel(p.Sources)
				}
				return p, nil
			}
		}
		// Step 1: ONLY query SciCrunch with a genuine RRID (never bare catalog numbers like "4060"/"ab8245"/"sc-47778").
		if isRealRRID(cls.RRID) {
			if err := s.fetchRRID(ctx, cls.RRID, &p); err == nil && (p.Name != "" || p.RRID != "") {
				p.AdapterName = "SciCrunch RRID"
				p.AdapterTier = AdapterTierAPI
			}
		}
		if p.Name == "" && p.RRID == "" {
			// Fall back to PubChem only for small-molecule-looking vendor/CAS queries.
			if cls.Vendor == "MedChemExpress" || cls.Vendor == "Aladdin" || cls.Vendor == "Macklin" || cls.Vendor == "Sigma-Aldrich" {
				if err := s.fetchPubChem(ctx, rawQuery, &p); err == nil {
					p.AdapterName = "PubChem API"
					p.AdapterTier = AdapterTierAPI
				}
			}
		}
		// Tier 3 bare catalog fallback: attach official product/search URL + calm paste guidance.
		if p.Name == "" && p.RRID == "" && p.MolecularFormula == "" {
			if offURL, shortName, ok := vendorCatalogURL(cls.Vendor, cls.CatalogNo); ok {
				if p.ProductURL == "" {
					// Intentionally do NOT set p.Sources["productUrl"] = ProvURLRule so
					// buildSourceLabel keeps reporting "货号规则解析" for bare catalog inputs.
					p.ProductURL = offURL
				}
				p.AdapterName = shortName + " · 货号+粘贴"
				p.AdapterTier = AdapterTierPaste
				p.NeedsTextPaste = true
				p.Notice = fmt.Sprintf("已生成 %s 官方链接，点击打开网页后 Ctrl+A 复制粘贴到输入框即可离线解析规格与保存条件", shortName)
			}
		}
		p.SourceLabel = buildSourceLabel(p.Sources)
		return p, nil

	default:
		// Tier 1: Auto-detect cell lines (HEK293T, HeLa, A549, RAW 264.7, CVCL_xxxx).
		if cellQ, ok := detectCellLineQuery(rawQuery); ok {
			if err := s.fetchCellosaurus(ctx, cellQ, &p); err == nil {
				return p, nil
			}
		}
		// Tier 2: Auto-detect Addgene plasmid shorthand.
		if id, ok := detectAddgeneID(rawQuery); ok {
			if err := s.fetchAddgene(ctx, id, &p); err == nil {
				return p, nil
			}
		}
		// Plain name: caller explicitly asked to look it up (Enter / click). Try PubChem first.
		if err := s.fetchPubChem(ctx, rawQuery, &p); err != nil {
			return p, err
		}
		p.AdapterName = "PubChem API"
		p.AdapterTier = AdapterTierAPI
		p.SourceLabel = buildSourceLabel(p.Sources)
		return p, nil
	}
}

func isAntibodyOrCellVendor(vendor, catalogNo string) bool {
	switch vendor {
	case "Cell Signaling Technology", "Abcam", "Santa Cruz", "Proteintech", "ABclonal", "ATCC", "Addgene", "Abbkine":
		return true
	}
	catL := strings.ToLower(catalogNo)
	return strings.HasPrefix(catL, "ab") || strings.HasPrefix(catL, "sc-")
}

// --- Step 1: Open API adapters ------------------------------------------------

func (s *ReagentLookupService) fetchPubChem(ctx context.Context, query string, p *ReagentProfile) error {
	rec, err := s.router.Read(ctx, "pubchem://"+query)
	if err != nil {
		return err
	}
	if rec.Metadata.Extra != nil {
		if formula, ok := rec.Metadata.Extra["formula"].(string); ok && strings.TrimSpace(formula) != "" {
			p.MolecularFormula = strings.TrimSpace(formula)
			setField(p, "molecularFormula", ProvAPI, true)
		}
		if mw := rec.Metadata.Extra["molecular_weight"]; mw != nil {
			mwStr := strings.TrimSpace(fmt.Sprint(mw))
			if mwStr != "" && mwStr != "<nil>" {
				if !strings.Contains(strings.ToLower(mwStr), "g/mol") && !strings.Contains(strings.ToLower(mwStr), "da") {
					mwStr += " g/mol"
				}
				p.MolecularWeight = mwStr
				setField(p, "mw", ProvAPI, true)
			}
		}
		if cid, ok := rec.Metadata.Extra["cid"]; ok {
			if cidStr := fmt.Sprint(cid); cidStr != "" && cidStr != "0" && cidStr != "<nil>" {
				if p.ProductURL == "" {
					p.ProductURL = "https://pubchem.ncbi.nlm.nih.gov/compound/" + cidStr
					setField(p, "productUrl", ProvAPI, true)
				}
			}
		}
	}
	if p.CAS != "" {
		setField(p, "cas", ProvAPI, true)
	}
	if p.Name == "" {
		var bestName string
		if rec.Metadata.Extra != nil {
			if tt, ok := rec.Metadata.Extra["title"].(string); ok && strings.TrimSpace(tt) != "" && !isValidCAS(strings.TrimSpace(tt)) {
				bestName = strings.TrimSpace(tt)
			} else if iu, ok := rec.Metadata.Extra["iupac_name"].(string); ok && strings.TrimSpace(iu) != "" && !isValidCAS(strings.TrimSpace(iu)) {
				bestName = strings.TrimSpace(iu)
			}
		}
		if bestName == "" && rec.Title != "" {
			title := rec.Title
			if p.MolecularFormula != "" {
				title = strings.TrimSpace(strings.TrimSuffix(title, "("+p.MolecularFormula+")"))
			}
			bestName = strings.TrimSpace(title)
		}
		if bestName != "" {
			p.Name = bestName
			setField(p, "name", ProvAPI, true)
		}
	}
	return nil
}

func (s *ReagentLookupService) fetchRRID(ctx context.Context, query string, p *ReagentProfile) error {
	// Strip RRID: prefix before constructing rrid:// URI so url.Parse doesn't
	// misinterpret ":AB_..." as a host port number.
	id := strings.TrimSpace(query)
	if strings.HasPrefix(strings.ToUpper(id), "RRID:") {
		id = id[5:]
	}
	rec, err := s.router.Read(ctx, "rrid://"+id)
	if err != nil {
		return err
	}
	if rec.Title != "" && !strings.HasPrefix(strings.ToUpper(rec.Title), "RRID:") {
		p.Name = rec.Title
		setField(p, "name", ProvAPI, true)
	}
	if rrid, ok := rec.Metadata.Extra["rrid"].(string); ok && rrid != "" {
		p.RRID = normalizeRRID(rrid)
		setField(p, "rrid", ProvAPI, true)
	}
	// Extract richer vendor/catalog/host/clonality fields from SciCrunch JSON body.
	rawText := rec.FullText
	if rawText == "" {
		rawText = rec.Content
	}
	if rawText != "" {
		var payload map[string]any
		if json.Unmarshal([]byte(rawText), &payload) == nil {
			applySciCrunchPayload(payload, p)
		}
	}
	return nil
}

func applySciCrunchPayload(payload map[string]any, p *ReagentProfile) {
	hits, ok := payload["hits"].(map[string]any)
	if !ok {
		return
	}
	arr, ok := hits["hits"].([]any)
	if !ok || len(arr) == 0 {
		return
	}
	h0, ok := arr[0].(map[string]any)
	if !ok {
		return
	}
	src, ok := h0["_source"].(map[string]any)
	if !ok {
		return
	}
	if item, ok := src["item"].(map[string]any); ok {
		if nm := stringField(item["name"]); nm != "" {
			p.Name = nm
			setField(p, "name", ProvAPI, true)
		}
		if curie := stringField(item["curie"]); curie != "" {
			p.RRID = normalizeRRID(curie)
			setField(p, "rrid", ProvAPI, true)
		}
		if cat := stringField(item["catalogNumber"]); cat != "" && shouldOverwrite(p.Sources["catalogNo"], p.CatalogNo != "", ProvAPI) {
			p.CatalogNo = cat
			setField(p, "catalogNo", ProvAPI, true)
		}
		if v := extractSchemaEntityName(item["vendor"]); v != "" && shouldOverwrite(p.Sources["vendor"], p.Vendor != "", ProvAPI) {
			p.Vendor = canonicalVendor(v)
			setField(p, "vendor", ProvAPI, true)
		}
		if u := stringField(item["url"]); u != "" && strings.HasPrefix(strings.ToLower(u), "http") && p.ProductURL == "" {
			p.ProductURL = u
			setField(p, "productUrl", ProvAPI, true)
		}
		if notes := stringField(item["description"]); notes != "" && p.Notes == "" {
			p.Notes = truncateRunes(collapseSpaces(notes), 240)
		}
	}
	if ab, ok := src["antibodies"].(map[string]any); ok {
		var meta []string
		if host := stringField(ab["host_organism"]); host != "" {
			meta = append(meta, "Host: "+host)
		}
		if clonality := stringField(ab["clonality"]); clonality != "" {
			meta = append(meta, clonality)
		}
		if target := stringField(ab["target_gene"]); target != "" {
			meta = append(meta, "Target: "+target)
		}
		if len(meta) > 0 && p.Notes == "" {
			p.Notes = strings.Join(meta, "; ")
		}
		if p.Vendor == "" {
			if v := stringField(ab["vendor"]); v != "" {
				p.Vendor = canonicalVendor(v)
				setField(p, "vendor", ProvAPI, true)
			}
		}
		if p.CatalogNo == "" {
			if cat := stringField(ab["catalog_number"]); cat != "" {
				p.CatalogNo = cat
				setField(p, "catalogNo", ProvAPI, true)
			}
		}
	}
}

// --- Step 2: Polite HTML fetch ------------------------------------------------

var errSSRFBlocked = errors.New("ssrf blocked")

func (s *ReagentLookupService) fetchFriendlyHTML(ctx context.Context, rawURL string, p *ReagentProfile) error {
	if !s.router.Config.AllowPrivateIPs && s.router.Config.HTTPClient == nil {
		if err := checkSSRFURL(ctx, rawURL); err != nil {
			return fmt.Errorf("%w: %v", errSSRFBlocked, err)
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if err := s.limiter.wait(ctx, u.Hostname(), s.minHostInterval); err != nil {
		return err
	}
	body, _, status, err := s.router.getBytes(ctx, rawURL, "text/html,application/xhtml+xml,*/*")
	if err != nil {
		return err
	}
	// Never retry or attempt to bypass anti-bot / rate-limit responses.
	if status == 403 || status == 429 || status == 503 || isChallengeHTML(body) {
		p.NeedsTextPaste = true
		p.Notice = noticeBotWallPasteSuggest
		return nil
	}
	if status != 200 {
		return fmt.Errorf("http %d fetching %s", status, rawURL)
	}
	var extracted ReagentProfile
	if isCSTHost(u.Hostname()) {
		extracted = extractCSTProfile(body, rawURL)
	} else {
		extracted = ExtractReagentFromHTML(body, rawURL)
	}
	mergeProfiles(p, extracted)
	return nil
}

func isChallengeHTML(body []byte) bool {
	if len(body) == 0 || len(body) > 64*1024 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "cf-challenge") ||
		strings.Contains(lower, "attention required! | cloudflare") ||
		strings.Contains(lower, "just a moment...") ||
		strings.Contains(lower, "verify you are human") ||
		(strings.Contains(lower, "captcha") && strings.Contains(lower, "access denied"))
}

func mergeProfiles(dst *ReagentProfile, src ReagentProfile) {
	if dst.Sources == nil {
		dst.Sources = map[string]FieldProvenance{}
	}
	mergeStr := func(key string, dstField *string, srcVal string) {
		if srcVal == "" {
			return
		}
		prov := src.Sources[key]
		if shouldOverwrite(dst.Sources[key], *dstField != "", prov) {
			*dstField = srcVal
			dst.Sources[key] = prov
		}
	}
	mergeStr("name", &dst.Name, src.Name)
	mergeStr("vendor", &dst.Vendor, src.Vendor)
	mergeStr("catalogNo", &dst.CatalogNo, src.CatalogNo)
	mergeStr("cas", &dst.CAS, src.CAS)
	mergeStr("rrid", &dst.RRID, src.RRID)
	mergeStr("molecularFormula", &dst.MolecularFormula, src.MolecularFormula)
	mergeStr("mw", &dst.MolecularWeight, src.MolecularWeight)
	mergeStr("storageTemp", &dst.StorageTemp, src.StorageTemp)
	mergeStr("productUrl", &dst.ProductURL, src.ProductURL)
	mergeStr("sdsUrl", &dst.SDSURL, src.SDSURL)

	if src.LightSensitive && shouldOverwrite(dst.Sources["lightSensitive"], dst.LightSensitive, src.Sources["lightSensitive"]) {
		dst.LightSensitive = true
		dst.Sources["lightSensitive"] = src.Sources["lightSensitive"]
	}
	if src.PackUnit != "" && src.PackQty > 0 && shouldOverwrite(dst.Sources["packQty"], dst.PackUnit != "", src.Sources["packQty"]) {
		dst.PackQty = src.PackQty
		dst.PackUnit = src.PackUnit
		dst.VolumeNote = src.VolumeNote
		dst.Sources["packQty"] = src.Sources["packQty"]
	}
	if src.ShelfLifeDays > 0 && shouldOverwrite(dst.Sources["shelfLifeDays"], dst.ShelfLifeDays > 0, src.Sources["shelfLifeDays"]) {
		dst.ShelfLifeDays = src.ShelfLifeDays
		dst.Sources["shelfLifeDays"] = src.Sources["shelfLifeDays"]
	}
	if src.OpenedShelfLifeDays > 0 && shouldOverwrite(dst.Sources["openedShelfLifeDays"], dst.OpenedShelfLifeDays > 0, src.Sources["openedShelfLifeDays"]) {
		dst.OpenedShelfLifeDays = src.OpenedShelfLifeDays
		dst.Sources["openedShelfLifeDays"] = src.Sources["openedShelfLifeDays"]
	}
	mergeStr("lotNo", &dst.LotNo, src.LotNo)
	mergeStr("expiresOn", &dst.ExpiresOn, src.ExpiresOn)
	if dst.Notes == "" && src.Notes != "" {
		dst.Notes = src.Notes
	}
	if dst.ItemType == "" && src.ItemType != "" {
		dst.ItemType = src.ItemType
	}
	if dst.SampleKind == "" && src.SampleKind != "" {
		dst.SampleKind = src.SampleKind
	}
	if dst.AdapterName == "" && src.AdapterName != "" {
		dst.AdapterName = src.AdapterName
	}
	if dst.AdapterTier == "" && src.AdapterTier != "" {
		dst.AdapterTier = src.AdapterTier
	}
	if dst.Notice == "" && src.Notice != "" {
		dst.Notice = src.Notice
	}
	if src.NeedsTextPaste {
		dst.NeedsTextPaste = true
	}
}

func buildSourceLabel(sources map[string]FieldProvenance) string {
	var hasAPI, hasJSONLD, hasKB, hasURL bool
	for _, v := range sources {
		switch v {
		case ProvAPI:
			hasAPI = true
		case ProvJSONLD:
			hasJSONLD = true
		case ProvKBModel:
			hasKB = true
		case ProvURLRule:
			hasURL = true
		}
	}
	var parts []string
	if hasAPI {
		parts = append(parts, "API")
	}
	if hasJSONLD {
		parts = append(parts, "JSON-LD")
	}
	if hasKB {
		parts = append(parts, "KB解析")
	}
	if len(parts) == 0 && hasURL {
		if sources["productUrl"] == ProvURLRule {
			return "URL规则解析"
		}
		return "货号规则解析"
	}
	return strings.Join(parts, " + ")
}

// --- Router integration for reagent:// ----------------------------------------

func (r *Router) readReagent(ctx context.Context, rest string, o ReadOptions) (*SourceRecord, error) {
	query := strings.TrimSpace(rest)
	if unesc, err := url.QueryUnescape(query); err == nil && unesc != "" {
		query = unesc
	}
	if strings.TrimSpace(o.Query) != "" {
		query = strings.TrimSpace(o.Query)
	}
	if query == "" {
		return nil, errors.New("reagent:// requires a query")
	}
	svc := r.ReagentLookup()
	if svc == nil {
		svc = NewReagentLookupService(ReagentLookupConfig{
			Router: r,
			Mode:   LookupModeManual,
		})
		svc.limiter = defaultHostLimiter
	}
	profile, err := svc.Lookup(ctx, query)
	if err != nil {
		return nil, err
	}
	rawJSON, _ := json.MarshalIndent(profile, "", "  ")
	title := profile.Name
	if title == "" {
		title = query
	}
	trust := TrustUntrustedExternal
	if profile.SourceLabel == "本地文本解析" || profile.SourceLabel == "本地规则解析" {
		trust = TrustAuthoritativeLocal
	}
	excerpt := formatReagentProfileSummary(profile)
	if excerpt == "" {
		excerpt = truncateRunes(string(rawJSON), DefaultExcerpt)
	}
	rec := &SourceRecord{
		URI:       "reagent://" + query,
		Kind:      "reagent_profile",
		Trust:     trust,
		FetchedAt: nowUTC(),
		Title:     title,
		Excerpt:   excerpt,
		Metadata: Metadata{Extra: map[string]any{
			"profile":          profile,
			"reagent_profile":  profile,
			"sources":          profile.Sources,
			"source_label":     profile.SourceLabel,
			"from_cache":       profile.FromCache,
			"needs_text_paste": profile.NeedsTextPaste,
		}},
		FullText: string(rawJSON),
	}
	return r.finish(rec, o)
}
