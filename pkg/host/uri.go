package host

import (
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultQueryLimit is the default page size for collection queries when no
// explicit `limit` query parameter is supplied.
const DefaultQueryLimit = 30

// SelectorKind classifies the addressing mode of a canonical AsterLab URI.
type SelectorKind string

const (
	SelectorCollection  SelectorKind = "collection"
	SelectorSingle      SelectorKind = "single"
	SelectorSubResource SelectorKind = "subresource"
	SelectorMultiID     SelectorKind = "multi_id"
	SelectorSelection   SelectorKind = "selection"
)

// FilterOp classifies a single predicate operator inside a FilterExpr.
type FilterOp string

const (
	FilterOpEq    FilterOp = "="
	FilterOpNotEq FilterOp = "!="
	FilterOpGT    FilterOp = ">"
	FilterOpGTE   FilterOp = ">="
	FilterOpLT    FilterOp = "<"
	FilterOpLTE   FilterOp = "<="
	FilterOpRange FilterOp = "range"
)

// FilterTerm is a single atomic predicate (e.g. `=active`, `!archived`,
// `>=22`, `8-10`, `2026-12-25..2027-01-03`).
type FilterTerm struct {
	Op      FilterOp `json:"op"`
	Value   string   `json:"value,omitempty"`
	Min     string   `json:"min,omitempty"`
	Max     string   `json:"max,omitempty"`
	Negated bool     `json:"negated,omitempty"`
}

// FilterGroup represents one parameter clause (comma-separated OR for positive
// terms combined with AND-NOT for negated `!x` terms).
type FilterGroup struct {
	Terms []FilterTerm `json:"terms"`
}

// FilterExpr represents the complete predicate for a single domain field.
// Multiple query parameters targeting the same field (e.g. `weight_g>=22&weight_g<=30`
// or `min_weight_g=22&max_weight_g=30`) are AND'd across Groups.
type FilterExpr struct {
	Raw    string        `json:"raw,omitempty"`
	Terms  []FilterTerm  `json:"terms,omitempty"`
	Groups []FilterGroup `json:"groups,omitempty"`
}

// IsEmpty reports whether the filter expression imposes no constraints.
func (f FilterExpr) IsEmpty() bool {
	return len(f.Groups) == 0 && len(f.Terms) == 0
}

// SortSpec represents one `sort=field:asc|desc` directive.
type SortSpec struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

// ParsedURI is the canonical parsed form of any AsterLab workspace/domain URI:
// `<scheme>://<selector>[?<filter_and_sort>][#<anchor>]`.
type ParsedURI struct {
	Raw           string                `json:"raw"`
	Scheme        string                `json:"scheme"`
	Selector      SelectorKind          `json:"selector"`
	Collection    string                `json:"collection,omitempty"`
	ResourceType  string                `json:"resource_type,omitempty"`
	ID            string                `json:"id,omitempty"`
	IDs           []string              `json:"ids,omitempty"`
	SubResource   string                `json:"sub_resource,omitempty"`
	SubRaw        string                `json:"sub_raw,omitempty"`
	SubSlice      []string              `json:"sub_slice,omitempty"`
	Anchor        string                `json:"anchor,omitempty"`
	Path          string                `json:"path,omitempty"`
	LegacyAlias   string                `json:"legacy_alias,omitempty"`
	Query         string                `json:"q,omitempty"`
	Sort          []SortSpec            `json:"sort,omitempty"`
	Limit         int                   `json:"limit"`
	LimitExplicit bool                  `json:"limit_explicit,omitempty"`
	Offset        int                   `json:"offset,omitempty"`
	View          string                `json:"view,omitempty"`
	GroupBy       string                `json:"group_by,omitempty"`
	CountOnly     bool                  `json:"count_only,omitempty"`
	Filters       map[string]FilterExpr `json:"filters,omitempty"`
	RawQuery      map[string][]string   `json:"raw_query,omitempty"`
}

type resourceNoun struct {
	collection string
	singular   string
}

var schemeNouns = map[string][]resourceNoun{
	"vivarium": {{collection: "cages", singular: "cage"}},
	"pantry":   {{collection: "items", singular: "item"}, {collection: "boxes", singular: "box"}},
	"calendar": {{collection: "events", singular: "event"}},
	"gallery":  {{collection: "photos", singular: "photo"}},
	"krt":      {{collection: "rows", singular: "row"}},
	"timer":    {{collection: "timers", singular: "timer"}},
	"run":      {{collection: "runs", singular: "run"}, {collection: "steps", singular: "step"}},
	"vault":    {{collection: "files", singular: "file"}},
	"cfg":      {{collection: "settings", singular: "setting"}, {collection: "keys", singular: "key"}},
	"ui":       {{collection: "views", singular: "view"}, {collection: "panels", singular: "panel"}},
	"app":      {{collection: "views", singular: "view"}, {collection: "panels", singular: "panel"}},
	"help":     {{collection: "actions", singular: "action"}},
}

func defaultNounForScheme(scheme string) resourceNoun {
	if nouns, ok := schemeNouns[scheme]; ok && len(nouns) > 0 {
		return nouns[0]
	}
	return resourceNoun{}
}

func matchSchemeNoun(scheme, seg string) (noun resourceNoun, isPlural bool, ok bool) {
	low := strings.ToLower(strings.TrimSpace(seg))
	// Gallery alias: images/image -> photos/photo
	if scheme == "gallery" {
		if low == "images" {
			return resourceNoun{collection: "photos", singular: "photo"}, true, true
		}
		if low == "image" {
			return resourceNoun{collection: "photos", singular: "photo"}, false, true
		}
	}
	for _, n := range schemeNouns[scheme] {
		if low == n.collection {
			return n, true, true
		}
		if low == n.singular {
			return n, false, true
		}
	}
	return resourceNoun{}, false, false
}

// ParseWorkspaceURI parses a canonical or legacy AsterLab workspace URI of the
// form `<scheme>://<selector>[?<filter_and_sort>][#<anchor>]`.
func ParseWorkspaceURI(raw string) (ParsedURI, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedURI{}, fmt.Errorf("empty workspace URI")
	}
	idx := strings.Index(trimmed, "://")
	if idx <= 0 {
		return ParsedURI{}, fmt.Errorf("invalid workspace URI %q: missing scheme://", raw)
	}
	scheme := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
	if !isValidScheme(scheme) {
		return ParsedURI{}, fmt.Errorf("invalid workspace URI %q: invalid scheme %q", raw, scheme)
	}

	rest := trimmed[idx+3:]
	var anchor string
	if hIdx := strings.IndexByte(rest, '#'); hIdx >= 0 {
		anchor = unescapeOrRaw(rest[hIdx+1:])
		rest = rest[:hIdx]
	}
	var rawQuery string
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		rawQuery = rest[qIdx+1:]
		rest = rest[:qIdx]
	}

	out := ParsedURI{
		Raw:      trimmed,
		Scheme:   scheme,
		Anchor:   anchor,
		Limit:    DefaultQueryLimit,
		Filters:  map[string]FilterExpr{},
		RawQuery: map[string][]string{},
	}

	if err := parseQueryMicroGrammar(rawQuery, &out); err != nil {
		return ParsedURI{}, fmt.Errorf("invalid query in URI %q: %w", raw, err)
	}

	cleanRest := strings.Trim(rest, "/")
	var segs []string
	if cleanRest != "" {
		for _, part := range strings.Split(cleanRest, "/") {
			if part == "" {
				continue
			}
			segs = append(segs, unescapeOrRaw(part))
		}
	}

	if err := resolveSelector(&out, segs); err != nil {
		return ParsedURI{}, err
	}

	// Clean empty map if unused to keep JSON compact, while keeping map non-nil
	// only when populated or letting callers read Filters safely.
	if len(out.RawQuery) == 0 {
		out.RawQuery = nil
	}
	return out, nil
}

