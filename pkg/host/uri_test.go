package host

import (
	"reflect"
	"testing"
	"time"
)

func TestParseWorkspaceURI_FiveSelectors(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		wantScheme   string
		wantSelector SelectorKind
		wantColl     string
		wantType     string
		wantID       string
		wantIDs      []string
		wantSub      string
		wantSlice    []string
		wantAnchor   string
	}{
		// 1. Collection
		{name: "vivarium cages", raw: "vivarium://cages", wantScheme: "vivarium", wantSelector: SelectorCollection, wantColl: "cages", wantType: "cage"},
		{name: "pantry items", raw: "pantry://items", wantScheme: "pantry", wantSelector: SelectorCollection, wantColl: "items", wantType: "item"},
		{name: "pantry boxes", raw: "pantry://boxes", wantScheme: "pantry", wantSelector: SelectorCollection, wantColl: "boxes", wantType: "box"},
		{name: "calendar events", raw: "calendar://events", wantScheme: "calendar", wantSelector: SelectorCollection, wantColl: "events", wantType: "event"},
		{name: "gallery photos", raw: "gallery://photos", wantScheme: "gallery", wantSelector: SelectorCollection, wantColl: "photos", wantType: "photo"},
		{name: "krt rows", raw: "krt://rows", wantScheme: "krt", wantSelector: SelectorCollection, wantColl: "rows", wantType: "row"},

		// 2. Single
		{name: "vivarium single cage", raw: "vivarium://cage/C-104", wantScheme: "vivarium", wantSelector: SelectorSingle, wantColl: "cages", wantType: "cage", wantID: "C-104"},
		{name: "pantry single item", raw: "pantry://item/PN-012", wantScheme: "pantry", wantSelector: SelectorSingle, wantColl: "items", wantType: "item", wantID: "PN-012"},
		{name: "pantry single box", raw: "pantry://box/B-01", wantScheme: "pantry", wantSelector: SelectorSingle, wantColl: "boxes", wantType: "box", wantID: "B-01"},
		{name: "gallery single photo", raw: "gallery://photo/IMG_001", wantScheme: "gallery", wantSelector: SelectorSingle, wantColl: "photos", wantType: "photo", wantID: "IMG_001"},
		{name: "vault file with anchor", raw: "vault://exp/if_stain.asterml#L42", wantScheme: "vault", wantSelector: SelectorSingle, wantColl: "files", wantType: "file", wantID: "exp/if_stain.asterml", wantAnchor: "L42"},

		// 3. SubResource & slice
		{name: "vivarium animals slice", raw: "vivarium://cage/C-104/animals/1,2,4", wantScheme: "vivarium", wantSelector: SelectorSubResource, wantColl: "cages", wantType: "cage", wantID: "C-104", wantSub: "animals", wantSlice: []string{"1", "2", "4"}},
		{name: "vivarium milestones", raw: "vivarium://cage/C-104/milestones", wantScheme: "vivarium", wantSelector: SelectorSubResource, wantColl: "cages", wantType: "cage", wantID: "C-104", wantSub: "milestones"},
		{name: "pantry item ledger", raw: "pantry://item/PN-012/ledger", wantScheme: "pantry", wantSelector: SelectorSubResource, wantColl: "items", wantType: "item", wantID: "PN-012", wantSub: "ledger"},
		{name: "pantry item trace_animal", raw: "pantry://item/PN-012/trace_animal", wantScheme: "pantry", wantSelector: SelectorSubResource, wantColl: "items", wantType: "item", wantID: "PN-012", wantSub: "trace_animal"},
		{name: "pantry box slots range", raw: "pantry://box/B-01/slots/A1..A6", wantScheme: "pantry", wantSelector: SelectorSubResource, wantColl: "boxes", wantType: "box", wantID: "B-01", wantSub: "slots", wantSlice: []string{"A1", "A2", "A3", "A4", "A5", "A6"}},

		// 4. Multi-ID
		{name: "vivarium multi cages", raw: "vivarium://cages/C-101,C-104,C-105", wantScheme: "vivarium", wantSelector: SelectorMultiID, wantColl: "cages", wantType: "cage", wantIDs: []string{"C-101", "C-104", "C-105"}},
		{name: "pantry multi items", raw: "pantry://items/PN-001,PN-005", wantScheme: "pantry", wantSelector: SelectorMultiID, wantColl: "items", wantType: "item", wantIDs: []string{"PN-001", "PN-005"}},

		// 5. Live GUI Selection
		{name: "vivarium selection", raw: "vivarium://selection", wantScheme: "vivarium", wantSelector: SelectorSelection, wantColl: "cages", wantType: "cage"},
		{name: "pantry selection", raw: "pantry://selection", wantScheme: "pantry", wantSelector: SelectorSelection, wantColl: "items", wantType: "item"},
		{name: "gallery selection", raw: "gallery://selection", wantScheme: "gallery", wantSelector: SelectorSelection, wantColl: "photos", wantType: "photo"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseWorkspaceURI(tc.raw)
			if err != nil {
				t.Fatalf("ParseWorkspaceURI(%q) error: %v", tc.raw, err)
			}
			if got.Scheme != tc.wantScheme {
				t.Errorf("Scheme = %q, want %q", got.Scheme, tc.wantScheme)
			}
			if got.Selector != tc.wantSelector {
				t.Errorf("Selector = %q, want %q", got.Selector, tc.wantSelector)
			}
			if got.Collection != tc.wantColl {
				t.Errorf("Collection = %q, want %q", got.Collection, tc.wantColl)
			}
			if got.ResourceType != tc.wantType {
				t.Errorf("ResourceType = %q, want %q", got.ResourceType, tc.wantType)
			}
			if got.ID != tc.wantID {
				t.Errorf("ID = %q, want %q", got.ID, tc.wantID)
			}
			if !reflect.DeepEqual(got.IDs, tc.wantIDs) {
				t.Errorf("IDs = %v, want %v", got.IDs, tc.wantIDs)
			}
			if got.SubResource != tc.wantSub {
				t.Errorf("SubResource = %q, want %q", got.SubResource, tc.wantSub)
			}
			if !reflect.DeepEqual(got.SubSlice, tc.wantSlice) {
				t.Errorf("SubSlice = %v, want %v", got.SubSlice, tc.wantSlice)
			}
			if got.Anchor != tc.wantAnchor {
				t.Errorf("Anchor = %q, want %q", got.Anchor, tc.wantAnchor)
			}
			if got.Limit != DefaultQueryLimit {
				t.Errorf("default Limit = %d, want %d", got.Limit, DefaultQueryLimit)
			}
		})
	}
}

