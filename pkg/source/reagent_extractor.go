package source

import (
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// --- Trained Quantized KB Reagent Extractor (19.12 KB int8, zero deps) ---
//
// Both ExtractReagentFromHTML (after JSON-LD / OpenGraph) and
// ExtractReagentFromPastedText route their normalized key-value lines and
// sentence clauses through the 4 trained L2-regularized logistic regression
// models compiled into reagent_model_weights.go:
//   - Model 1 (role,  8-cls): storage_spec, pack_size, shelf_life,
//     opened_shelf_life, cas_mw, catalog_vendor, noise_shipping_assay, other
//   - Model 2 (temp,  6-cls): none, -196°C, -80°C, -20°C, 4°C, RT
//   - Model 3 (light, bin):   light_sensitive vs not_light_sensitive
//   - Model 4 (pack,  bin):   true pack size vs concentration/MW/gross/dosage
//
// Feature extraction mirrors pkg/source/reagent_model_train/train.py 1:1
// (exact FNV-1a 32-bit signed feature hashing, zero train-serve skew).

const (
	roleIdxStorage = 0
	roleIdxPack    = 1
	roleIdxShelf   = 2
	roleIdxOpened  = 3
)

var (
	openedShelfCues = []string{
		"开封后", "拆封后", "打开后", "复溶后", "溶解后", "分装后", "配制后",
		"after opening", "once opened", "upon opening", "after open",
		"after reconstitution", "reconstituted", "opened shelf", "when opened",
	}

	vendorAliases = []struct {
		canonical string
		aliases   []string
	}{
		{"Cell Signaling Technology", []string{"cell signaling technology", "cell signaling", "cst"}},
		{"Takara", []string{"takara bio", "takara", "clontech", "宝生物", "宝日医"}},
		{"NEB", []string{"new england biolabs", "neb"}},
		{"Abcam", []string{"abcam", "艾博抗"}},
		{"Sigma-Aldrich", []string{"sigma-aldrich", "sigma aldrich", "merck millipore", "millipore sigma", "milliporesigma", "sigma", "默克", "西格玛"}},
		{"Thermo Fisher", []string{"thermo fisher scientific", "thermo fisher", "thermofisher", "invitrogen", "gibco", "fisher scientific", "赛默飞"}},
		{"MedChemExpress", []string{"medchemexpress", "mce"}},
		{"Beyotime", []string{"beyotime", "碧云天"}},
		{"Solarbio", []string{"solarbio", "索莱宝"}},
		{"Vazyme", []string{"vazyme", "诺唯赞"}},
		{"Aladdin", []string{"aladdin", "阿拉丁"}},
		{"Macklin", []string{"macklin", "麦克林"}},
		{"Sangon", []string{"sangon biotech", "sangon", "生工生物", "生工"}},
		{"Sinopharm", []string{"sinopharm", "国药集团", "国药试剂", "国药"}},
		{"Mindray", []string{"mindray", "迈瑞"}},
		{"Titan", []string{"titan scientific", "adamas", "泰坦科技", "泰坦", "阿达玛斯"}},
		{"Bidepharm", []string{"bidepharm", "bide pharmatech", "毕得医药", "毕得"}},
		{"Addgene", []string{"addgene"}},
		{"ATCC", []string{"atcc"}},
		{"BioLegend", []string{"biolegend"}},
		{"Corning", []string{"corning"}},
		{"Santa Cruz", []string{"santa cruz biotechnology", "santa cruz"}},
		{"Proteintech", []string{"proteintech", "三鹰"}},
		{"Selleck", []string{"selleckchem", "selleck"}},
		{"Yeasen", []string{"yeasen", "翌圣"}},
		{"Servicebio", []string{"servicebio", "赛维尔"}},
		{"TIANGEN", []string{"tiangen", "天根"}},
		{"TransGen", []string{"transgen", "全式金"}},
		{"Abbkine", []string{"abbkine"}},
		{"ABclonal", []string{"abclonal", "爱博泰克"}},
	}
)

// --- Precompiled regexes (RE2-safe, zero lookahead) ---------------------------

var (
	reHTMLComment    = regexp.MustCompile(`(?s)<!--.*?-->`)
	reDropTagBlocks  = regexp.MustCompile(`(?is)<(?:script|style|svg|noscript|head)\b[^>]*>.*?</(?:script|style|svg|noscript|head)>`)
	reH1Tag          = regexp.MustCompile(`(?is)<h1\b[^>]*>(.*?)</h1>`)
	reAnchorTag      = regexp.MustCompile(`(?is)<a\b[^>]*href\s*=\s*(?:"([^"]+)"|'([^']+)'|([^\s"'=<>` + "`" + `]+))[^>]*>(.*?)</a>`)
	reDDOpenTag      = regexp.MustCompile(`(?is)<dd\b[^>]*>`)
	reRowBreakTags   = regexp.MustCompile(`(?is)</?(?:tr|p|div|li|ul|ol|table|thead|tbody|h[1-6]|section|article|header|footer|dl)\b[^>]*>|</dd\b[^>]*>|<br\s*/?>`)
	reCellSepTags    = regexp.MustCompile(`(?is)</(?:td|th|dt)>`)
	reAnyTag         = regexp.MustCompile(`(?s)<[^>]+>`)
	reCASCandidate   = regexp.MustCompile(`\b(\d{2,7}-\d{2}-\d)\b`)
	reRRIDCandidate  = regexp.MustCompile(`(?i)\b(RRID:\s*[A-Za-z]+_[A-Za-z0-9-]+)\b`)
	rePackMult       = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*[×xX*]\s*(\d+(?:\.\d+)?)\s*(μL|µL|uL|ul|mL|ml|L|mg|MG|g|kg|U|T|rxns?|reactions?|tests?|preps?|vials?|tubes?|kits?|管|盒|套|支|次)`)
	rePackSingle     = regexp.MustCompile(`(?i)(\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)?)\s*(μL|µL|uL|ul|mL|ml|L|mg|MG|g|kg|units?|U|rxns?|reactions?|tests?|preps?|vials?|tubes?|kits?|T|管|盒|套|支|次)`)
	reConcAfter      = regexp.MustCompile(`(?i)^\s*/\s*(?:ml|μl|ul|l|g|kg|mg|well|lane|rxn|test|cm|mm|m|mol|hr|h|min)\b`)
	reMolAfter       = regexp.MustCompile(`(?i)^\s*/\s*mol\b`)
	reConcSlashAfter = regexp.MustCompile(`(?i)^\s*/\s*(?:ml|μl|ul|l|mg|g|kg)\b`)
	reAssaySlash     = regexp.MustCompile(`(?i)^\s*/\s*(?:well|lane|rxn|test|孔|泳道|管反应)\b`)
	reGrossAfter     = regexp.MustCompile(`(?i)^\s*\(?(?:gross|shipping|毛重)`)
	reDuration       = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?|半|一|二|两|三|四|五|六|七|八|九|十|十二|十八|二十四)\s*(个\s*月|个月|月|months?|mo\.?|年|years?|yrs?|周|weeks?|wks?|天|日|days?)`)
	reMWVal          = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(kda|da|g/mol|daltons?)?`)
	reMLMWUnit       = regexp.MustCompile(`\b\d+(?:\.\d+)?\s*(?:g/mol|kda|da|daltons?)\b`)
	reMLPackMult     = regexp.MustCompile(`\d+(?:\.\d+)?\s*[×x*]\s*\d+(?:\.\d+)?\s*(?:μl|ul|ml|l|mg|g|kg|u|t|rxn|test|prep|vial|tube|kit|管|盒|套|支|次)`)
	reMLDuration     = regexp.MustCompile(`(?:年|个月|月|周|天|日|years?|yrs?|months?|mo\.?|weeks?|wks?|days?)`)
	reMLHotTemp      = regexp.MustCompile(`(?:^|[^-0-9])(?:3[0-9]|4[0-9]|5[0-9]|6[0-9]|7[0-9]|8[0-9]|9[0-9]|1[0-9]{2}|2[0-9]{2}|3[0-9]{2})\s*°c`)
	reMLWordLN2      = regexp.MustCompile(`(?:^|[^a-z0-9])ln2(?:$|[^a-z0-9])`)
	reMLWord4C       = regexp.MustCompile(`(?:^|[^0-9])4c(?:$|[^a-z0-9])`)
	reMLWordRT       = regexp.MustCompile(`(?:^|[^a-z0-9])rt(?:$|[^a-z0-9])`)
	reDecimalDot     = regexp.MustCompile(`(\d)\.(\d)`)
	reAbbrevDot      = regexp.MustCompile(`(?i)\b(cat|no|vol|conc|approx|min|max|fig|ref|st|dr|inc|ltd|co|m\.w|f\.w)\.`)
	reMWFW           = regexp.MustCompile(`(?i)\b(m\.w|f\.w)\b`)
	reFormulaVal     = regexp.MustCompile(`\b([A-Z][a-z]?\d*(?:[A-Z][a-z]?\d*)+(?:\s*[·.]\s*\d*[A-Z][a-z]?\d*)*)\b`)
	reSDSURLInText   = regexp.MustCompile(`(?i)https?://[^\s"'<>]+(?:sds|msds|safety[-_]?data)[^\s"'<>]*`)
	reKVLineLabel    = regexp.MustCompile(`^\s*([^:：\t]{1,36}?)\s*(?:[:：])\s*(.+?)\s*$`)
	reInlineKVHeader = regexp.MustCompile(`(?i)(?:^|[\s,，;；|])((?:产品名称|试剂名称|商品名称|品牌|厂商|厂家|供应商|生产商|货号|产品编号|目录号|订购编号|包装规格|产品规格|规格|净含量|装量|储存条件|保存条件|存储条件|保存温度|储存温度|运输条件|运输温度|运输方式|开封后有效期|有效期|保质期|质保期|保存期限|分子量|摩尔质量|分子式|化学式|蛋白浓度|酶浓度|浓度|运输重量|毛重|推荐用量|反应体系|Product\s+Name|Reagent\s+Name|Brand|Vendor|Manufacturer|Supplier|Catalog\s*(?:No\.?|Number|#)?|Cat\.?\s*(?:No\.?|#)|SKU|Item\s*(?:No\.?|#)|Product\s+ID|Pack(?:age)?\s+Size|Unit\s+Size|Net\s+(?:Weight|Volume)|Size|Package|Quantity|Volume|Storage\s+(?:Conditions?|Temp(?:erature)?)|Recommended\s+Storage|Storage|Shipping\s+(?:Conditions?|Temp(?:erature)?|Weight)|Shipped\s+On|Shipping|Shelf[\s-]Life|Expiration|Expiry|After\s+Opening|CAS\s*(?:No\.?|Number|编号|号)?|Molecular\s+(?:Weight|Formula)|Formula\s+Weight|M\.W\.|F\.W\.|MW|Concentration|Conc\.|Gross\s+Weight|Reaction\s+Volume)\s*:)`)
	reTitleVendorSfx = regexp.MustCompile(`\s*[|\-–—]\s*(?:beyotime|碧云天.*|solarbio|索莱宝.*|vazyme|诺唯赞.*|medchemexpress|mce|takara.*|new england biolabs|neb|cell signaling.*|cst|abcam.*|sigma-aldrich.*|merck.*|thermo fisher.*|aladdin.*|阿拉丁.*|macklin.*|麦克林.*|sangon.*|生工.*|sinopharm.*|国药.*|mindray.*|迈瑞.*|titan.*|泰坦.*|bidepharm.*|毕得.*|addgene|atcc|yeasen.*|翌圣.*|servicebio.*|赛维尔.*|biolegend.*|corning.*|tiangen.*|天根.*).*$`)
	reTempNeg196       = regexp.MustCompile(`(?:^|[^a-z0-9_-])(-(196|190|180))`)
	reTempNeg80        = regexp.MustCompile(`(?:^|[^a-z0-9_-])(-(80|78|70|60))`)
	reTempNeg20        = regexp.MustCompile(`(?:^|[^a-z0-9_-])(-(25|20|15|10))`)
	reTempUnitAfter    = regexp.MustCompile(`^\s*(?:°\s*c|℃|度|c(?:$|[^a-z0-9]))`)
	reTempRangeAfter   = regexp.MustCompile(`^\s*(?:~|～|-|to|至)\s*-?\d`)
	reUnlabeledCatalog = regexp.MustCompile(`(?i)(?:^|[\s,，;；|(\[（])(?:cat(?:alog|alogue)?\.?\s*(?:no\.?|number|#)|item\s*(?:no\.?|#)|sku|ref\.?\s*(?:no\.?|#)?|货号|产品编号|目录号|订购编号)\s*[:：#]?\s*([A-Za-z0-9][A-Za-z0-9._/-]{2,31})`)
	reHashCatalog      = regexp.MustCompile(`(?:^|[\s,，;；|(\[（])#(\d{3,7}[A-Za-z]{0,2}(?:-\d{1,4})?)(?:$|[\s,，;；|)\]）])`)
	reOnlyPackSizeLine = regexp.MustCompile(`(?i)^\s*\d+(?:\.\d+)?\s*(?:[×xX*]\s*\d+(?:\.\d+)?\s*)?(?:μL|µL|uL|mL|L|mg|g|kg|U|T|rxns?|vials?|tubes?|kits?|管|盒|套|支|次)\s*$`)
	reOnlyGradeLine    = regexp.MustCompile(`(?i)^\s*(?:分析纯|化学纯|优级纯|色谱纯|基准试剂|生化试剂|分子生物学级|cell\s+culture\s+grade|ar|gr|cp|hplc|sp|br|lr|acs)(?:\s*[(/（,，]?\s*(?:分析纯|化学纯|优级纯|色谱纯|ar|gr|cp|hplc|sp|br|lr|acs)\s*[)/）]?)?\s*$`)
)