func resolveSelector(out *ParsedURI, segs []string) error {
	defNoun := defaultNounForScheme(out.Scheme)

	// Empty selector (e.g. "pantry://", "vivarium://", "calendar://")
	if len(segs) == 0 {
		if applyLegacyAlias(out, "", nil) {
			return nil
		}
		out.Selector = SelectorCollection
		out.Collection = defNoun.collection
		out.ResourceType = defNoun.singular
		return nil
	}

	head := strings.ToLower(strings.TrimSpace(segs[0]))
	tail := segs[1:]

	// 1. Live GUI Selection: <scheme>://selection
	if head == "selection" && len(tail) == 0 {
		out.Selector = SelectorSelection
		out.Collection = defNoun.collection
		out.ResourceType = defNoun.singular
		return nil
	}

	// 1b. Vault nested file/asset paths: vault://file/<nested/path>, vault://assets[/<nested>], vault://asset/<nested>
	if out.Scheme == "vault" {
		switch head {
		case "file", "asset":
			if len(tail) > 0 {
				rel := strings.Join(tail, "/")
				if head == "asset" && !strings.HasPrefix(strings.ToLower(rel), "assets/") {
					rel = "assets/" + rel
				}
				out.Collection = "files"
				out.ResourceType = "file"
				out.Selector = SelectorSingle
				out.Path = rel
				out.ID = rel
				return nil
			}
		case "assets":
			if len(tail) == 0 {
				out.Collection = "assets"
				out.ResourceType = "asset"
				out.Selector = SelectorCollection
				return nil
			}
			rel := "assets/" + strings.Join(tail, "/")
			out.Collection = "files"
			out.ResourceType = "file"
			out.Selector = SelectorSingle
			out.Path = rel
			out.ID = rel
			return nil
		}
	}

	// 2. Canonical plural / singular nouns for the scheme
	if noun, isPlural, ok := matchSchemeNoun(out.Scheme, head); ok {
		out.Collection = noun.collection
		out.ResourceType = noun.singular
		if isPlural {
			switch len(tail) {
			case 0:
				out.Selector = SelectorCollection
				return nil
			case 1:
				ids := splitCSVTokens(tail[0])
				if len(ids) == 0 {
					return fmt.Errorf("empty ID list in URI %q", out.Raw)
				}
				out.Selector = SelectorMultiID
				out.IDs = ids
				if len(ids) == 1 {
					out.ID = ids[0]
				}
				return nil
			default:
				// Tolerate plural/<id>/<subresource>[/<slice>]
				out.Selector = SelectorSubResource
				out.ID = tail[0]
				out.SubResource = strings.ToLower(strings.TrimSpace(tail[1]))
				if len(tail) >= 3 {
					out.SubRaw = strings.Join(tail[2:], "/")
					out.SubSlice = expandSliceExpr(out.SubRaw)
				}
				return nil
			}
		}
		// Singular noun: <scheme>://<singular>/<id>[/<subresource>[/<slice>]]
		if len(tail) == 0 {
			return fmt.Errorf("URI %q requires an ID after %s/", out.Raw, head)
		}
		if len(tail) == 1 {
			if strings.Contains(tail[0], ",") {
				ids := splitCSVTokens(tail[0])
				out.Selector = SelectorMultiID
				out.IDs = ids
				if len(ids) == 1 {
					out.ID = ids[0]
				}
				return nil
			}
			out.Selector = SelectorSingle
			out.ID = tail[0]
			return nil
		}
		out.Selector = SelectorSubResource
		out.ID = tail[0]
		out.SubResource = strings.ToLower(strings.TrimSpace(tail[1]))
		if len(tail) >= 3 {
			out.SubRaw = strings.Join(tail[2:], "/")
			out.SubSlice = expandSliceExpr(out.SubRaw)
		}
		return nil
	}

	// 3. 100% Backward-Compatible Legacy Aliases
	if applyLegacyAlias(out, head, tail) {
		return nil
	}

	// 4. General fallback (e.g. vault://dir/exp.asterml, pantry://pbs-10x, timer://step1, asterml://current/raw)
	fullPath := strings.Join(segs, "/")
	out.Path = fullPath
	out.Collection = defNoun.collection
	out.ResourceType = defNoun.singular
	if strings.Contains(fullPath, ",") && len(segs) == 1 {
		out.Selector = SelectorMultiID
		out.IDs = splitCSVTokens(fullPath)
	} else {
		out.Selector = SelectorSingle
		out.ID = fullPath
	}
	return nil
}