func TestParseWorkspaceURI_QueryMicroGrammarAndFilters(t *testing.T) {
	u, err := ParseWorkspaceURI("vivarium://cages?q=C57&status=active,in_study&room=!B2&age_weeks=8-10&weight_g>=22&max_weight_g=30&dob=2026-10-01..2026-11-01&sort=weight_g:desc,cage_code:asc&limit=15&offset=5&view=compact&group_by=strain&count_only=true#rack-A")
	if err != nil {
		t.Fatalf("ParseWorkspaceURI failed: %v", err)
	}
	if u.Query != "C57" || u.Limit != 15 || !u.LimitExplicit || u.Offset != 5 || u.View != "compact" || u.GroupBy != "strain" || !u.CountOnly || u.Anchor != "rack-A" {
		t.Fatalf("unexpected query micro-grammar fields: %+v", u)
	}
	wantSort := []SortSpec{{Field: "weight_g", Desc: true}, {Field: "cage_code", Desc: false}}
	if !reflect.DeepEqual(u.Sort, wantSort) {
		t.Fatalf("Sort = %+v, want %+v", u.Sort, wantSort)
	}

	// OR: status=active,in_study
	if !MatchStringFilter("active", u.Filters["status"]) || !MatchStringFilter("IN_STUDY", u.Filters["status"]) || MatchStringFilter("archived", u.Filters["status"]) {
		t.Fatalf("status OR filter mismatch: %+v", u.Filters["status"])
	}
	// NOT: room=!B2
	if MatchStringFilter("B2", u.Filters["room"]) || !MatchStringFilter("A1", u.Filters["room"]) {
		t.Fatalf("room NOT filter mismatch: %+v", u.Filters["room"])
	}
	// Numeric hyphen range: age_weeks=8-10
	if !MatchFloatFilter(8, u.Filters["age_weeks"]) || !MatchFloatFilter(9.5, u.Filters["age_weeks"]) || !MatchFloatFilter(10, u.Filters["age_weeks"]) || MatchFloatFilter(7.9, u.Filters["age_weeks"]) || MatchFloatFilter(11, u.Filters["age_weeks"]) {
		t.Fatalf("age_weeks range filter mismatch: %+v", u.Filters["age_weeks"])
	}
	// Combined comparator + max_<field>: weight_g>=22 & max_weight_g=30
	if MatchFloatFilter(21.9, u.Filters["weight_g"]) || !MatchFloatFilter(22, u.Filters["weight_g"]) || !MatchFloatFilter(30, u.Filters["weight_g"]) || MatchFloatFilter(30.1, u.Filters["weight_g"]) {
		t.Fatalf("weight_g combined bounds mismatch: %+v", u.Filters["weight_g"])
	}
	// Date range: dob=2026-10-01..2026-11-01
	if MatchStringFilter("2026-09-30", u.Filters["dob"]) || !MatchStringFilter("2026-10-15", u.Filters["dob"]) || MatchStringFilter("2026-11-02", u.Filters["dob"]) {
		t.Fatalf("dob date range filter mismatch: %+v", u.Filters["dob"])
	}
}