// --- Exact 1:1 FNV-1a signed hashing & quantized int8 forward passes ----------

func mlFNV1a32(s string) uint32 {
	h := uint32(0x811c9dc5)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 0x01000193
	}
	return h
}

func mlSigmoid(z float32) float32 {
	if z > 30 {
		z = 30
	} else if z < -30 {
		z = -30
	}
	return float32(1.0 / (1.0 + math.Exp(float64(-z))))
}

func predictRoleProbs(feats []string) [8]float32 {
	var acc [8]int32
	for _, f := range feats {
		h := mlFNV1a32(f)
		idx := int(h % reagentRoleBuckets)
		sgn := int32(1)
		if (h & 0x80000000) != 0 {
			sgn = -1
		}
		for c := 0; c < 8; c++ {
			acc[c] += sgn * int32(reagentRoleWeights[c*reagentRoleBuckets+idx])
		}
	}
	var logits [8]float32
	maxL := float32(-1e30)
	for c := 0; c < 8; c++ {
		z := reagentRoleBiases[c] + reagentRoleScales[c]*float32(acc[c])
		logits[c] = z
		if z > maxL {
			maxL = z
		}
	}
	var probs [8]float32
	var sum float64
	for c := 0; c < 8; c++ {
		d := float64(logits[c] - maxL)
		if d > 30 {
			d = 30
		} else if d < -30 {
			d = -30
		}
		e := math.Exp(d)
		probs[c] = float32(e)
		sum += e
	}
	inv := float32(1.0 / sum)
	for c := 0; c < 8; c++ {
		probs[c] *= inv
	}
	return probs
}

func predictTempProbs(feats []string) [6]float32 {
	var acc [6]int32
	for _, f := range feats {
		h := mlFNV1a32(f)
		idx := int(h % reagentTempBuckets)
		sgn := int32(1)
		if (h & 0x80000000) != 0 {
			sgn = -1
		}
		for c := 0; c < 6; c++ {
			acc[c] += sgn * int32(reagentTempWeights[c*reagentTempBuckets+idx])
		}
	}
	var logits [6]float32
	maxL := float32(-1e30)
	for c := 0; c < 6; c++ {
		z := reagentTempBiases[c] + reagentTempScales[c]*float32(acc[c])
		logits[c] = z
		if z > maxL {
			maxL = z
		}
	}
	var probs [6]float32
	var sum float64
	for c := 0; c < 6; c++ {
		d := float64(logits[c] - maxL)
		if d > 30 {
			d = 30
		} else if d < -30 {
			d = -30
		}
		e := math.Exp(d)
		probs[c] = float32(e)
		sum += e
	}
	inv := float32(1.0 / sum)
	for c := 0; c < 6; c++ {
		probs[c] *= inv
	}
	return probs
}

func predictLightProb(feats []string) float32 {
	var acc int32
	for _, f := range feats {
		h := mlFNV1a32(f)
		idx := int(h % reagentLightBuckets)
		sgn := int32(1)
		if (h & 0x80000000) != 0 {
			sgn = -1
		}
		acc += sgn * int32(reagentLightWeights[idx])
	}
	return mlSigmoid(reagentLightBias + reagentLightScale*float32(acc))
}

func predictPackProb(feats []string) float32 {
	var acc int32
	for _, f := range feats {
		h := mlFNV1a32(f)
		idx := int(h % reagentPackBuckets)
		sgn := int32(1)
		if (h & 0x80000000) != 0 {
			sgn = -1
		}
		acc += sgn * int32(reagentPackWeights[idx])
	}
	return mlSigmoid(reagentPackBias + reagentPackScale*float32(acc))
}

// --- Feature extraction (1:1 mirror of train.py) ------------------------------

func isCJK(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}

func isASCIIAlnumRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

func isASCIIDigitRune(r rune) bool {
	return r >= '0' && r <= '9'
}

func isAllASCIIDigits(rs []rune) bool {
	if len(rs) == 0 {
		return false
	}
	for _, r := range rs {
		if !isASCIIDigitRune(r) {
			return false
		}
	}
	return true
}