func applyLegacyAlias(out *ParsedURI, head string, tail []string) bool {
	switch out.Scheme {
	case "pantry":
		switch head {
		case "", "all":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "all"
			return true
		case "low":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "low"
			addFilterGroup(out, "status", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "low"}}}, "low")
			return true
		case "expired":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "expired"
			addFilterGroup(out, "status", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "expired"}}}, "expired")
			return true
		case "expiring":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "expiring"
			addFilterGroup(out, "status", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "near_expiry"}}}, "near_expiry")
			return true
		case "matched":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "matched"
			addFilterGroup(out, "matched", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "true"}}}, "true")
			return true
		case "search":
			out.Selector = SelectorCollection
			out.Collection = "items"
			out.ResourceType = "item"
			out.LegacyAlias = "search"
			if out.Query == "" && len(tail) > 0 {
				out.Query = strings.Join(tail, "/")
			}
			return true
		}

	case "vivarium":
		switch head {
		case "", "all":
			out.Selector = SelectorCollection
			out.Collection = "cages"
			out.ResourceType = "cage"
			out.LegacyAlias = "all"
			return true
		case "alerts":
			out.Selector = SelectorCollection
			out.Collection = "cages"
			out.ResourceType = "cage"
			out.LegacyAlias = "alerts"
			addFilterGroup(out, "alert", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "true"}}}, "true")
			return true
		}

	case "calendar":
		switch head {
		case "", "today":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "today"
			addFilterGroup(out, "window", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "today"}}}, "today")
			return true
		case "week":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "week"
			addFilterGroup(out, "window", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "week"}}}, "week")
			return true
		case "upcoming":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "upcoming"
			addFilterGroup(out, "window", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "upcoming"}}}, "upcoming")
			return true
		case "all":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "all"
			return true
		case "date":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "date"
			if len(tail) > 0 && strings.TrimSpace(tail[0]) != "" {
				d := strings.TrimSpace(tail[0])
				addFilterGroup(out, "date", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: d}}}, d)
			}
			return true
		case "range":
			out.Selector = SelectorCollection
			out.Collection = "events"
			out.ResourceType = "event"
			out.LegacyAlias = "range"
			fromVal := firstRawQuery(out.RawQuery, "from")
			toVal := firstRawQuery(out.RawQuery, "to")
			if fromVal != "" || toVal != "" {
				addFilterGroup(out, "date", FilterGroup{Terms: []FilterTerm{{Op: FilterOpRange, Min: fromVal, Max: toVal}}}, fromVal+".."+toVal)
			}
			return true
		}

	case "krt":
		if head == "" || head == "all" || head == "table" {
			out.Selector = SelectorCollection
			out.Collection = "rows"
			out.ResourceType = "row"
			if head == "table" {
				out.LegacyAlias = "table"
			} else {
				out.LegacyAlias = "all"
			}
			return true
		}

	case "gallery":
		if head == "" || head == "all" {
			out.Selector = SelectorCollection
			out.Collection = "photos"
			out.ResourceType = "photo"
			out.LegacyAlias = "all"
			return true
		}

	case "timer":
		switch head {
		case "", "all":
			out.Selector = SelectorCollection
			out.Collection = "timers"
			out.ResourceType = "timer"
			out.LegacyAlias = "all"
			return true
		case "active":
			out.Selector = SelectorCollection
			out.Collection = "timers"
			out.ResourceType = "timer"
			out.LegacyAlias = "active"
			addFilterGroup(out, "state", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "active"}}}, "active")
			return true
		case "bench":
			out.Selector = SelectorCollection
			out.Collection = "timers"
			out.ResourceType = "timer"
			out.LegacyAlias = "bench"
			addFilterGroup(out, "scope", FilterGroup{Terms: []FilterTerm{{Op: FilterOpEq, Value: "bench"}}}, "bench")
			return true
		}

	case "cfg":
		if head == "" || head == "all" {
			out.Selector = SelectorCollection
			out.Collection = "settings"
			out.ResourceType = "setting"
			out.LegacyAlias = "all"
			return true
		}

	case "run":
		if head == "" || head == "current" {
			out.Selector = SelectorSingle
			out.Collection = "runs"
			out.ResourceType = "run"
			out.ID = "current"
			out.LegacyAlias = "current"
			return true
		}

	case "vault":
		if head == "" || head == "index" {
			out.Selector = SelectorCollection
			out.Collection = "files"
			out.ResourceType = "file"
			out.LegacyAlias = "index"
			return true
		}
	}
	return false
}

