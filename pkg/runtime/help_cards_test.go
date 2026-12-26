package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/host"
)

func TestHelpCardsIndexAndAllTenKinds(t *testing.T) {
	rt := &ReadTool{}
	ctx := context.Background()

	// 1. Top-level help:// index links to cards, actions, and uris.
	topJSON, err := rt.InvokableRun(ctx, `{"uri":"help://"}`)
	if err != nil {
		t.Fatalf("read(help://) failed: %v", err)
	}
	for _, needle := range []string{"help://cards", "help://actions", "help://uris"} {
		if !strings.Contains(topJSON, needle) {
			t.Errorf("help:// top index missing %q: %s", needle, topJSON)
		}
	}

	// 2. read("help://cards") compact 1-screen index.
	idxJSON, err := rt.InvokableRun(ctx, `{"uri":"help://cards"}`)
	if err != nil {
		t.Fatalf("read(help://cards) failed: %v", err)
	}
	if len(idxJSON) > 3500 {
		t.Errorf("help://cards index too verbose (%d bytes); keep compact <= 3500B", len(idxJSON))
	}

	var idx struct {
		URI           string `json:"uri"`
		AsterLabCards []struct {
			Kind    string   `json:"kind"`
			Aliases []string `json:"aliases"`
			Purpose string   `json:"purpose"`
		} `json:"asterlab_cards"`
		NativeFences []struct {
			Kind    string   `json:"kind"`
			Aliases []string `json:"aliases"`
			Purpose string   `json:"purpose"`
		} `json:"native_fences"`
	}
	if err := json.Unmarshal([]byte(idxJSON), &idx); err != nil {
		t.Fatalf("unmarshal help://cards: %v", err)
	}
	wantCards := []string{
		"plate_layout", "ratio_dilution", "mass_volume", "serial_dilution",
		"schedule_calendar", "calendar_agenda", "antibody",
		"protocol_brief", "vivarium", "timer_plan", "krt_table",
	}
	if len(idx.AsterLabCards) != len(wantCards) {
		t.Fatalf("expected %d asterlab cards, got %d", len(wantCards), len(idx.AsterLabCards))
	}
	gotSet := map[string]bool{}
	for _, c := range idx.AsterLabCards {
		gotSet[c.Kind] = true
	}
	for _, want := range wantCards {
		if !gotSet[want] {
			t.Errorf("help://cards missing required kind %q", want)
		}
	}
	fenceSet := map[string]bool{}
	for _, f := range idx.NativeFences {
		fenceSet[f.Kind] = true
	}
	for _, want := range []string{"svg", "diff", "csv"} {
		if !fenceSet[want] {
			t.Errorf("help://cards missing native fence %q", want)
		}
	}

	// 3. Every single card kind returns a valid template & fields.
	for _, kind := range wantCards {
		raw, err := rt.InvokableRun(ctx, `{"uri":"help://cards/`+kind+`"}`)
		if err != nil {
			t.Fatalf("read(help://cards/%s) failed: %v", kind, err)
		}
		var detail struct {
			URI  string       `json:"uri"`
			Card CardHelpSpec `json:"card"`
		}
		if err := json.Unmarshal([]byte(raw), &detail); err != nil {
			t.Fatalf("unmarshal help://cards/%s: %v", kind, err)
		}
		if detail.Card.Kind != kind || detail.Card.Fence != "asterlab" {
			t.Errorf("help://cards/%s mismatch: %+v", kind, detail.Card)
		}
		if !strings.HasPrefix(detail.Card.Template, "```asterlab\n") || !strings.HasSuffix(detail.Card.Template, "\n```") {
			t.Errorf("help://cards/%s template must be fenced ```asterlab block: %q", kind, detail.Card.Template)
		}
		if !strings.Contains(detail.Card.Template, "kind: "+kind) {
			t.Errorf("help://cards/%s template missing kind: %s", kind, kind)
		}
		// Ensure AsterCore's YAML parser unmarshals the template with zero YAML syntax errors
		// and extracts the exact `kind` key (chatfence cards use concise YAML without formal @1 schema).
		withHeader := strings.Replace(detail.Card.Template, "```asterlab\n", "```asterlab\nid: test-"+kind+"\nschema: 1\n", 1)
		doc, _ := asterdoc.ParseResilient(withHeader)
		if doc == nil {
			t.Fatalf("asterdoc.ParseResilient returned nil for %s", kind)
		}
		parsedKind := ""
		if len(doc.Modules) == 1 {
			parsedKind = doc.Modules[0].Kind
		} else if len(doc.BlockErrors) == 1 && strings.Contains(doc.BlockErrors[0].Message, "uses unsupported") {
			parsedKind = doc.BlockErrors[0].Kind
		}
		if parsedKind != kind {
			t.Errorf("YAML parse/kind mismatch for %s: modules=%+v errors=%+v", kind, doc.Modules, doc.BlockErrors)
		}
	}

	// 4. Aliases resolve to canonical card specs.
	aliases := map[string]string{
		"plate":         "plate_layout",
		"datasheet":     "antibody",
		"timeline":      "schedule_calendar",
		"calendar":      "calendar_agenda",
		"animal_cohort": "vivarium",
		"mastermix":     "ratio_dilution",
		"design_note":   "protocol_brief",
		"tsv":           "csv",
	}
	for alias, canonical := range aliases {
		raw, err := rt.InvokableRun(ctx, `{"uri":"help://cards/`+alias+`"}`)
		if err != nil {
			t.Fatalf("read(help://cards/%s) failed: %v", alias, err)
		}
		if !strings.Contains(raw, `"kind":"`+canonical+`"`) {
			t.Errorf("alias %q should resolve to %q, got: %s", alias, canonical, raw)
		}
	}

	// 5. Unknown card kind returns self-healing UNKNOWN_CARD_KIND error.
	if _, err := rt.InvokableRun(ctx, `{"uri":"help://cards/nonexistent"}`); err == nil || !strings.Contains(err.Error(), "UNKNOWN_CARD_KIND") || !strings.Contains(err.Error(), "plate_layout") {
		t.Fatalf("expected UNKNOWN_CARD_KIND listing valid kinds, got: %v", err)
	}
}