func extractMLTokens(s string) []string {
	rs := []rune(s)
	n := len(rs)
	out := make([]string, 0, n/2+4)
	i := 0
	for i < n {
		r := rs[i]
		if isCJK(r) {
			j := i
			for j < n && isCJK(rs[j]) {
				j++
			}
			for k := i; k < j; k++ {
				out = append(out, string(rs[k]))
			}
			for k := i; k < j-1; k++ {
				out = append(out, string(rs[k:k+2]))
			}
			i = j
			continue
		}
		if r == '-' && i+1 < n && isASCIIDigitRune(rs[i+1]) {
			prevOK := i == 0 || (!isASCIIAlnumRune(rs[i-1]) && rs[i-1] != '°')
			if prevOK {
				j := i + 1
				for j < n && (isASCIIDigitRune(rs[j]) || rs[j] == '.') {
					j++
				}
				if j+1 < n && rs[j] == '°' && rs[j+1] == 'c' {
					out = append(out, string(rs[i:j+2]))
					out = append(out, string(rs[i:j]))
					j += 2
				} else {
					out = append(out, string(rs[i:j]))
				}
				i = j
				continue
			}
		}
		if isASCIIAlnumRune(r) || r == '_' {
			j := i
			for j < n && (isASCIIAlnumRune(rs[j]) || rs[j] == '_') {
				j++
			}
			tok := string(rs[i:j])
			if isAllASCIIDigits(rs[i:j]) && j+1 < n && rs[j] == '°' && rs[j+1] == 'c' {
				out = append(out, tok+"°c")
				out = append(out, tok)
				j += 2
			} else {
				out = append(out, tok)
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func extractMLASCIIWords(s string) []string {
	rs := []rune(s)
	n := len(rs)
	out := make([]string, 0, n/4+2)
	i := 0
	for i < n {
		r := rs[i]
		if r == '-' && i+1 < n && isASCIIDigitRune(rs[i+1]) {
			prevOK := i == 0 || !isASCIIAlnumRune(rs[i-1])
			if prevOK {
				j := i + 1
				for j < n && isASCIIDigitRune(rs[j]) {
					j++
				}
				if j+1 < n && rs[j] == '°' && rs[j+1] == 'c' {
					out = append(out, string(rs[i:j+2]))
					j += 2
				} else {
					out = append(out, string(rs[i:j]))
				}
				i = j
				continue
			}
		}
		if isASCIIAlnumRune(r) || r == '_' {
			j := i
			for j < n && (isASCIIAlnumRune(rs[j]) || rs[j] == '_') {
				j++
			}
			tok := string(rs[i:j])
			if isAllASCIIDigits(rs[i:j]) && j+1 < n && rs[j] == '°' && rs[j+1] == 'c' {
				out = append(out, tok+"°c")
				j += 2
			} else {
				out = append(out, tok)
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func hasTempStorageContext(lower string) bool {
	return containsAny(lower, []string{
		"store", "storage", "stored", "keep at", "refrigerat", "freezer", "freeze",
		"保存", "储存", "存储", "冷藏", "冷冻", "置于", "保存于", "储存于",
	})
}

func hasBoundedNegTemp(lower string, re *regexp.Regexp, requireUnitOrCtx bool) bool {
	locs := re.FindAllStringSubmatchIndex(lower, -1)
	if len(locs) == 0 {
		return false
	}
	hasCtx := false
	if requireUnitOrCtx {
		hasCtx = hasTempStorageContext(lower)
	}
	for _, loc := range locs {
		end := loc[3]
		after := lower[end:]
		if len(after) > 0 && after[0] >= '0' && after[0] <= '9' {
			continue
		}
		if !requireUnitOrCtx {
			return true
		}
		if hasCtx || reTempUnitAfter.MatchString(after) || reTempRangeAfter.MatchString(after) {
			return true
		}
	}
	return false
}

func addMLTempBuckets(lower string, feats *[]string) {
	if hasBoundedNegTemp(lower, reTempNeg196, false) ||
		strings.Contains(lower, "液氮") ||
		strings.Contains(lower, "liquid nitrogen") ||
		reMLWordLN2.MatchString(lower) {
		*feats = append(*feats, "T:NEG196")
	}
	if hasBoundedNegTemp(lower, reTempNeg80, false) ||
		strings.Contains(lower, "超低温") ||
		strings.Contains(lower, "ultra-low") ||
		strings.Contains(lower, "ultra low") {
		*feats = append(*feats, "T:NEG80")
	}
	if hasBoundedNegTemp(lower, reTempNeg20, true) ||
		strings.Contains(lower, "冷冻") ||
		strings.Contains(lower, "freezer") {
		*feats = append(*feats, "T:NEG20")
	}
	if strings.Contains(lower, "2-8") ||
		strings.Contains(lower, "2~8") ||
		strings.Contains(lower, "2 to 8") ||
		strings.Contains(lower, "4°c") ||
		strings.Contains(lower, "4 °c") ||
		strings.Contains(lower, "0-4") ||
		strings.Contains(lower, "冷藏") ||
		strings.Contains(lower, "refrigerat") ||
		reMLWord4C.MatchString(lower) {
		*feats = append(*feats, "T:2TO8")
	}
	if strings.Contains(lower, "15-25") ||
		strings.Contains(lower, "15~25") ||
		strings.Contains(lower, "15-30") ||
		strings.Contains(lower, "15~30") ||
		strings.Contains(lower, "20-25") ||
		strings.Contains(lower, "20~25") ||
		strings.Contains(lower, "25°c") ||
		strings.Contains(lower, "room temp") ||
		strings.Contains(lower, "ambient") ||
		strings.Contains(lower, "室温") ||
		strings.Contains(lower, "常温") ||
		reMLWordRT.MatchString(lower) {
		*feats = append(*feats, "T:15TO30")
	}
	if reMLHotTemp.MatchString(lower) {
		*feats = append(*feats, "T:HOT")
	}
}

func addMLNegations(lower string, words []string, feats *[]string) {
	for i, w := range words {
		if w == "not" || w == "no" || w == "without" || w == "never" || w == "non" {
			for k := 1; k < 5 && i+k < len(words); k++ {
				*feats = append(*feats, "NEG:"+words[i+k])
			}
		}
	}
	for _, zn := range []string{"无需", "不需要", "不必", "不用", "不避", "非", "免"} {
		if idx := strings.Index(lower, zn); idx >= 0 {
			rest := []rune(lower[idx+len(zn):])
			if len(rest) > 6 {
				rest = rest[:6]
			}
			after := string(rest)
			for _, r := range rest {
				if isCJK(r) {
					*feats = append(*feats, "NEG:"+string(r))
				}
			}
			if strings.Contains(after, "避光") || strings.Contains(after, "遮光") || strings.Contains(after, "光") {
				*feats = append(*feats, "NEG:LIGHT_ZH")
			}
			if strings.Contains(after, "冷冻") {
				*feats = append(*feats, "NEG:FREEZE_ZH")
			}
		}
	}
	if containsAny(lower, []string{
		"not light sensitive", "not light-sensitive", "no need to protect from light",
		"not sensitive to light", "does not require light protection",
	}) {
		*feats = append(*feats, "NEG:LIGHT_EN")
	}
	if containsAny(lower, []string{
		"无需避光", "不避光", "不必避光", "不需要避光", "不用避光",
		"免避光", "无需遮光", "不必遮光",
	}) {
		*feats = append(*feats, "NEG:LIGHT_ZH")
	}
	if containsAny(lower, []string{"away from heat", "远离热源", "avoid heat", "远离火源"}) {
		*feats = append(*feats, "CTX:HEAT_CAUTION")
	}
}

func dedupStrings(in []string) []string {
	if len(in) <= 1 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func extractMLTextFeatures(line, labelOverride string, includeTempBuckets bool) []string {
	norm := normalizeLineText(line)
	lower := strings.ToLower(norm)
	feats := make([]string, 0, 48)

	lbl, val, hasKV := parseKVLine(norm)
	lblL := ""
	if labelOverride != "" {
		lblL = strings.ToLower(normalizeLineText(labelOverride))
	} else if hasKV {
		lblL = strings.ToLower(lbl)
	}

	toks := extractMLTokens(lower)
	feats = append(feats, toks...)
	words := extractMLASCIIWords(lower)
	for i := 0; i < len(words)-1; i++ {
		feats = append(feats, words[i]+"_"+words[i+1])
	}

	if lblL != "" {
		feats = append(feats, "S:HAS_KV")
		for _, t := range extractMLTokens(lblL) {
			feats = append(feats, "L:"+t)
		}
		lwords := extractMLASCIIWords(lblL)
		for i := 0; i < len(lwords)-1; i++ {
			feats = append(feats, "L:"+lwords[i]+"_"+lwords[i+1])
		}
	}

	scopeVal := lower
	if hasKV && val != "" {
		scopeVal = strings.ToLower(val)
	}
	if reCASCandidate.MatchString(scopeVal) {
		feats = append(feats, "S:HAS_CAS")
	}
	if reRRIDCandidate.MatchString(scopeVal) {
		feats = append(feats, "S:HAS_RRID")
	}
	if reMLMWUnit.MatchString(scopeVal) {
		feats = append(feats, "S:HAS_MW_UNIT")
	}
	if reMLPackMult.MatchString(scopeVal) {
		feats = append(feats, "S:HAS_PACK_MULT")
	}
	if reMLDuration.MatchString(scopeVal) {
		feats = append(feats, "S:HAS_DURATION")
	}

	addMLNegations(lower, words, &feats)

	if includeTempBuckets {
		addMLTempBuckets(lower, &feats)
		if lblL != "" {
			if containsAny(lblL, []string{"运输", "shipping", "ship ", "transit", "配送", "物流"}) {
				feats = append(feats, "LC:SHIP")
			}
			if containsAny(lblL, []string{"储存", "存储", "保存", "storage", "store", "长期"}) {
				feats = append(feats, "LC:STORE")
			}
			if containsAny(lblL, []string{"反应", "孵育", "培养", "退火", "变性", "灭菌", "assay", "reaction", "incubat", "melt", "boil", "flash", "熔点", "沸点", "闪点"}) {
				feats = append(feats, "LC:ASSAY")
			}
			if containsAny(lblL, []string{"规格", "包装", "装量", "净含量", "size", "pack", "volume", "unit size", "quantity"}) {
				feats = append(feats, "LC:PACK")
			}
			if containsAny(lblL, []string{"有效期", "保质期", "质保期", "稳定期", "保存期限", "shelf", "expir", "stability"}) {
				feats = append(feats, "LC:SHELF")
			}
			if containsAny(lblL, []string{"开封", "拆封", "复溶", "after opening", "once opened", "reconstitut"}) {
				feats = append(feats, "LC:OPENED")
			}
			if containsAny(lblL, []string{"分子量", "分子式", "cas", "mw", "m.w.", "f.w.", "formula", "molecular weight", "摩尔质量"}) {
				feats = append(feats, "LC:CASMW")
			}
			if containsAny(lblL, []string{"货号", "编号", "品牌", "厂商", "供应商", "catalog", "cat#", "cat.", "sku", "brand", "vendor", "manufacturer", "item"}) {
				feats = append(feats, "LC:CATVEN")
			}
			if containsAny(lblL, []string{"浓度", "concentration", "conc", "稀释", "dilution", "毛重", "shipping weight", "gross weight", "用量", "reaction volume"}) {
				feats = append(feats, "LC:NOISE_PACK")
			}
		}
	}

	if containsAny(lower, []string{
		"干冰", "冰袋", "蓝冰", "冷链", "dry ice", "blue ice", "wet ice", "ice pack",
		"shipped on", "shipped at", "ships at", "shipping temp", "shipping condition",
		"in transit", "运输条件", "运输温度", "运输方式",
	}) {
		feats = append(feats, "CC:SHIP")
	}
	if containsAny(lower, []string{
		"储存条件", "保存条件", "存储条件", "保存温度", "储存温度", "storage condition",
		"storage temp", "store at", "recommended storage", "upon receipt", "收货后",
		"保存于", "储存于", "置于", "stored at",
	}) {
		feats = append(feats, "CC:STORE")
	}
	if containsAny(lower, []string{
		"孵育", "变性", "退火", "延伸", "灭菌", "水浴", "离心", "反应温度", "培养温度",
		"熔点", "沸点", "闪点", "incubat", "denatur", "anneal", "autoclave", "boil",
		"heat inactivat", "heat-inactivat", "reaction temp", "melting point",
		"boiling point", "flash point", "pcr",
	}) {
		feats = append(feats, "CC:ASSAY")
	}
	if containsAny(lower, openedShelfCues) {
		feats = append(feats, "CC:OPENED")
	}
	if containsAny(lower, []string{
		"有效期", "保质期", "质保期", "保存期限", "shelf life", "shelf-life",
		"expiration", "expiry", "valid for", "stable for",
	}) {
		feats = append(feats, "CC:SHELF")
	}

	return dedupStrings(feats)
}

type mlPackCandidate struct {
	span     string
	qty      float64
	unit     string
	note     string
	isMult   bool
	hasSlash bool
	after    string
	before   string
	line     string
	label    string
	hasKV    bool
	inVal    bool
}

func extractMLPackCandidates(line string) []mlPackCandidate {
	norm := normalizeLineText(line)
	lbl, val, hasKV := parseKVLine(norm)
	valPos := -1
	if hasKV && val != "" {
		valPos = strings.Index(norm, val)
	}
	type spanRange struct{ s, e int }
	var used []spanRange
	overlaps := func(s, e int) bool {
		for _, r := range used {
			if !(e <= r.s || s >= r.e) {
				return true
			}
		}
		return false
	}
	sliceBefore := func(s int) string {
		st := s - 28
		if st < 0 {
			st = 0
		}
		// Align to valid UTF-8 rune start.
		for st > 0 && (norm[st]&0xC0) == 0x80 {
			st--
		}
		return strings.ToLower(norm[st:s])
	}
	sliceAfter := func(e int) string {
		en := e + 20
		if en > len(norm) {
			en = len(norm)
		}
		for en < len(norm) && (norm[en]&0xC0) == 0x80 {
			en++
		}
		return strings.ToLower(norm[e:en])
	}

	var out []mlPackCandidate
	// 1. Multiplicative spans: 5×1 mL, 2 x 500 μL
	for _, loc := range rePackMult.FindAllStringSubmatchIndex(norm, -1) {
		s, e := loc[0], loc[1]
		afterFull := norm[e:]
		if len(afterFull) > 0 && isASCIILetterOrDigit(afterFull[0]) {
			continue
		}
		if s > 0 && isASCIILetterOrDigit(norm[s-1]) {
			continue
		}
		cnt, err1 := strconv.ParseFloat(norm[loc[2]:loc[3]], 64)
		per, err2 := strconv.ParseFloat(norm[loc[4]:loc[5]], 64)
		u := normalizePackUnit(norm[loc[6]:loc[7]])
		if err1 != nil || err2 != nil || cnt <= 0 || per <= 0 || u == "" {
			continue
		}
		rawMatch := strings.TrimSpace(norm[s:e])
		note := strings.ReplaceAll(strings.ReplaceAll(rawMatch, "x", "×"), "X", "×")
		note = strings.ReplaceAll(note, "*", "×")
		note = strings.Join(strings.Fields(note), " ")
		used = append(used, spanRange{s, e})
		out = append(out, mlPackCandidate{
			span:     rawMatch,
			qty:      math.Round(cnt*per*1000) / 1000,
			unit:     u,
			note:     note,
			isMult:   true,
			hasSlash: reConcAfter.MatchString(afterFull),
			after:    sliceAfter(e),
			before:   sliceBefore(s),
			line:     norm,
			label:    strings.ToLower(lbl),
			hasKV:    hasKV,
			inVal:    hasKV && valPos >= 0 && valPos <= s,
		})
	}
	// 2. Single spans: 100 μL, 500 mL, 25 mg, 100 T, 500 U
	for _, loc := range rePackSingle.FindAllStringSubmatchIndex(norm, -1) {
		s, e := loc[0], loc[1]
		if overlaps(s, e) {
			continue
		}
		afterFull := norm[e:]
		if len(afterFull) > 0 && isASCIILetterOrDigit(afterFull[0]) {
			continue
		}
		if s > 0 && isASCIILetterOrDigit(norm[s-1]) {
			continue
		}
		valNum, err := strconv.ParseFloat(strings.ReplaceAll(norm[loc[2]:loc[3]], ",", ""), 64)
		u := normalizePackUnit(norm[loc[4]:loc[5]])
		if err != nil || valNum <= 0 || u == "" {
			continue
		}
		used = append(used, spanRange{s, e})
		out = append(out, mlPackCandidate{
			span:     strings.TrimSpace(norm[s:e]),
			qty:      valNum,
			unit:     u,
			isMult:   false,
			hasSlash: reConcAfter.MatchString(afterFull),
			after:    sliceAfter(e),
			before:   sliceBefore(s),
			line:     norm,
			label:    strings.ToLower(lbl),
			hasKV:    hasKV,
			inVal:    hasKV && valPos >= 0 && valPos <= s,
		})
	}
	return out
}

func extractMLPackFeatures(c mlPackCandidate) []string {
	feats := make([]string, 0, 32)
	feats = append(feats, "U:"+strings.ToLower(c.unit))
	if c.isMult {
		feats = append(feats, "S:IS_MULT")
	}
	if c.hasSlash {
		feats = append(feats, "S:HAS_SLASH_AFTER")
	}
	if strings.Contains(c.after, "/mol") || strings.Contains(c.after, "g/mol") || reMolAfter.MatchString(c.after) {
		feats = append(feats, "S:MOL_AFTER")
	}
	if reConcSlashAfter.MatchString(c.after) {
		feats = append(feats, "S:CONC_SLASH")
	}
	if reAssaySlash.MatchString(c.after) {
		feats = append(feats, "S:ASSAY_SLASH")
	}
	if reGrossAfter.MatchString(c.after) {
		feats = append(feats, "S:GROSS_AFTER")
	}
	if containsAny(c.after, []string{"per well", "per lane", "per rxn", "per reaction", "每孔", "每管加入", "per assay"}) {
		feats = append(feats, "S:DOSAGE_AFTER")
	}
	if c.hasKV {
		feats = append(feats, "S:HAS_KV")
		if c.inVal {
			feats = append(feats, "S:IN_VAL")
		}
	}

	switch {
	case c.qty < 1:
		feats = append(feats, "MAG:LT1")
	case c.qty < 10:
		feats = append(feats, "MAG:1_10")
	case c.qty < 100:
		feats = append(feats, "MAG:10_100")
	case c.qty < 1000:
		feats = append(feats, "MAG:100_1000")
	default:
		feats = append(feats, "MAG:GE1000")
	}

	lineL := strings.ToLower(c.line)
	ll := len([]rune(lineL))
	switch {
	case ll <= 28:
		feats = append(feats, "LL:SHORT")
	case ll <= 70:
		feats = append(feats, "LL:MED")
	default:
		feats = append(feats, "LL:LONG")
	}

	isPackLbl := false
	if c.label != "" {
		for _, t := range extractMLTokens(c.label) {
			feats = append(feats, "PL:"+t)
		}
		if containsAny(c.label, []string{"规格", "包装", "装量", "净含量", "pack", "size", "volume", "quantity", "unit size", "package"}) {
			feats = append(feats, "PL:IS_PACK_LBL")
			isPackLbl = true
		}
		if containsAny(c.label, []string{"浓度", "conc", "稀释", "dilution"}) {
			feats = append(feats, "PL:IS_CONC_LBL")
		}
		if containsAny(c.label, []string{"分子量", "molecular weight", "formula weight", "mw", "m.w.", "f.w.", "摩尔质量"}) {
			feats = append(feats, "PL:IS_MW_LBL")
		}
		if containsAny(c.label, []string{"毛重", "运输重量", "shipping weight", "gross weight", "物流重量", "包装毛重"}) {
			feats = append(feats, "PL:IS_GROSS_LBL")
		}
		if containsAny(c.label, []string{"用量", "反应体系", "体积", "loading", "dosage", "reaction volume", "per well", "assay volume"}) {
			feats = append(feats, "PL:IS_ASSAY_LBL")
		}
	}

	for _, t := range extractMLTokens(c.before) {
		feats = append(feats, "PB:"+t)
	}
	for _, t := range extractMLTokens(c.after) {
		feats = append(feats, "PA:"+t)
	}

	scope := lineL
	if c.hasKV && isPackLbl {
		scope = c.label
	}
	if containsAny(scope, []string{"浓度", "concentration", "conc.", "conc:", "稀释", "dilution", "stock solution", "working conc", "工作浓度", "母液浓度"}) {
		feats = append(feats, "SC:CONC")
	}
	if containsAny(scope, []string{"分子量", "molecular weight", "formula weight", "mw:", "mw ", "g/mol", "dalton", "kda"}) {
		feats = append(feats, "SC:MW")
	}
	if containsAny(scope, []string{"毛重", "shipping weight", "gross weight", "gross wt", "ship wt", "运输重量", "包裹重量"}) {
		feats = append(feats, "SC:GROSS")
	}
	if containsAny(scope, []string{"推荐用量", "建议用量", "反应体系", "每孔", "per well", "per lane", "reaction volume", "assay volume", "单次用量", "add ", "加入"}) {
		feats = append(feats, "SC:ASSAY")
	}
	if containsAny(scope, []string{"规格", "包装", "装量", "净含量", "pack size", "package size", "unit size", "net weight", "net volume", "size", "package", "quantity"}) {
		feats = append(feats, "SC:PACK")
	}
	if containsAny(c.before, []string{"浓度", "conc", "mw", "分子量", "formula weight", "gross", "毛重", "shipping weight", "推荐用量", "反应体系", "add ", "加入", "每孔", "每管"}) {
		feats = append(feats, "PB:DISTRACTOR")
	}
	if containsAny(c.before, []string{"规格", "包装", "装量", "净含量", "size", "pack", "net weight", "net volume", "unit size", "quantity"}) {
		feats = append(feats, "PB:PACK_CUE")
	}
	if containsAny(c.before, []string{"buffer", "pbs", "tbs", "tbst", "lysis", "tris"}) && !c.isMult {
		feats = append(feats, "PB:BUFFER")
	}
	return dedupStrings(feats)
}

// --- General reagent helpers --------------------------------------------------

// isValidCAS validates a CAS Registry Number using the official check digit algorithm.
func isValidCAS(cas string) bool {
	parts := strings.Split(cas, "-")
	if len(parts) != 3 {
		return false
	}
	if len(parts[0]) < 2 || len(parts[0]) > 7 || len(parts[1]) != 2 || len(parts[2]) != 1 {
		return false
	}
	digits := parts[0] + parts[1]
	check, err := strconv.Atoi(parts[2])
	if err != nil {
		return false
	}
	sum := 0
	mult := 1
	for i := len(digits) - 1; i >= 0; i-- {
		d := digits[i]
		if d < '0' || d > '9' {
			return false
		}
		sum += int(d-'0') * mult
		mult++
	}
	return sum%10 == check
}

func normalizeLineText(s string) string {
	s = strings.ReplaceAll(s, "℃", "°C")
	s = strings.ReplaceAll(s, "°c", "°C")
	s = strings.ReplaceAll(s, "µ", "μ")
	s = strings.ReplaceAll(s, "：", ":")
	s = strings.ReplaceAll(s, "　", " ")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.ReplaceAll(s, "–", "-")
	s = strings.ReplaceAll(s, "—", "-")
	s = strings.ReplaceAll(s, "～", "~")
	return strings.TrimSpace(s)
}

func setField(p *ReagentProfile, key string, prov FieldProvenance, overwrite bool) bool {
	if p.Sources == nil {
		p.Sources = make(map[string]FieldProvenance)
	}
	if _, exists := p.Sources[key]; exists && !overwrite {
		return false
	}
	p.Sources[key] = prov
	return true
}

func provRank(p FieldProvenance) int {
	switch p {
	case ProvAPI:
		return 4
	case ProvJSONLD:
		return 3
	case ProvURLRule:
		return 2
	case ProvKBModel:
		return 1
	default:
		return 0
	}
}

func shouldOverwrite(existing FieldProvenance, hasVal bool, incoming FieldProvenance) bool {
	if !hasVal {
		return true
	}
	return provRank(incoming) > provRank(existing)
}

func canonicalVendor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	for _, v := range vendorAliases {
		for _, a := range v.aliases {
			if strings.Contains(lower, a) {
				// Avoid matching short 3-letter alias "cst"/"neb"/"mce" inside unrelated words.
				if len(a) <= 4 && !hasWordBoundary(lower, a) {
					continue
				}
				return v.canonical
			}
		}
	}
	return s
}

func detectVendorInText(s string) string {
	lower := strings.ToLower(s)
	for _, v := range vendorAliases {
		for _, a := range v.aliases {
			if len(a) <= 4 {
				if hasWordBoundary(lower, a) {
					return v.canonical
				}
			} else if strings.Contains(lower, a) {
				return v.canonical
			}
		}
	}
	return ""
}

func hasWordBoundary(s, sub string) bool {
	idx := 0
	for {
		pos := strings.Index(s[idx:], sub)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(sub)
		leftOK := start == 0 || !isASCIILetterOrDigit(s[start-1])
		rightOK := end == len(s) || !isASCIILetterOrDigit(s[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isASCIILetterOrDigit(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func cleanProductTitle(s string) string {
	s = collapseSpaces(html.UnescapeString(strings.TrimSpace(s)))
	if s == "" {
		return ""
	}
	s = strings.TrimSpace(reTitleVendorSfx.ReplaceAllString(s, ""))
	return strings.Trim(s, " |-–—·")
}

// --- Public entrypoints -------------------------------------------------------

// ExtractReagentFromHTML extracts a ReagentProfile from a vendor product HTML
// page: first Step 2A (JSON-LD schema.org/Product + OpenGraph/meta + URL rule),
// then Step 2B (trained quantized int8 KB extractor over DOM key-value rows).
func ExtractReagentFromHTML(htmlBytes []byte, pageURL string) ReagentProfile {
	p := ReagentProfile{
		Sources: make(map[string]FieldProvenance),
	}
	if len(htmlBytes) > 256*1024 {
		htmlBytes = htmlBytes[:256*1024]
	}

	usedJSONLD := false
	usedKB := false

	// Local URL rule first (vendor / catalogNo / productUrl).
	if strings.TrimSpace(pageURL) != "" {
		p.ProductURL = strings.TrimSpace(pageURL)
		setField(&p, "productUrl", ProvURLRule, true)
		if cls := parseProductURL(pageURL); cls.Vendor != "" || cls.CatalogNo != "" {
			if cls.Vendor != "" {
				p.Vendor = cls.Vendor
				setField(&p, "vendor", ProvURLRule, true)
			}
			if cls.CatalogNo != "" {
				p.CatalogNo = cls.CatalogNo
				setField(&p, "catalogNo", ProvURLRule, true)
			}
		}
	}

	// Step 2A: JSON-LD (extracted BEFORE stripping <script>!).
	var supplementalText []string
	products := ExtractJSONLDProducts(htmlBytes)
	for _, prod := range products {
		usedJSONLD = true
		applyJSONLDProduct(&p, prod, &supplementalText)
	}

	// Step 2A: OpenGraph / meta description.
	meta := ExtractMetaTags(htmlBytes)
	if meta != nil {
		if p.Name == "" {
			if og := cleanProductTitle(meta["og:title"]); og != "" {
				p.Name = og
				setField(&p, "name", ProvJSONLD, true)
				usedJSONLD = true
			}
		}
		if p.Vendor == "" {
			for _, k := range []string{"product:brand", "og:brand", "og:site_name"} {
				if v := strings.TrimSpace(meta[k]); v != "" {
					if cv := canonicalVendor(v); cv != "" {
						p.Vendor = cv
						setField(&p, "vendor", ProvJSONLD, true)
						usedJSONLD = true
						break
					}
				}
			}
		}
		if desc := meta["og:description"]; desc != "" {
			supplementalText = append(supplementalText, desc)
		} else if desc := meta["description"]; desc != "" {
			supplementalText = append(supplementalText, desc)
		}
	}

	// Extract SDS links from <a> elements before stripping tags.
	if sds := extractSDSLinkFromHTML(htmlBytes, pageURL); sds != "" && p.SDSURL == "" {
		p.SDSURL = sds
		setField(&p, "sdsUrl", ProvKBModel, true)
		usedKB = true
	}

	// Fallback title from <h1> or <title> when JSON-LD / OG had none.
	if p.Name == "" {
		if m := reH1Tag.FindSubmatch(htmlBytes); m != nil {
			if h1 := cleanProductTitle(stripHTMLTags(string(m[1]))); h1 != "" {
				p.Name = h1
				setField(&p, "name", ProvKBModel, true)
				usedKB = true
			}
		}
	}
	if p.Name == "" {
		if m := reTitleTag.FindSubmatch(htmlBytes); m != nil {
			if tt := cleanProductTitle(stripHTMLTags(string(m[1]))); tt != "" {
				p.Name = tt
				setField(&p, "name", ProvKBModel, true)
				usedKB = true
			}
		}
	}

	// Step 2B: Convert DOM to key-value lines and run trained quantized KB models.
	lines := htmlToKVLines(htmlBytes)
	for _, s := range supplementalText {
		lines = append(lines, splitNormalizedLines(s)...)
	}
	if extractKBFieldsInto(&p, lines, ProvKBModel) {
		usedKB = true
	}

	// Clean empty provenance map if nothing populated.
	if len(p.Sources) == 0 {
		p.Sources = nil
	}
	switch {
	case usedJSONLD && usedKB:
		p.SourceLabel = "JSON-LD + KB解析"
	case usedJSONLD:
		p.SourceLabel = "JSON-LD"
	case usedKB:
		p.SourceLabel = "KB解析"
	case p.Vendor != "" || p.CatalogNo != "":
		p.SourceLabel = "URL规则解析"
	}
	return p
}

// ExtractReagentFromPastedText runs the pure-local trained KB extractor on raw
// text copied from a vendor product page in the browser. Zero network calls.
func ExtractReagentFromPastedText(raw string, pageURL string) ReagentProfile {
	p := ReagentProfile{
		Sources: make(map[string]FieldProvenance),
	}
	if len(raw) > 128*1024 {
		raw = raw[:128*1024]
	}
	if strings.TrimSpace(pageURL) != "" {
		p.ProductURL = strings.TrimSpace(pageURL)
		setField(&p, "productUrl", ProvURLRule, true)
		if cls := parseProductURL(pageURL); cls.Vendor != "" || cls.CatalogNo != "" {
			if cls.Vendor != "" {
				p.Vendor = cls.Vendor
				setField(&p, "vendor", ProvURLRule, true)
			}
			if cls.CatalogNo != "" {
				p.CatalogNo = cls.CatalogNo
				setField(&p, "catalogNo", ProvURLRule, true)
			}
		}
	}
	raw = splitFlattenedKVLines(raw)
	lines := splitNormalizedLines(raw)
	if len(lines) > 400 {
		lines = lines[:400]
	}

	// Detect high-frequency vendor Ctrl+A paste adapter and strip nav/footer noise
	// before feeding cleaned lines to the 19 KB trained extractor.
	adapterID, adapterName, adapterVendor := detectPasteAdapter(strings.ToLower(raw), pageURL)
	if cleaned := stripPasteNoiseLines(lines); len(cleaned) > 0 {
		lines = cleaned
	}
	if adapterVendor != "" && p.Vendor == "" {
		p.Vendor = adapterVendor
		setField(&p, "vendor", ProvKBModel, true)
	}

	extractKBFieldsInto(&p, lines, ProvKBModel)
	if adapterID != "" {
		extractVendorPasteExtras(adapterID, lines, &p)
		p.AdapterName = adapterName
		p.AdapterTier = AdapterTierPaste
	}

	// Explicit product name label or first clean heading line.
	if p.Name == "" {
		if nm := inferNameFromLines(lines); nm != "" {
			p.Name = nm
			setField(&p, "name", ProvKBModel, true)
		}
	}
	if p.SDSURL == "" {
		if m := reSDSURLInText.FindString(raw); m != "" {
			p.SDSURL = strings.TrimRight(m, ".,;)")
			setField(&p, "sdsUrl", ProvKBModel, true)
		}
	}
	if len(p.Sources) == 0 {
		p.Sources = nil
	}
	p.SourceLabel = "本地文本解析"
	return p
}

// --- JSON-LD Product mapping --------------------------------------------------

func applyJSONLDProduct(p *ReagentProfile, prod map[string]any, supplemental *[]string) {
	if nm := stringField(prod["name"]); nm != "" && shouldOverwrite(p.Sources["name"], p.Name != "", ProvJSONLD) {
		p.Name = cleanProductTitle(nm)
		setField(p, "name", ProvJSONLD, true)
	}
	for _, k := range []string{"sku", "mpn", "productID"} {
		if v := stringField(prod[k]); v != "" && shouldOverwrite(p.Sources["catalogNo"], p.CatalogNo != "", ProvJSONLD) {
			p.CatalogNo = strings.TrimSpace(v)
			setField(p, "catalogNo", ProvJSONLD, true)
			break
		}
	}
	if p.CatalogNo == "" {
		if offers, ok := prod["offers"].(map[string]any); ok {
			if sku := stringField(offers["sku"]); sku != "" {
				p.CatalogNo = strings.TrimSpace(sku)
				setField(p, "catalogNo", ProvJSONLD, true)
			}
		} else if arr, ok := prod["offers"].([]any); ok {
			for _, item := range arr {
				if om, ok := item.(map[string]any); ok {
					if sku := stringField(om["sku"]); sku != "" {
						p.CatalogNo = strings.TrimSpace(sku)
						setField(p, "catalogNo", ProvJSONLD, true)
						break
					}
				}
			}
		}
	}
	for _, k := range []string{"brand", "manufacturer"} {
		if bv := extractSchemaEntityName(prod[k]); bv != "" && shouldOverwrite(p.Sources["vendor"], p.Vendor != "", ProvJSONLD) {
			p.Vendor = canonicalVendor(bv)
			setField(p, "vendor", ProvJSONLD, true)
			break
		}
	}
	if desc := stringField(prod["description"]); desc != "" {
		*supplemental = append(*supplemental, html.UnescapeString(stripHTMLTags(desc)))
	}
	if u := stringField(prod["url"]); u != "" && strings.HasPrefix(strings.ToLower(u), "http") && p.ProductURL == "" {
		p.ProductURL = strings.TrimSpace(u)
		setField(p, "productUrl", ProvJSONLD, true)
	}
	if props, ok := prod["additionalProperty"].([]any); ok {
		for _, item := range props {
			pm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			key := strings.TrimSpace(stringField(pm["name"]))
			val := strings.TrimSpace(stringField(pm["value"]))
			if key == "" || val == "" {
				continue
			}
			line := normalizeLineText(key + ": " + val)
			// Feed through the exact same trained ML inference with ProvJSONLD trust.
			extractKBFieldsInto(p, []string{line}, ProvJSONLD)
		}
	}
}

func stringField(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		if t == math.Trunc(t) {
			return fmt.Sprintf("%.0f", t)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	default:
		return ""
	}
}

func extractSchemaEntityName(v any) string {
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case map[string]any:
		return stringField(t["name"])
	case []any:
		for _, item := range t {
			if s := extractSchemaEntityName(item); s != "" {
				return s
			}
		}
	}
	return ""
}

// --- HTML DOM -> key-value lines ----------------------------------------------

func extractSDSLinkFromHTML(htmlBytes []byte, pageURL string) string {
	matches := reAnchorTag.FindAllSubmatch(htmlBytes, -1)
	var baseURL *url.URL
	if pageURL != "" {
		baseURL, _ = url.Parse(pageURL)
	}
	for _, m := range matches {
		href := string(m[1])
		if href == "" {
			href = string(m[2])
		}
		if href == "" {
			href = string(m[3])
		}
		href = strings.TrimSpace(html.UnescapeString(href))
		if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.HasPrefix(href, "#") {
			continue
		}
		text := strings.ToLower(collapseSpaces(html.UnescapeString(stripHTMLTags(string(m[4])))))
		hrefL := strings.ToLower(href)
		if strings.Contains(text, "sds") ||
			strings.Contains(text, "msds") ||
			strings.Contains(text, "safety data sheet") ||
			strings.Contains(text, "安全技术说明书") ||
			strings.Contains(text, "安全说明书") ||
			strings.Contains(hrefL, "/sds") ||
			strings.Contains(hrefL, "/msds") ||
			strings.Contains(hrefL, "sds_") ||
			strings.Contains(hrefL, "msds_") {
			if u, err := url.Parse(href); err == nil {
				if baseURL != nil {
					return baseURL.ResolveReference(u).String()
				}
				return u.String()
			}
		}
	}
	return ""
}

func htmlToKVLines(htmlBytes []byte) []string {
	s := reHTMLComment.ReplaceAllString(string(htmlBytes), " ")
	s = reDropTagBlocks.ReplaceAllString(s, "\n")
	s = reCellSepTags.ReplaceAllString(s, "\t")
	// Keep <dd> inline with its preceding <dt>\t so "<dt>Size</dt><dd>100 μL</dd>" becomes "Size\t100 μL".
	s = reDDOpenTag.ReplaceAllString(s, " ")
	s = reRowBreakTags.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	lines := splitNormalizedLines(s)
	if len(lines) > 400 {
		lines = lines[:400]
	}
	return lines
}

// splitFlattenedKVLines recovers separate key-value lines when a single-line
// TextInput flattens pasted multi-line vendor text into spaces (e.g.
// "Name 货号: P0013B  CAS: 67-68-5 规格: 100 mL 保存条件: -20℃避光保存").
func splitFlattenedKVLines(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	inLines := strings.Split(raw, "\n")
	out := make([]string, 0, len(inLines))
	for _, ln := range inLines {
		if strings.Contains(ln, "\t") {
			out = append(out, ln)
			continue
		}
		norm := normalizeLineText(ln)
		locs := reInlineKVHeader.FindAllStringSubmatchIndex(norm, -1)
		if len(locs) < 2 {
			out = append(out, ln)
			continue
		}
		var starts []int
		for _, loc := range locs {
			// loc[2] is the start of capture group 1 (the header keyword itself).
			s := loc[2]
			if len(starts) == 0 || s > starts[len(starts)-1] {
				starts = append(starts, s)
			}
		}
		if len(starts) < 2 {
			out = append(out, ln)
			continue
		}
		if prefix := strings.TrimSpace(norm[:starts[0]]); prefix != "" {
			out = append(out, prefix)
		}
		for i, s := range starts {
			end := len(norm)
			if i+1 < len(starts) {
				end = starts[i+1]
			}
			if seg := strings.TrimSpace(strings.TrimRight(norm[s:end], ",，;；|")); seg != "" {
				out = append(out, seg)
			}
		}
	}
	return strings.Join(out, "\n")
}

func splitNormalizedLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	parts := strings.Split(raw, "\n")
	out := make([]string, 0, len(parts))
	for _, ln := range parts {
		ln = normalizeLineText(ln)
		// Preserve single tab key/value separator.
		if strings.Contains(ln, "\t") {
			segs := strings.Split(ln, "\t")
			cleaned := make([]string, 0, len(segs))
			for _, seg := range segs {
				seg = strings.Join(strings.Fields(seg), " ")
				if seg != "" {
					cleaned = append(cleaned, seg)
				}
			}
			if joined := strings.Join(cleaned, "\t"); joined != "" {
				out = append(out, joined)
			}
			continue
		}
		// Split pipe-delimited multi-field summary bars (e.g. "Cat: A | Size: 100 mL | Storage: 4°C").
		if strings.Contains(ln, "|") {
			pSegs := strings.Split(ln, "|")
			cleaned := make([]string, 0, len(pSegs))
			kvCount := 0
			for _, ps := range pSegs {
				ps = strings.Join(strings.Fields(ps), " ")
				if ps != "" {
					cleaned = append(cleaned, ps)
					if strings.Contains(ps, ":") {
						kvCount++
					}
				}
			}
			if len(cleaned) >= 2 && kvCount >= 2 {
				out = append(out, cleaned...)
				continue
			}
		}
		ln = strings.Join(strings.Fields(ln), " ")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

func splitClauses(line string) []string {
	norm := normalizeLineText(line)
	// Protect decimal points (e.g. 78.13) and common abbreviations (e.g. Cat. No.)
	s := reDecimalDot.ReplaceAllString(norm, "$1\x01$2")
	s = reAbbrevDot.ReplaceAllString(s, "$1\x01")
	s = reMWFW.ReplaceAllStringFunc(s, func(m string) string {
		return strings.ReplaceAll(m, ".", "\x01")
	})

	var out []string
	var cur strings.Builder
	rs := []rune(s)
	flush := func() {
		t := strings.TrimSpace(strings.ReplaceAll(cur.String(), "\x01", "."))
		if t != "" {
			out = append(out, t)
		}
		cur.Reset()
	}
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '。' || r == '；' || r == ';' || r == '|' {
			flush()
			continue
		}
		if r == '.' && (i+1 == len(rs) || rs[i+1] == ' ' || rs[i+1] == '\t') {
			flush()
			continue
		}
		cur.WriteRune(r)
	}
	flush()
	if len(out) == 0 {
		return []string{norm}
	}
	return out
}

// --- Core ML inference over document lines ------------------------------------

// extractKBFieldsInto runs the 4 compiled-in quantized int8 logistic regression
// models over lines, filling p with provenance prov. Returns true if at least
// one field was populated/upgraded.
func extractKBFieldsInto(p *ReagentProfile, lines []string, prov FieldProvenance) bool {
	if len(lines) == 0 {
		return false
	}
	changed := false

	var (
		bestTemp      string
		bestTempProb  float32 = 0.52
		bestPackQty   float64
		bestPackUnit  string
		bestPackNote  string
		bestPackProb  float32 = 0.50
		bestShelfDays int
		bestShelfProb float32
		bestOpenDays  int
		bestOpenProb  float32
		bestLightProb float32
		bestName      string
		bestCat       string
		bestVendor    string
		bestCAS       string
		bestRRID      string
		bestMW        string
		bestFormula   string
		bestSDS       string
	)

	for _, line := range lines {
		lineL := strings.ToLower(line)
		label, value, hasKV := parseKVLine(line)
		labelL := strings.ToLower(label)

		// Model 1: line-level semantic role classifier (8-class).
		roleFeats := extractMLTextFeatures(line, "", true)
		roleProbs := predictRoleProbs(roleFeats)

		// Clause-level Model 2 (storage_temp 6-class) & Model 3 (light_sensitive binary).
		clauseSrc := line
		if hasKV {
			clauseSrc = value
		}
		clauses := splitClauses(clauseSrc)
		lblOverride := ""
		if hasKV {
			lblOverride = label
		}
		for _, cl := range clauses {
			tempFeats := extractMLTextFeatures(cl, lblOverride, true)
			tempProbs := predictTempProbs(tempFeats)
			for c := 1; c < len(reagentTempLabels); c++ {
				if tempProbs[c] > bestTempProb {
					bestTempProb = tempProbs[c]
					bestTemp = reagentTempLabels[c]
				}
			}

			// Evaluate Model 3 on the clause. When a storage clause also embeds
			// shelf-life phrases via commas (e.g. "-20°C避光保存，有效期12个月，开封后30天内用完"),
			// also score the comma sub-clauses independently so shelf-life tokens
			// cannot dilute light-sensitivity confidence without breaking whole-clause
			// English negation context (e.g. "Store at 4°C..., not sensitive to light").
			lightFeats := extractMLTextFeatures(cl, lblOverride, false)
			if lp := predictLightProb(lightFeats); lp > bestLightProb {
				bestLightProb = lp
			}
			clLower := strings.ToLower(cl)
			if strings.ContainsAny(cl, ",，") && containsAny(clLower, []string{
				"有效期", "保质期", "质保期", "保存期限", "开封后", "拆封后", "复溶后",
				"shelf life", "expiration", "expiry", "after opening", "once opened",
			}) {
				for _, sub := range strings.FieldsFunc(cl, func(r rune) bool { return r == ',' || r == '，' }) {
					sub = strings.TrimSpace(sub)
					if sub == "" {
						continue
					}
					if lp := predictLightProb(extractMLTextFeatures(sub, lblOverride, false)); lp > bestLightProb {
						bestLightProb = lp
					}
				}
			}
		}

		// Model 4: pack-size candidate scorer (ranks every quantity span in line).
		for _, cand := range extractMLPackCandidates(line) {
			pf := extractMLPackFeatures(cand)
			pp := predictPackProb(pf)
			if pp > bestPackProb {
				bestPackProb = pp
				bestPackQty = cand.qty
				bestPackUnit = cand.unit
				bestPackNote = cand.note
			}
		}

		// Shelf life & opened shelf life gated by Model 1 role probabilities.
		pShelf := roleProbs[roleIdxShelf]
		pOpen := roleProbs[roleIdxOpened]
		isOpenedLine := containsAny(lineL, openedShelfCues)
		if isOpenedLine {
			if od := parseDurationDaysNear(line, true); od > 0 {
				scr := pOpen + 0.5
				if scr > bestOpenProb {
					bestOpenProb = scr
					bestOpenDays = od
				}
			}
			if ud := parseDurationDaysNear(line, false); ud > 0 &&
				(pShelf >= 0.15 || containsAny(lineL, []string{"有效期", "保质期", "质保期", "保存期限", "shelf", "expir"})) {
				scr := pShelf + 0.4
				if scr > bestShelfProb {
					bestShelfProb = scr
					bestShelfDays = ud
				}
			}
		} else {
			if ud := parseDurationDays(line); ud > 0 &&
				(pShelf >= 0.35 || pOpen >= 0.35 || containsAny(labelL, []string{"有效期", "保质期", "质保期", "shelf", "expir", "稳定期", "保存期限"})) {
				if containsAny(labelL, []string{"开封", "拆封", "复溶", "after opening", "once opened", "reconstitut"}) {
					if pOpen+0.2 > bestOpenProb {
						bestOpenProb = pOpen + 0.2
						bestOpenDays = ud
					}
				} else if pShelf > bestShelfProb {
					bestShelfProb = pShelf
					bestShelfDays = ud
				}
			}
		}

		// CAS (official check-digit validation)
		if bestCAS == "" {
			for _, m := range reCASCandidate.FindAllStringSubmatch(line, -1) {
				if isValidCAS(m[1]) {
					bestCAS = m[1]
					break
				}
			}
		}

		// RRID
		if bestRRID == "" {
			if m := reRRIDCandidate.FindStringSubmatch(line); m != nil {
				bestRRID = normalizeRRID(m[1])
			}
		}

		// MolecularWeight
		if bestMW == "" {
			if mw := extractMWFromLine(label, value, line, hasKV); mw != "" {
				bestMW = mw
			}
		}

		// MolecularFormula
		if bestFormula == "" {
			if fm := extractFormulaFromLine(label, value, line, hasKV); fm != "" {
				bestFormula = fm
			}
		}

		// CatalogNo (labeled or bottle-label colon-less form)
		if bestCat == "" {
			if hasKV && isCatalogLabel(labelL) {
				if cand := cleanCatalogValue(value); cand != "" {
					bestCat = cand
				}
			}
			if bestCat == "" {
				if cand := extractUnlabeledCatalog(line); cand != "" {
					bestCat = cand
				}
			}
		}

		// Vendor (labeled or alias match)
		if bestVendor == "" {
			if hasKV && isVendorLabel(labelL) {
				if cv := canonicalVendor(value); cv != "" && len([]rune(cv)) <= 40 {
					bestVendor = cv
				}
			} else if v := detectVendorInText(line); v != "" {
				bestVendor = v
			}
		}

		// Name (explicitly labeled)
		if bestName == "" && hasKV && isNameLabel(labelL) {
			if nm := cleanProductTitle(value); nm != "" && len([]rune(nm)) <= 120 {
				bestName = nm
			}
		}

		// SDS URL in text
		if bestSDS == "" {
			if m := reSDSURLInText.FindString(line); m != "" {
				bestSDS = strings.TrimRight(m, ".,;)")
			}
		}
	}

	if bestName != "" && shouldOverwrite(p.Sources["name"], p.Name != "", prov) {
		p.Name = bestName
		setField(p, "name", prov, true)
		changed = true
	}
	if bestVendor != "" && shouldOverwrite(p.Sources["vendor"], p.Vendor != "", prov) {
		p.Vendor = bestVendor
		setField(p, "vendor", prov, true)
		changed = true
	}
	if bestCat != "" && shouldOverwrite(p.Sources["catalogNo"], p.CatalogNo != "", prov) {
		p.CatalogNo = bestCat
		setField(p, "catalogNo", prov, true)
		changed = true
	}
	if bestCAS != "" && shouldOverwrite(p.Sources["cas"], p.CAS != "", prov) {
		p.CAS = bestCAS
		setField(p, "cas", prov, true)
		changed = true
	}
	if bestRRID != "" && shouldOverwrite(p.Sources["rrid"], p.RRID != "", prov) {
		p.RRID = bestRRID
		setField(p, "rrid", prov, true)
		changed = true
	}
	if bestFormula != "" && shouldOverwrite(p.Sources["molecularFormula"], p.MolecularFormula != "", prov) {
		p.MolecularFormula = bestFormula
		setField(p, "molecularFormula", prov, true)
		changed = true
	}
	if bestMW != "" && shouldOverwrite(p.Sources["mw"], p.MolecularWeight != "", prov) {
		p.MolecularWeight = bestMW
		setField(p, "mw", prov, true)
		changed = true
	}
	if bestTemp != "" && shouldOverwrite(p.Sources["storageTemp"], p.StorageTemp != "", prov) {
		p.StorageTemp = bestTemp
		setField(p, "storageTemp", prov, true)
		changed = true
	}
	if bestLightProb >= 0.55 && shouldOverwrite(p.Sources["lightSensitive"], p.LightSensitive, prov) {
		p.LightSensitive = true
		setField(p, "lightSensitive", prov, true)
		changed = true
	}
	if bestPackUnit != "" && bestPackQty > 0 && shouldOverwrite(p.Sources["packQty"], p.PackUnit != "", prov) {
		p.PackQty = bestPackQty
		p.PackUnit = bestPackUnit
		if bestPackNote != "" {
			p.VolumeNote = bestPackNote
		}
		setField(p, "packQty", prov, true)
		changed = true
	}
	if bestShelfDays > 0 && shouldOverwrite(p.Sources["shelfLifeDays"], p.ShelfLifeDays > 0, prov) {
		p.ShelfLifeDays = bestShelfDays
		setField(p, "shelfLifeDays", prov, true)
		changed = true
	}
	if bestOpenDays > 0 && shouldOverwrite(p.Sources["openedShelfLifeDays"], p.OpenedShelfLifeDays > 0, prov) {
		p.OpenedShelfLifeDays = bestOpenDays
		setField(p, "openedShelfLifeDays", prov, true)
		changed = true
	}
	if bestSDS != "" && shouldOverwrite(p.Sources["sdsUrl"], p.SDSURL != "", prov) {
		p.SDSURL = bestSDS
		setField(p, "sdsUrl", prov, true)
		changed = true
	}
	return changed
}

func parseKVLine(line string) (label, value string, ok bool) {
	if idx := strings.IndexByte(line, '\t'); idx > 0 {
		l := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if l != "" && v != "" && len([]rune(l)) <= 36 {
			return l, v, true
		}
	}
	if m := reKVLineLabel.FindStringSubmatch(line); m != nil {
		l := strings.TrimSpace(m[1])
		v := strings.TrimSpace(m[2])
		// Exclude URLs like "https://..."
		if strings.EqualFold(l, "http") || strings.EqualFold(l, "https") {
			return "", "", false
		}
		if l != "" && v != "" {
			return l, v, true
		}
	}
	return "", "", false
}

func normalizePackUnit(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "μl", "µl", "ul":
		return "μL"
	case "ml":
		return "mL"
	case "l":
		return "L"
	case "mg":
		return "mg"
	case "g":
		return "g"
	case "kg":
		return "kg"
	case "u", "unit", "units":
		return "U"
	case "t", "rxn", "rxns", "reaction", "reactions", "test", "tests", "prep", "preps", "次":
		return "T"
	case "vial", "vials", "tube", "tubes", "管", "支":
		return "管"
	case "kit", "kits", "box", "盒", "套":
		return "盒"
	default:
		return ""
	}
}

func parseDurationDaysNear(line string, opened bool) int {
	lower := strings.ToLower(line)
	splitPos := -1
	for _, cue := range openedShelfCues {
		if idx := strings.Index(lower, cue); idx >= 0 {
			if splitPos < 0 || idx < splitPos {
				splitPos = idx
			}
		}
	}
	if splitPos < 0 {
		if opened {
			return 0
		}
		return parseDurationDays(line)
	}
	if opened {
		return parseDurationDays(lower[splitPos:])
	}
	return parseDurationDays(lower[:splitPos])
}

func parseDurationDays(s string) int {
	m := reDuration.FindStringSubmatch(strings.ToLower(s))
	if m == nil {
		return 0
	}
	num := parseNumOrChinese(m[1])
	if num <= 0 {
		return 0
	}
	unit := strings.ReplaceAll(m[2], " ", "")
	switch {
	case strings.HasPrefix(unit, "年") || strings.HasPrefix(unit, "year") || strings.HasPrefix(unit, "yr"):
		return int(math.Round(num * 365))
	case strings.Contains(unit, "月") || strings.HasPrefix(unit, "month") || strings.HasPrefix(unit, "mo"):
		return int(math.Round(num * 30))
	case strings.HasPrefix(unit, "周") || strings.HasPrefix(unit, "week") || strings.HasPrefix(unit, "wk"):
		return int(math.Round(num * 7))
	case strings.HasPrefix(unit, "天") || strings.HasPrefix(unit, "日") || strings.HasPrefix(unit, "day"):
		return int(math.Round(num))
	default:
		return 0
	}
}

func parseNumOrChinese(s string) float64 {
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		return v
	}
	switch s {
	case "半":
		return 0.5
	case "一":
		return 1
	case "二", "两":
		return 2
	case "三":
		return 3
	case "四":
		return 4
	case "五":
		return 5
	case "六":
		return 6
	case "七":
		return 7
	case "八":
		return 8
	case "九":
		return 9
	case "十":
		return 10
	case "十二":
		return 12
	case "十八":
		return 18
	case "二十四":
		return 24
	default:
		return 0
	}
}

func extractMWFromLine(label, value, line string, hasKV bool) string {
	labelL := strings.ToLower(label)
	if hasKV && (strings.Contains(labelL, "分子量") ||
		strings.Contains(labelL, "molecular weight") ||
		strings.Contains(labelL, "formula weight") ||
		strings.Contains(labelL, "摩尔质量") ||
		strings.Contains(labelL, "kda") ||
		labelL == "mw" || labelL == "m.w." || labelL == "f.w.") {
		mw := formatMWMatch(value)
		if mw != "" && strings.Contains(labelL, "kda") && strings.HasSuffix(mw, " g/mol") {
			return strings.TrimSuffix(mw, " g/mol") + " kDa"
		}
		return mw
	}
	lower := strings.ToLower(line)
	for _, kw := range []string{"分子量", "摩尔质量", "molecular weight", "formula weight", "mw:", "m.w.:", "mw ", "fw:", "f.w.:"} {
		if idx := strings.Index(lower, kw); idx >= 0 {
			rest := line[idx+len(kw):]
			if mw := formatMWMatch(rest); mw != "" {
				return mw
			}
		}
	}
	return ""
}

func formatMWMatch(s string) string {
	m := reMWVal.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	val := m[1]
	unit := strings.ToLower(m[2])
	switch unit {
	case "kda":
		return val + " kDa"
	case "da", "dalton", "daltons", "g/mol", "":
		return val + " g/mol"
	default:
		return val + " g/mol"
	}
}

func extractFormulaFromLine(label, value, line string, hasKV bool) string {
	labelL := strings.ToLower(label)
	if hasKV && (strings.Contains(labelL, "分子式") ||
		strings.Contains(labelL, "molecular formula") ||
		strings.Contains(labelL, "chemical formula") ||
		strings.Contains(labelL, "化学式") ||
		labelL == "formula") {
		if m := reFormulaVal.FindStringSubmatch(value); m != nil {
			return strings.TrimSpace(m[1])
		}
	}
	return ""
}

func isCatalogLabel(labelL string) bool {
	return containsAny(labelL, []string{
		"货号", "产品编号", "目录号", "编号", "cat#", "cat. no", "cat no",
		"catalog", "catalogue", "product #", "product no", "product id",
		"item #", "item no", "sku", "ref#", "订购编号",
	})
}

func isVendorLabel(labelL string) bool {
	return containsAny(labelL, []string{
		"品牌", "厂商", "厂家", "供应商", "生产商", "brand", "vendor",
		"manufacturer", "supplier",
	})
}

func isNameLabel(labelL string) bool {
	return containsAny(labelL, []string{
		"产品名称", "试剂名称", "商品名称", "名称", "product name", "reagent name",
	})
}

func cleanCatalogValue(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "#")
	fields := strings.Fields(v)
	if len(fields) == 0 {
		return ""
	}
	tok := strings.Trim(fields[0], ",;()（）")
	if len(tok) < 3 || len(tok) > 32 {
		return ""
	}
	return tok
}

func extractUnlabeledCatalog(line string) string {
	norm := normalizeLineText(line)
	badTokens := map[string]bool{
		"see": true, "label": true, "bottle": true, "vial": true, "tube": true,
		"no": true, "number": true, "na": true, "n/a": true, "none": true, "tbd": true,
	}
	if m := reUnlabeledCatalog.FindStringSubmatch(norm); m != nil {
		cand := strings.Trim(strings.TrimPrefix(m[1], "#"), ",.;:()（）")
		if len(cand) >= 3 && len(cand) <= 32 && hasDigit(cand) && !badTokens[strings.ToLower(cand)] {
			return cand
		}
	}
	for _, loc := range reHashCatalog.FindAllStringSubmatchIndex(norm, -1) {
		cand := norm[loc[2]:loc[3]]
		// Do not mistake "Lot #12345" / "Batch #12345" / "批号 #12345" for a catalog number.
		prefixStart := loc[0] - 18
		if prefixStart < 0 {
			prefixStart = 0
		}
		for prefixStart > 0 && (norm[prefixStart]&0xC0) == 0x80 {
			prefixStart--
		}
		prefix := strings.ToLower(strings.TrimSpace(norm[prefixStart:loc[0]]))
		if strings.HasSuffix(prefix, "lot") ||
			strings.HasSuffix(prefix, "batch") ||
			strings.HasSuffix(prefix, "control") ||
			strings.HasSuffix(prefix, "order") ||
			strings.HasSuffix(prefix, "po") ||
			strings.HasSuffix(prefix, "批号") {
			continue
		}
		if len(cand) >= 3 && len(cand) <= 32 && hasDigit(cand) {
			return cand
		}
	}
	return ""
}

func isCompanyOrVendorHeader(ln string) bool {
	lower := strings.ToLower(strings.TrimSpace(ln))
	companyCues := []string{
		"有限公司", "股份有限公司", "集团", "试剂公司", "生物科技", "生物技术", "生化科技",
		"化学试剂", "科技发展", "医药科技", "co., ltd", "co.,ltd", "co. ltd",
		"inc.", "llc", "gmbh", "corp.", "corporation", "biotech", "biotechnology",
		"biosciences", "scientific", "technologies", "biochemical",
	}
	if containsAny(lower, companyCues) {
		return true
	}
	// Strip punctuation/spaces and reject lines that are solely a known vendor name/alias.
	trimmed := strings.Trim(lower, " \t®™©·|-–—.,()（）")
	for _, v := range vendorAliases {
		if trimmed == strings.ToLower(v.canonical) {
			return true
		}
		for _, a := range v.aliases {
			if trimmed == a {
				return true
			}
		}
	}
	return false
}

func inferNameFromLines(lines []string) string {
	skip := []string{
		"货号", "规格", "保存", "储存", "存储", "有效期", "保质期", "批号", "生产日期", "净含量", "包装",
		"cas", "分子量", "分子式", "catalog", "cat#", "cat.", "cat ", "item no", "sku",
		"size", "storage", "store at", "shelf life", "molecular", "lot ", "batch ", "exp ", "expiry",
		"homepage", "首页", "登录", "注册", "购物车", "联系我们", "返回",
		"http://", "https://", "www.", "tel:", "电话", "地址", "©", "certificate of analysis",
	}
	for _, ln := range lines {
		if strings.Contains(ln, "\t") || strings.Contains(ln, ":") {
			continue
		}
		lower := strings.ToLower(ln)
		if containsAny(lower, skip) {
			continue
		}
		if isCompanyOrVendorHeader(ln) {
			continue
		}
		if reOnlyPackSizeLine.MatchString(ln) || reOnlyGradeLine.MatchString(ln) {
			continue
		}
		if reHashCatalog.MatchString(ln) && len(strings.Fields(ln)) <= 1 {
			continue
		}
		n := len([]rune(ln))
		if n >= 2 && n <= 80 {
			return cleanProductTitle(ln)
		}
	}
	return ""
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