func parseQueryMicroGrammar(rawQuery string, out *ParsedURI) error {
	if strings.TrimSpace(rawQuery) == "" {
		return nil
	}
	parts := strings.Split(rawQuery, "&")
	for _, part := range parts {
		if part == "" {
			continue
		}
		key, op, val := splitQueryPredicate(part)
		key = strings.ToLower(strings.TrimSpace(unescapeQueryOrRaw(key)))
		val = strings.TrimSpace(unescapeQueryOrRaw(val))
		if key == "" {
			continue
		}
		out.RawQuery[key] = append(out.RawQuery[key], val)

		if op == FilterOpEq {
			switch key {
			case "q":
				out.Query = val
				continue
			case "sort":
				out.Sort = append(out.Sort, parseSortSpecs(val)...)
				continue
			case "limit":
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 {
					return fmt.Errorf("invalid limit %q", val)
				}
				out.Limit = n
				out.LimitExplicit = true
				continue
			case "offset":
				n, err := strconv.Atoi(val)
				if err != nil || n < 0 {
					return fmt.Errorf("invalid offset %q", val)
				}
				out.Offset = n
				continue
			case "view":
				v := strings.ToLower(val)
				if v != "" && v != "compact" && v != "full" {
					return fmt.Errorf("invalid view %q (expected compact or full)", val)
				}
				out.View = v
				continue
			case "group_by":
				out.GroupBy = val
				continue
			case "count_only":
				out.CountOnly = parseBoolLoose(val)
				continue
			}

			// Normalize min_<field>=X and max_<field>=Y into FilterExpr on <field>.
			if strings.HasPrefix(key, "min_") && len(key) > 4 && val != "" {
				field := strings.TrimPrefix(key, "min_")
				addFilterGroup(out, field, FilterGroup{Terms: []FilterTerm{{Op: FilterOpGTE, Value: val}}}, ">="+val)
				continue
			}
			if strings.HasPrefix(key, "max_") && len(key) > 4 && val != "" {
				field := strings.TrimPrefix(key, "max_")
				addFilterGroup(out, field, FilterGroup{Terms: []FilterTerm{{Op: FilterOpLTE, Value: val}}}, "<="+val)
				continue
			}

			grp := parseFilterValueGroup(val)
			addFilterGroup(out, key, grp, val)
		} else {
			// Direct comparator in query key, e.g. weight_g>=22, qty<10, status!=archived
			term := FilterTerm{Op: op, Value: val}
			if op == FilterOpNotEq {
				term.Negated = true
			}
			addFilterGroup(out, key, FilterGroup{Terms: []FilterTerm{term}}, string(op)+val)
		}
	}
	return nil
}