func TestParseWorkspaceURI_BackwardCompatibleAliases(t *testing.T) {
	tests := []struct {
		raw       string
		wantColl  string
		wantSel   SelectorKind
		wantAlias string
		filterKey string
		filterVal string
	}{
		{"pantry://all", "items", SelectorCollection, "all", "", ""},
		{"pantry://low", "items", SelectorCollection, "low", "status", "low"},
		{"pantry://expired", "items", SelectorCollection, "expired", "status", "expired"},
		{"pantry://expiring", "items", SelectorCollection, "expiring", "status", "near_expiry"},
		{"pantry://search?q=PBS", "items", SelectorCollection, "search", "", ""},
		{"vivarium://all", "cages", SelectorCollection, "all", "", ""},
		{"vivarium://alerts", "cages", SelectorCollection, "alerts", "alert", "true"},
		{"calendar://today", "events", SelectorCollection, "today", "window", "today"},
		{"calendar://week", "events", SelectorCollection, "week", "window", "week"},
		{"calendar://upcoming?days=14", "events", SelectorCollection, "upcoming", "window", "upcoming"},
		{"calendar://date/2026-12-25", "events", SelectorCollection, "date", "date", "2026-12-25"},
		{"krt://all", "rows", SelectorCollection, "all", "", ""},
		{"krt://table", "rows", SelectorCollection, "table", "", ""},
		{"gallery://all", "photos", SelectorCollection, "all", "", ""},
		{"timer://active", "timers", SelectorCollection, "active", "state", "active"},
		{"timer://bench", "timers", SelectorCollection, "bench", "scope", "bench"},
		{"timer://all", "timers", SelectorCollection, "all", "", ""},
		{"cfg://all", "settings", SelectorCollection, "all", "", ""},
		{"run://current", "runs", SelectorSingle, "current", "", ""},
		{"vault://index", "files", SelectorCollection, "index", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseWorkspaceURI(tc.raw)
			if err != nil {
				t.Fatalf("ParseWorkspaceURI(%q) error: %v", tc.raw, err)
			}
			if got.Collection != tc.wantColl {
				t.Errorf("Collection = %q, want %q", got.Collection, tc.wantColl)
			}
			if got.Selector != tc.wantSel {
				t.Errorf("Selector = %q, want %q", got.Selector, tc.wantSel)
			}
			if got.LegacyAlias != tc.wantAlias {
				t.Errorf("LegacyAlias = %q, want %q", got.LegacyAlias, tc.wantAlias)
			}
			if tc.filterKey != "" && !MatchStringFilter(tc.filterVal, got.Filters[tc.filterKey]) {
				t.Errorf("expected filter %s=%s to match, got %+v", tc.filterKey, tc.filterVal, got.Filters[tc.filterKey])
			}
		})
	}

	// Verify pantry://search?q=PBS sets Query
	s, err := ParseWorkspaceURI("pantry://search?q=PBS")
	if err != nil || s.Query != "PBS" {
		t.Fatalf("pantry://search?q=PBS: got %+v err=%v", s, err)
	}

	// Verify calendar://range?from=...&to=... synthesizes date range filter
	r, err := ParseWorkspaceURI("calendar://range?from=2026-12-25&to=2027-01-03")
	if err != nil {
		t.Fatalf("calendar://range failed: %v", err)
	}
	if !MatchStringFilter("2026-12-28", r.Filters["date"]) || MatchStringFilter("2027-01-05", r.Filters["date"]) {
		t.Fatalf("calendar://range date filter mismatch: %+v", r.Filters["date"])
	}
}