func TestHelpURIsCheatSheet(t *testing.T) {
	rt := &ReadTool{}
	raw, err := rt.InvokableRun(context.Background(), `{"uri":"help://uris"}`)
	if err != nil {
		t.Fatalf("read(help://uris) failed: %v", err)
	}
	if len(raw) > 2500 {
		t.Errorf("help://uris too verbose (%d bytes); keep <= 2500B", len(raw))
	}
	for _, needle := range []string{
		"collection", "single", "subresource", "multi_id", "selection",
		"cages?grade=SPF&sex=M&age_wk=8-10",
		"OR", "NOT", "range", "sort", "limit",
	} {
		if !strings.Contains(raw, needle) {
			t.Errorf("help://uris missing %q: %s", needle, raw)
		}
	}
	// Verify the example URI actually parses cleanly via pkg/host.ParseWorkspaceURI.
	parsed, err := host.ParseWorkspaceURI("vivarium://cages?grade=SPF&sex=M&age_wk=8-10&sort=age_wk:asc&limit=30")
	if err != nil {
		t.Fatalf("ParseWorkspaceURI failed on help://uris example: %v", err)
	}
	if parsed.Selector != host.SelectorCollection || parsed.Limit != 30 || len(parsed.Filters) != 3 {
		t.Fatalf("unexpected parsed URI: %+v", parsed)
	}
}

func TestHelpL0StaticPrefixUltraLean(t *testing.T) {
	prefix := BuildStaticPrefixWithACI("")
	estTokens := compaction.EstimateRawTokens(nil, prefix)
	t.Logf("L0 Static Prefix: %d bytes, %d runes, ~%d est tokens", len(prefix), len([]rune(prefix)), estTokens)

	if len(prefix) > 1600 {
		t.Errorf("L0 static prefix bloated (%d bytes > 1600B budget):\n%s", len(prefix), prefix)
	}
	if estTokens > 450 {
		t.Errorf("L0 static prefix estimated tokens too high (%d > 450):\n%s", estTokens, prefix)
	}
	for _, want := range []string{
		`read("help://cards")`,
		`read("help://cards/<kind>")`,
		`read("help://actions/<domain>")`,
		`read("help://uris")`,
	} {
		if !strings.Contains(prefix, want) {
			t.Errorf("L0 static prefix missing progressive pointer %q", want)
		}
	}
	// Must NOT inline YAML card templates or long action lists in L0.
	for _, forbidden := range []string{"ratio_denom:", "window_start_hour:", "vivarium.harvest_to_cryobox"} {
		if strings.Contains(prefix, forbidden) {
			t.Errorf("L0 static prefix must not inline %q", forbidden)
		}
	}
}
