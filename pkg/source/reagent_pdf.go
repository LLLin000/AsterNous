package source

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const noticePDFScannedFallback = "该 PDF 为扫描图片或加密字库，暂无法直接提取文字；可在浏览器复制网页文字粘贴到此框离线解析"

// ExtractReagentFromPDF extracts structured reagent/COA fields from a local PDF
// datasheet, COA, or SDS with zero network calls and zero external dependencies.
// It reuses ExtractPDFText (including UTF-16BE BOM and /ToUnicode CMap decoding),
// all 9 vendor paste adapters, and the 19 KB quantized KB extractor, plus
// extracts COA-specific LotNo and normalized YYYY-MM-DD ExpiresOn.
func ExtractReagentFromPDF(pdfBytes []byte, filename string) (ReagentProfile, error) {
	fnVendor, fnCat := parseReagentHintsFromFilename(filename)
	text, readable, _ := ExtractPDFText(pdfBytes)
	meaningful := countMeaningfulPDFRunes(text)
	if len(pdfBytes) > 0 && readable && meaningful >= 8 {
		prof := extractReagentProfileFromPDFText(text, filename)
		// Allow ultra-short valid label/sticker PDFs (e.g. "Batch: B2902 | Exp: 02/2029")
		// whenever concrete COA/reagent fields were extracted.
		if meaningful >= 20 || prof.LotNo != "" || prof.ExpiresOn != "" || prof.CAS != "" || prof.StorageTemp != "" || prof.PackUnit != "" {
			return prof, nil
		}
	}

	p := ReagentProfile{
		Vendor:         fnVendor,
		CatalogNo:      fnCat,
		AdapterName:    "说明书 PDF",
		AdapterTier:    AdapterTierPaste,
		SourceLabel:    "PDF 说明书解析",
		NeedsTextPaste: true,
		Notice:         noticePDFScannedFallback,
	}
	sources := map[string]FieldProvenance{}
	if fnVendor != "" {
		sources["vendor"] = ProvURLRule
	}
	if fnCat != "" {
		sources["catalogNo"] = ProvURLRule
	}
	if len(sources) > 0 {
		p.Sources = sources
	}
	return p, nil
}

func extractReagentProfileFromPDFText(text, filename string) ReagentProfile {
	cleaned := cleanPDFNoiseText(text)
	p := ExtractReagentFromPastedText(cleaned, "")

	fnVendor, fnCat := parseReagentHintsFromFilename(filename)
	if p.Vendor == "" && fnVendor != "" {
		p.Vendor = fnVendor
		setField(&p, "vendor", ProvURLRule, true)
	}
	if p.CatalogNo == "" && fnCat != "" {
		p.CatalogNo = fnCat
		setField(&p, "catalogNo", ProvURLRule, true)
	}

	lines := splitNormalizedLines(splitFlattenedKVLines(cleaned))
	if lot := extractCOALotNo(lines); lot != "" {
		p.LotNo = lot
		setField(&p, "lotNo", ProvKBModel, true)
	}
	if exp := extractCOAExpiresOn(lines); exp != "" {
		p.ExpiresOn = exp
		setField(&p, "expiresOn", ProvKBModel, true)
	}

	// Build transparent PDF adapter label reusing matched vendor short name when present.
	adapterName := "说明书 PDF · 本地解析"
	if p.AdapterName != "" {
		if idx := strings.Index(p.AdapterName, " · "); idx > 0 {
			adapterName = p.AdapterName[:idx] + " · 说明书 PDF"
		}
	} else if p.Vendor != "" {
		adapterName = p.Vendor + " · 说明书 PDF"
	}
	p.AdapterName = adapterName
	p.AdapterTier = AdapterTierDirect
	p.SourceLabel = "PDF 说明书解析"
	return p
}

func countMeaningfulPDFRunes(s string) int {
	n := 0
	for _, r := range s {
		if isCJK(r) || isASCIIAlnumRune(r) {
			n++
		}
	}
	return n
}

var (
	rePDFPageLine  = regexp.MustCompile(`(?i)^\s*(?:page\s+\d+(?:\s*(?:of|/)\s*\d+)?|第\s*\d+\s*页(?:\s*共\s*\d+\s*页)?|[-–—]?\s*\d+\s*[-–—]?)\s*$`)
	rePDFDocIgnore = regexp.MustCompile(`(?i)^\s*(?:coa|sds|msds|pdf|datasheet|manual|spec|specification|protocol|certificate|analysis|lot|batch|ver|version|rev|cn|en|zh|v\d+|cst|cellsignal|beyotime|vazyme|solarbio|servicebio|aladdin|macklin|sangon|sinopharm|mindray|titan|bidepharm|sigma|aldrich|merck|thermo|thermofisher|invitrogen|gibco|abcam|mce|medchemexpress|takara|neb|biolegend|addgene|atcc|yeasen|tiangen|transgen|proteintech|selleck|abbkine|abclonal|scbt)\s*$`)
	reFNCatPattern = regexp.MustCompile(`(?i)^(?:HY-[A-Za-z0-9]+|ab\d{3,7}|sc-\d{3,7}[A-Za-z]*|[A-Za-z]{1,4}\d{3,7}(?:[-]\d{1,4}|[A-Za-z0-9]{0,2})|\d{4,6})$`)
	reFNDate8      = regexp.MustCompile(`^(?:19|20)\d{6}$`)
)