func TestMatchFilter_EdgeCasesAndTypes(t *testing.T) {
	// Hyphenated IDs and ISO dates must NOT be split as numeric ranges.
	u, err := ParseWorkspaceURI("vivarium://cages?cage=C-104&date=2026-12-25&temp=-80--20&min_qty=5&status=!archived,!quarantine")
	if err != nil {
		t.Fatalf("ParseWorkspaceURI: %v", err)
	}
	if !MatchFilter("C-104", u.Filters["cage"]) || MatchFilter("C-105", u.Filters["cage"]) {
		t.Fatalf("hyphenated ID C-104 misparsed: %+v", u.Filters["cage"])
	}
	if !MatchFilter(time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC), u.Filters["date"]) {
		t.Fatalf("ISO date 2026-12-25 misparsed: %+v", u.Filters["date"])
	}
	if !MatchFilter(-50, u.Filters["temp"]) || MatchFilter(-10, u.Filters["temp"]) {
		t.Fatalf("negative range -80--20 mismatch: %+v", u.Filters["temp"])
	}
	if !MatchFilter(5, u.Filters["qty"]) || MatchFilter(4, u.Filters["qty"]) {
		t.Fatalf("min_qty=5 mismatch: %+v", u.Filters["qty"])
	}
	if MatchFilter("archived", u.Filters["status"]) || MatchFilter("quarantine", u.Filters["status"]) || !MatchFilter("active", u.Filters["status"]) {
		t.Fatalf("multi-NOT status mismatch: %+v", u.Filters["status"])
	}

	// Slice matching
	uTags, err := ParseWorkspaceURI("gallery://photos?tags=IF,DAPI,!discarded")
	if err != nil {
		t.Fatal(err)
	}
	if !MatchFilter([]string{"IF", "CD31"}, uTags.Filters["tags"]) {
		t.Fatal("expected [IF, CD31] to match IF,DAPI,!discarded")
	}
	if MatchFilter([]string{"IF", "discarded"}, uTags.Filters["tags"]) {
		t.Fatal("expected [IF, discarded] to be excluded by !discarded")
	}

	// Empty expression matches everything
	if !MatchFilter("anything", FilterExpr{}) || !MatchFloatFilter(42.0, FilterExpr{}) {
		t.Fatal("empty FilterExpr must match everything")
	}
}

func TestParseWorkspaceURI_Errors(t *testing.T) {
	for _, bad := range []string{"", "no-scheme", "://missing-scheme", "123://bad-scheme", "vivarium://cage", "pantry://items?limit=-1", "pantry://items?view=invalid"} {
		if _, err := ParseWorkspaceURI(bad); err == nil {
			t.Errorf("expected error for invalid URI %q, got nil", bad)
		}
	}
}