// splitQueryPredicate parses a single `&`-separated query clause supporting
// comparators (`>=`, `<=`, `!=`, `>`, `<`) in addition to standard `key=value`.
func splitQueryPredicate(part string) (key string, op FilterOp, val string) {
	// Check multi-char operators first (earliest occurrence wins).
	bestIdx := -1
	bestLen := 0
	bestOp := FilterOpEq

	check := func(tok string, fop FilterOp) {
		if i := strings.Index(part, tok); i > 0 {
			if bestIdx < 0 || i < bestIdx || (i == bestIdx && len(tok) > bestLen) {
				bestIdx = i
				bestLen = len(tok)
				bestOp = fop
			}
		}
	}
	check(">=", FilterOpGTE)
	check("<=", FilterOpLTE)
	check("!=", FilterOpNotEq)
	check("=", FilterOpEq)
	check(">", FilterOpGT)
	check("<", FilterOpLT)

	if bestIdx < 0 {
		return part, FilterOpEq, ""
	}
	return part[:bestIdx], bestOp, part[bestIdx+bestLen:]
}

func parseFilterValueGroup(val string) FilterGroup {
	if val == "" {
		return FilterGroup{}
	}
	rawTokens := strings.Split(val, ",")
	terms := make([]FilterTerm, 0, len(rawTokens))
	for _, tok := range rawTokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		terms = append(terms, parseSingleFilterTerm(tok))
	}
	return FilterGroup{Terms: terms}
}

func parseSingleFilterTerm(tok string) FilterTerm {
	// Leading comparator inside value, e.g. weight_g=>=22
	switch {
	case strings.HasPrefix(tok, ">="):
		return FilterTerm{Op: FilterOpGTE, Value: strings.TrimSpace(tok[2:])}
	case strings.HasPrefix(tok, "<="):
		return FilterTerm{Op: FilterOpLTE, Value: strings.TrimSpace(tok[2:])}
	case strings.HasPrefix(tok, "!="):
		return FilterTerm{Op: FilterOpNotEq, Value: strings.TrimSpace(tok[2:]), Negated: true}
	case strings.HasPrefix(tok, ">"):
		return FilterTerm{Op: FilterOpGT, Value: strings.TrimSpace(tok[1:])}
	case strings.HasPrefix(tok, "<"):
		return FilterTerm{Op: FilterOpLT, Value: strings.TrimSpace(tok[1:])}
	case strings.HasPrefix(tok, "!") && len(tok) > 1:
		return FilterTerm{Op: FilterOpNotEq, Value: strings.TrimSpace(tok[1:]), Negated: true}
	}

	// Explicit range with ".." (dates, numbers, or slot codes like A1..A6)
	if idx := strings.Index(tok, ".."); idx >= 0 {
		lo := strings.TrimSpace(tok[:idx])
		hi := strings.TrimSpace(tok[idx+2:])
		if lo != "" || hi != "" {
			return FilterTerm{Op: FilterOpRange, Min: lo, Max: hi}
		}
	}

	// Numeric hyphen range min-max (e.g. 8-10, 20.5-25.0, -80--20).
	// Strictly requires BOTH sides to parse as finite numbers so IDs (C-104),
	// ISO dates (2026-12-25), and hyphenated words are NEVER misclassified.
	if lo, hi, ok := parseNumericHyphenRange(tok); ok {
		return FilterTerm{Op: FilterOpRange, Min: lo, Max: hi}
	}

	return FilterTerm{Op: FilterOpEq, Value: tok}
}