func cleanPDFNoiseText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	inLines := strings.Split(raw, "\n")
	out := make([]string, 0, len(inLines))
	for _, ln := range inLines {
		s := strings.TrimSpace(ln)
		if s == "" {
			continue
		}
		if rePDFPageLine.MatchString(s) {
			continue
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

func parseReagentHintsFromFilename(filename string) (vendor, catalogNo string) {
	base := strings.TrimSpace(filepath.Base(filename))
	if base == "" || base == "." || base == "/" {
		return "", ""
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if stem == "" {
		return "", ""
	}
	// Detect vendor name inside filename.
	vendor = detectVendorInText(strings.ReplaceAll(strings.ReplaceAll(stem, "_", " "), "-", " "))

	// Split on underscores and whitespace while keeping hyphens inside catalog codes
	// (e.g. "Vazyme_Q711-02_20260318" -> ["Vazyme", "Q711-02", "20260318"];
	// "CST_4060_datasheet" -> ["CST", "4060", "datasheet"]).
	tokens := strings.FieldsFunc(stem, func(r rune) bool {
		return r == '_' || r == ' ' || r == '\t'
	})
	for _, tok := range tokens {
		tok = strings.Trim(tok, "-.()（）[]")
		if tok == "" || rePDFDocIgnore.MatchString(tok) || reFNDate8.MatchString(tok) {
			continue
		}
		if !reFNCatPattern.MatchString(tok) {
			continue
		}
		if !hasDigit(tok) || !hasASCIILetter(tok) {
			// Allow pure 4-6 digit catalog ID only when vendor is CST or Addgene.
			if (vendor == "Cell Signaling Technology" || vendor == "Addgene") && len(tok) >= 4 && len(tok) <= 6 {
				return vendor, tok
			}
			continue
		}
		catalogNo = tok
		break
	}
	return vendor, catalogNo
}

// --- COA-specific extractors: LotNo & normalized YYYY-MM-DD ExpiresOn --------

var (
	reCOALotLine  = regexp.MustCompile(`(?i)(?:^|[\s,，;；|])(?:production\s+lot|lot\s*(?:no\.?|number|#)|batch\s*(?:no\.?|number|#)|control\s*(?:no\.?|number|#)|lot|batch|control|生产批号|产品批号|批次号|货批号|控制号|批号)\s*[:：#]?\s*([A-Za-z0-9][A-Za-z0-9_./-]{1,28})`)
	reCOALotLabel = regexp.MustCompile(`(?i)^\s*(?:production\s+lot|lot\s*(?:no\.?|number|#)|batch\s*(?:no\.?|number|#)|control\s*(?:no\.?|number|#)|lot|batch|生产批号|产品批号|批次号|货批号|控制号|批号)\s*[:：#]?\s*$`)
	reCOALotToken = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_./-]{1,28})$`)
	reCOALotBad   = map[string]bool{
		"see": true, "label": true, "bottle": true, "vial": true, "tube": true,
		"box": true, "package": true, "shown": true, "on": true, "number": true,
		"no": true, "date": true, "code": true, "na": true, "n/a": true, "tbd": true,
	}

	reCOAExpCue   = regexp.MustCompile(`(?i)(?:expiration\s+date|expiry\s+date|exp\.?\s*date|retest\s+date|retest|best\s+before|use\s+by|valid\s+until|expiration|expiry|exp\.?|有效期至|保质期至|失效日期|到期日期|到期日|截止日期|有效期限|复验日期|复检日期)`)
	reDateYMD     = regexp.MustCompile(`\b((?:199|20\d|210)\d)\s*[-/.年]\s*(0?[1-9]|1[0-2])\s*[-/.月]\s*(0?[1-9]|[12]\d|3[01])\s*日?\b`)
	reDateYMCN    = regexp.MustCompile(`((?:199|20\d|210)\d)\s*年\s*(0?[1-9]|1[0-2])\s*月`)
	reDateMY      = regexp.MustCompile(`\b(0?[1-9]|1[0-2])\s*[/.-]\s*((?:199|20\d|210)\d)\b`)
	reDateMY2     = regexp.MustCompile(`\b(0?[1-9]|1[0-2])\s*/\s*(\d{2})\b`)
	reDateYM      = regexp.MustCompile(`\b((?:199|20\d|210)\d)\s*[/.-]\s*(0?[1-9]|1[0-2])\b`)
	reDateMonYear = regexp.MustCompile(`(?i)\b(?:(0?[1-9]|[12]\d|3[01])[\s./-]+)?(jan|feb|mar|apr|may|jun|jul|aug|sep|sept|oct|nov|dec)[a-z]*\.?[\s./-]+(?:(0?[1-9]|[12]\d|3[01]),?[\s./-]+)?((?:199|20\d|210)\d)\b`)
)

func extractCOALotNo(lines []string) string {
	for i, ln := range lines {
		if m := reCOALotLine.FindStringSubmatch(ln); m != nil {
			cand := strings.Trim(strings.TrimSpace(m[1]), ",.;:()（）")
			if !reCOALotBad[strings.ToLower(cand)] && hasDigit(cand) {
				return cand
			}
		}
		// Two-column PDF split line: "Lot No.:" followed by value on next line
		// (or after one interleaved label-only line like "Storage:").
		if reCOALotLabel.MatchString(ln) {
			for k := 1; k <= 2 && i+k < len(lines); k++ {
				candLine := strings.TrimSpace(lines[i+k])
				if k == 1 && (strings.HasSuffix(candLine, ":") || strings.HasSuffix(candLine, "：")) {
					continue
				}
				next := strings.Trim(candLine, ",.;:()（）")
				if reCOALotToken.MatchString(next) && !reCOALotBad[strings.ToLower(next)] && hasDigit(next) {
					return next
				}
				break
			}
		}
	}
	return ""
}

func extractCOAExpiresOn(lines []string) string {
	for i, ln := range lines {
		loc := reCOAExpCue.FindStringIndex(ln)
		if loc == nil {
			continue
		}
		tail := strings.TrimSpace(strings.TrimLeft(ln[loc[1]:], ":："))
		if tail != "" {
			if d := parseNormalizedExpiryDate(tail); d != "" {
				return d
			}
		}
		// Two-column PDF split line: "Expiry Date:" followed by "2028-06-30" on next line.
		if i+1 < len(lines) {
			if d := parseNormalizedExpiryDate(strings.TrimSpace(lines[i+1])); d != "" {
				return d
			}
		}
	}
	return ""
}

func parseNormalizedExpiryDate(s string) string {
	// 1. YYYY-MM-DD / YYYY/MM/DD / YYYY.MM.DD / YYYY年MM月DD日
	if m := reDateYMD.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		d, _ := strconv.Atoi(m[3])
		if isValidYMD(y, mo, d) {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	// 2. YYYY年MM月 -> last day of month
	if m := reDateYMCN.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if d := lastDayOfMonth(y, mo); d > 0 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	// 3. Mon YYYY / DD Mon YYYY / Mon DD, YYYY
	if m := reDateMonYear.FindStringSubmatch(s); m != nil {
		mo := parseShortMonth(m[2])
		y, _ := strconv.Atoi(m[4])
		if mo > 0 {
			d := 0
			if m[1] != "" {
				d, _ = strconv.Atoi(m[1])
			} else if m[3] != "" {
				d, _ = strconv.Atoi(m[3])
			} else {
				d = lastDayOfMonth(y, mo)
			}
			if isValidYMD(y, mo, d) {
				return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
			}
		}
	}
	// 4. MM/YYYY -> last day of month (standard COA shorthand like "Exp: 06/2028")
	if m := reDateMY.FindStringSubmatch(s); m != nil {
		mo, _ := strconv.Atoi(m[1])
		y, _ := strconv.Atoi(m[2])
		if d := lastDayOfMonth(y, mo); d > 0 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	// 5. YYYY-MM / YYYY/MM -> last day of month
	if m := reDateYM.FindStringSubmatch(s); m != nil {
		y, _ := strconv.Atoi(m[1])
		mo, _ := strconv.Atoi(m[2])
		if d := lastDayOfMonth(y, mo); d > 0 {
			return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
		}
	}
	// 6. 2-digit year MM/YY (e.g. "Exp: 03/28" -> "2028-03-31").
	if m := reDateMY2.FindStringSubmatch(s); m != nil {
		mo, _ := strconv.Atoi(m[1])
		yy, _ := strconv.Atoi(m[2])
		if yy >= 20 && yy <= 99 {
			y := 2000 + yy
			if d := lastDayOfMonth(y, mo); d > 0 {
				return fmt.Sprintf("%04d-%02d-%02d", y, mo, d)
			}
		}
	}
	return ""
}

func parseShortMonth(mon string) int {
	switch strings.ToLower(strings.TrimSuffix(mon, ".")) {
	case "jan":
		return 1
	case "feb":
		return 2
	case "mar":
		return 3
	case "apr":
		return 4
	case "may":
		return 5
	case "jun":
		return 6
	case "jul":
		return 7
	case "aug":
		return 8
	case "sep", "sept":
		return 9
	case "oct":
		return 10
	case "nov":
		return 11
	case "dec":
		return 12
	default:
		return 0
	}
}

func lastDayOfMonth(y, m int) int {
	if y < 1990 || y > 2100 || m < 1 || m > 12 {
		return 0
	}
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func isValidYMD(y, m, d int) bool {
	maxD := lastDayOfMonth(y, m)
	return maxD > 0 && d >= 1 && d <= maxD
}