func parseNumericHyphenRange(tok string) (string, string, bool) {
	// Scan candidate hyphen split points (skip index 0 which can be a leading minus).
	for i := 1; i < len(tok)-1; i++ {
		if tok[i] != '-' {
			continue
		}
		// Skip scientific notation exponent signs like 1e-5.
		if tok[i-1] == 'e' || tok[i-1] == 'E' {
			continue
		}
		lo := strings.TrimSpace(tok[:i])
		hi := strings.TrimSpace(tok[i+1:])
		if lo == "" || hi == "" {
			continue
		}
		if _, err1 := parseFiniteFloat(lo); err1 == nil {
			if _, err2 := parseFiniteFloat(hi); err2 == nil {
				return lo, hi, true
			}
		}
	}
	return "", "", false
}

func addFilterGroup(out *ParsedURI, field string, grp FilterGroup, rawClause string) {
	if len(grp.Terms) == 0 {
		return
	}
	if out.Filters == nil {
		out.Filters = map[string]FilterExpr{}
	}
	existing := out.Filters[field]
	if existing.Raw == "" {
		existing.Raw = rawClause
	} else {
		existing.Raw += "&" + rawClause
	}
	existing.Groups = append(existing.Groups, grp)
	existing.Terms = append(existing.Terms, grp.Terms...)
	out.Filters[field] = existing
}

func parseSortSpecs(val string) []SortSpec {
	var out []SortSpec
	for _, tok := range strings.Split(val, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		desc := false
		field := tok
		if strings.HasPrefix(tok, "-") {
			desc = true
			field = strings.TrimSpace(tok[1:])
		} else if strings.HasPrefix(tok, "+") {
			field = strings.TrimSpace(tok[1:])
		} else if idx := strings.LastIndexByte(tok, ':'); idx > 0 {
			field = strings.TrimSpace(tok[:idx])
			dir := strings.ToLower(strings.TrimSpace(tok[idx+1:]))
			if dir == "desc" || dir == "descending" || dir == "d" {
				desc = true
			}
		}
		if field != "" {
			out = append(out, SortSpec{Field: field, Desc: desc})
		}
	}
	return out
}

// expandSliceExpr expands comma-separated individual IDs and ranges such as
// "1,2,4", "1..4", or "A1..A6" into concrete slice entries.
func expandSliceExpr(raw string) []string {
	const maxExpanded = 512
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if idx := strings.Index(part, ".."); idx > 0 && idx+2 < len(part) {
			lo := strings.TrimSpace(part[:idx])
			hi := strings.TrimSpace(part[idx+2:])
			if expanded, ok := expandRangeTokens(lo, hi, maxExpanded-len(out)); ok {
				out = append(out, expanded...)
				continue
			}
		}
		out = append(out, part)
	}
	return out
}

func expandRangeTokens(lo, hi string, budget int) ([]string, bool) {
	if budget <= 0 {
		return nil, false
	}
	// Pure integer range: 1..5
	if a, err1 := strconv.Atoi(lo); err1 == nil {
		if b, err2 := strconv.Atoi(hi); err2 == nil && b >= a && (b-a+1) <= budget {
			res := make([]string, 0, b-a+1)
			for i := a; i <= b; i++ {
				res = append(res, strconv.Itoa(i))
			}
			return res, true
		}
	}
	// Alphanumeric grid coordinate range: A1..A6, A1..D1, A1..B3
	lr, lc, ok1 := parseGridCoord(lo)
	hr, hc, ok2 := parseGridCoord(hi)
	if ok1 && ok2 && hr >= lr && hc >= lc {
		count := (hr - lr + 1) * (hc - lc + 1)
		if count > 0 && count <= budget {
			res := make([]string, 0, count)
			for r := lr; r <= hr; r++ {
				for c := lc; c <= hc; c++ {
					res = append(res, fmt.Sprintf("%c%d", rune('A'+r), c))
				}
			}
			return res, true
		}
	}
	return nil, false
}

func parseGridCoord(s string) (row int, col int, ok bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) < 2 {
		return 0, 0, false
	}
	if s[0] < 'A' || s[0] > 'Z' {
		return 0, 0, false
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil || n < 0 {
		return 0, 0, false
	}
	return int(s[0] - 'A'), n, true
}

// MatchFilter evaluates a FilterExpr against an arbitrary Go value (string,
// numeric type, bool, time.Time, or []string). An empty FilterExpr matches all values.
func MatchFilter(val any, expr FilterExpr) bool {
	if expr.IsEmpty() {
		return true
	}
	if val == nil {
		return MatchStringFilter("", expr)
	}
	switch v := val.(type) {
	case string:
		return MatchStringFilter(v, expr)
	case float64:
		return MatchFloatFilter(v, expr)
	case float32:
		return MatchFloatFilter(float64(v), expr)
	case int:
		return MatchFloatFilter(float64(v), expr)
	case int64:
		return MatchFloatFilter(float64(v), expr)
	case int32:
		return MatchFloatFilter(float64(v), expr)
	case uint:
		return MatchFloatFilter(float64(v), expr)
	case uint32:
		return MatchFloatFilter(float64(v), expr)
	case uint64:
		return MatchFloatFilter(float64(v), expr)
	case bool:
		return MatchStringFilter(strconv.FormatBool(v), expr)
	case time.Time:
		if v.IsZero() {
			return MatchStringFilter("", expr)
		}
		return MatchStringFilter(v.Format("2006-01-02"), expr)
	case []string:
		return matchStringSliceFilter(v, expr)
	default:
		return MatchStringFilter(fmt.Sprint(v), expr)
	}
}

// MatchStringFilter evaluates a FilterExpr against a string value.
// Supports OR (a,b), NOT (!x), numeric/date/lexicographic ranges (min-max / a..b),
// and comparators (>=, <=, >, <). Equality is case-insensitive.
func MatchStringFilter(val string, expr FilterExpr) bool {
	if expr.IsEmpty() {
		return true
	}
	groups := exprGroups(expr)
	for _, grp := range groups {
		if !matchStringGroup(val, grp) {
			return false
		}
	}
	return true
}

// MatchFloatFilter evaluates a FilterExpr against a float64 value.
// Supports OR (a,b), NOT (!x), numeric ranges (min-max / a..b), and
// comparators (>=, <=, >, <).
func MatchFloatFilter(val float64, expr FilterExpr) bool {
	if expr.IsEmpty() {
		return true
	}
	if math.IsNaN(val) {
		return false
	}
	groups := exprGroups(expr)
	for _, grp := range groups {
		if !matchFloatGroup(val, grp) {
			return false
		}
	}
	return true
}

func exprGroups(expr FilterExpr) []FilterGroup {
	if len(expr.Groups) > 0 {
		return expr.Groups
	}
	if len(expr.Terms) > 0 {
		return []FilterGroup{{Terms: expr.Terms}}
	}
	return nil
}

func matchStringGroup(val string, grp FilterGroup) bool {
	if len(grp.Terms) == 0 {
		return true
	}
	hasPositive := false
	matchedPositive := false
	for _, t := range grp.Terms {
		if t.Negated || t.Op == FilterOpNotEq {
			if matchStringAtomEq(val, t.Value) {
				return false
			}
			continue
		}
		hasPositive = true
		if matchStringPositiveTerm(val, t) {
			matchedPositive = true
		}
	}
	if hasPositive {
		return matchedPositive
	}
	return true
}

func matchStringPositiveTerm(val string, t FilterTerm) bool {
	switch t.Op {
	case FilterOpEq:
		return matchStringAtomEq(val, t.Value)
	case FilterOpGT, FilterOpGTE, FilterOpLT, FilterOpLTE:
		cmp, ok := compareStringOrFloat(val, t.Value)
		if !ok {
			return false
		}
		switch t.Op {
		case FilterOpGT:
			return cmp > 0
		case FilterOpGTE:
			return cmp >= 0
		case FilterOpLT:
			return cmp < 0
		case FilterOpLTE:
			return cmp <= 0
		}
	case FilterOpRange:
		if t.Min != "" {
			cmp, ok := compareStringOrFloat(val, t.Min)
			if !ok || cmp < 0 {
				return false
			}
		}
		if t.Max != "" {
			cmp, ok := compareStringOrFloat(val, t.Max)
			if !ok || cmp > 0 {
				return false
			}
		}
		return t.Min != "" || t.Max != ""
	}
	return false
}

func matchStringAtomEq(val, target string) bool {
	if strings.EqualFold(strings.TrimSpace(val), strings.TrimSpace(target)) {
		return true
	}
	if a, err1 := parseFiniteFloat(val); err1 == nil {
		if b, err2 := parseFiniteFloat(target); err2 == nil {
			return math.Abs(a-b) < 1e-9
		}
	}
	return false
}

func compareStringOrFloat(val, bound string) (int, bool) {
	vTrim := strings.TrimSpace(val)
	bTrim := strings.TrimSpace(bound)
	if vTrim == "" || bTrim == "" {
		return 0, false
	}
	if vf, err1 := parseFiniteFloat(vTrim); err1 == nil {
		if bf, err2 := parseFiniteFloat(bTrim); err2 == nil {
			switch {
			case vf < bf:
				return -1, true
			case vf > bf:
				return 1, true
			default:
				return 0, true
			}
		}
	}
	vl := strings.ToLower(vTrim)
	bl := strings.ToLower(bTrim)
	switch {
	case vl < bl:
		return -1, true
	case vl > bl:
		return 1, true
	default:
		return 0, true
	}
}

func matchFloatGroup(val float64, grp FilterGroup) bool {
	if len(grp.Terms) == 0 {
		return true
	}
	hasPositive := false
	matchedPositive := false
	for _, t := range grp.Terms {
		if t.Negated || t.Op == FilterOpNotEq {
			if target, err := parseFiniteFloat(t.Value); err == nil && math.Abs(val-target) < 1e-9 {
				return false
			}
			continue
		}
		hasPositive = true
		if matchFloatPositiveTerm(val, t) {
			matchedPositive = true
		}
	}
	if hasPositive {
		return matchedPositive
	}
	return true
}

func matchFloatPositiveTerm(val float64, t FilterTerm) bool {
	switch t.Op {
	case FilterOpEq:
		b, err := parseFiniteFloat(t.Value)
		return err == nil && math.Abs(val-b) < 1e-9
	case FilterOpGT:
		b, err := parseFiniteFloat(t.Value)
		return err == nil && val > b
	case FilterOpGTE:
		b, err := parseFiniteFloat(t.Value)
		return err == nil && val >= b
	case FilterOpLT:
		b, err := parseFiniteFloat(t.Value)
		return err == nil && val < b
	case FilterOpLTE:
		b, err := parseFiniteFloat(t.Value)
		return err == nil && val <= b
	case FilterOpRange:
		if t.Min == "" && t.Max == "" {
			return false
		}
		if t.Min != "" {
			lo, err := parseFiniteFloat(t.Min)
			if err != nil || val < lo {
				return false
			}
		}
		if t.Max != "" {
			hi, err := parseFiniteFloat(t.Max)
			if err != nil || val > hi {
				return false
			}
		}
		return true
	}
	return false
}

func matchStringSliceFilter(vals []string, expr FilterExpr) bool {
	groups := exprGroups(expr)
	for _, grp := range groups {
		hasPositive := false
		matchedPositive := false
		for _, t := range grp.Terms {
			if t.Negated || t.Op == FilterOpNotEq {
				for _, v := range vals {
					if matchStringAtomEq(v, t.Value) {
						return false
					}
				}
				continue
			}
			hasPositive = true
			for _, v := range vals {
				if matchStringPositiveTerm(v, t) {
					matchedPositive = true
					break
				}
			}
		}
		if hasPositive && !matchedPositive {
			return false
		}
	}
	return true
}

func parseFiniteFloat(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("not a finite float: %q", s)
	}
	return f, nil
}

func splitCSVTokens(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstRawQuery(m map[string][]string, key string) string {
	if vals := m[key]; len(vals) > 0 {
		return vals[0]
	}
	return ""
}

func parseBoolLoose(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isValidScheme(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit && c != '+' && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

func unescapeOrRaw(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func unescapeQueryOrRaw(s string) string {
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}
