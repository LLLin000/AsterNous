package asterml

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

const sample = `# Experiment Title

## Protocol

Incubate for 12 h, start at 20:00.

` + "```group_table\n" + `id: grp-1
title: Groups
rows:
  - [Control, 3]
` + "```\n\n" + "```plate\n" + `id: plate-1
format: 96-well
groups: @grp-1
` + "```\n\n" + "```calculator\n" + `id: calc-1
plate: @plate-1
replicates: 3
inputs:
  conc: 5
# inner note, not a heading
` + "```\n\n" + "```timer\n" + `id: timer-1
duration: 44 h
start: 20:00
` + "```\n\n" + "```param_table\n" + `id: params-1
temp_c: 4
` + "```\n"

func lineOf(t *testing.T, src, substr string) int {
	t.Helper()
	for i, l := range strings.Split(src, "\n") {
		if strings.Contains(l, substr) {
			return i + 1
		}
	}
	t.Fatalf("substring %q not found", substr)
	return -1
}

func mustInspect(t *testing.T, src, view string) string {
	t.Helper()
	out, err := Inspect(src, view)
	if err != nil {
		t.Fatalf("Inspect(%q): %v", view, err)
	}
	return out
}

func TestParseHeadingsBlocksFields(t *testing.T) {
	doc, err := Parse(sample)
	if err != nil {
		t.Fatal(err)
	}
	if doc.UnbalancedFences {
		t.Fatal("balanced sample reported unbalanced")
	}
	if len(doc.Headings) != 2 || doc.Headings[0] != "Experiment Title" || doc.Headings[1] != "Protocol" {
		t.Fatalf("headings = %v", doc.Headings)
	}
	if len(doc.Blocks) != 5 {
		t.Fatalf("blocks = %d, want 5: %+v", len(doc.Blocks), doc.Blocks)
	}
	wantKinds := []string{"group_table", "plate", "calculator", "timer", "param_table"}
	wantIDs := []string{"grp-1", "plate-1", "calc-1", "timer-1", "params-1"}
	for i, b := range doc.Blocks {
		if b.Kind != wantKinds[i] || b.ID != wantIDs[i] {
			t.Errorf("block %d = %s/%s, want %s/%s", i, b.Kind, b.ID, wantKinds[i], wantIDs[i])
		}
		if b.Fields["id"] != b.ID {
			t.Errorf("block %d Fields[id] = %q, want %q", i, b.Fields["id"], b.ID)
		}
		if b.StartLine != lineOf(t, sample, "```"+b.Kind) {
			t.Errorf("block %s StartLine = %d", b.ID, b.StartLine)
		}
		if b.EndLine <= b.StartLine || !strings.HasPrefix(b.Raw, "```"+b.Kind) || !strings.HasSuffix(b.Raw, "```") {
			t.Errorf("block %s Raw span wrong: start=%d end=%d raw=%q", b.ID, b.StartLine, b.EndLine, b.Raw)
		}
	}
	calc := doc.Blocks[2]
	if calc.Fields["replicates"] != "3" || calc.Fields["plate"] != "@plate-1" {
		t.Errorf("calc fields = %v", calc.Fields)
	}
	if _, ok := calc.Fields["conc"]; ok {
		t.Errorf("nested field conc leaked into top-level fields: %v", calc.Fields)
	}
	if calc.Fields["inputs"] != "" {
		t.Errorf("inputs key = %q, want empty value", calc.Fields["inputs"])
	}
	timer := doc.Blocks[3]
	if timer.Fields["duration"] != "44 h" || timer.Fields["start"] != "20:00" {
		t.Errorf("timer fields = %v", timer.Fields)
	}
}

func TestRawExactHashlineAlignment(t *testing.T) {
	out := mustInspect(t, sample, "raw")
	lines := strings.Split(sample, "\n")
	got := strings.Split(out, "\n")
	if len(got) != len(lines) {
		t.Fatalf("raw lines = %d, want %d", len(got), len(lines))
	}
	for i, line := range lines {
		want := fmt.Sprintf("%s | %s", tx.HashlineTag(i+1, line), line)
		if got[i] != want {
			t.Fatalf("line %d:\n got %q\nwant %q", i+1, got[i], want)
		}
	}
}

func TestRawAnchorUsableByTxEdit(t *testing.T) {
	raw := mustInspect(t, sample, "raw")
	rawLines := strings.Split(raw, "\n")
	// Line 5 is the prose line in sample.
	anchor := strings.SplitN(rawLines[4], " | ", 2)[0]
	if anchor != tx.HashlineTag(5, strings.Split(sample, "\n")[4]) {
		t.Fatalf("anchor %q does not match tx.HashlineTag", anchor)
	}
	out, err := tx.ApplyHybridEdit(sample, []tx.EditOp{{Anchor: anchor, Replacement: "Incubate for 24 h."}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Incubate for 24 h.") {
		t.Fatalf("edit not applied:\n%s", out)
	}
}

func TestObjectsView(t *testing.T) {
	out := mustInspect(t, sample, "objects")
	if strings.Contains(out, `"raw"`) {
		t.Fatalf("objects view should omit raw:\n%s", out)
	}
	var blocks []Block
	if err := json.Unmarshal([]byte(out), &blocks); err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 5 || blocks[0].ID != "grp-1" || blocks[2].Kind != "calculator" || blocks[2].Fields["replicates"] != "3" {
		t.Fatalf("objects = %+v", blocks)
	}
}

func TestGraphView(t *testing.T) {
	out := mustInspect(t, sample, "graph")
	var g struct {
		Nodes []string    `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
	}
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"grp-1", "plate-1", "calc-1", "timer-1", "params-1"} {
		found := false
		for _, n := range g.Nodes {
			if n == id {
				found = true
			}
		}
		if !found {
			t.Errorf("node %q missing from %v", id, g.Nodes)
		}
	}
	has := func(from, to, rel string) bool {
		for _, e := range g.Edges {
			if e.From == from && e.To == to && e.Relation == rel {
				return true
			}
		}
		return false
	}
	if !has("plate-1", "grp-1", "references") {
		t.Errorf("missing @grp-1 references edge: %+v", g.Edges)
	}
	if !has("calc-1", "plate-1", "references") {
		t.Errorf("missing @plate-1 references edge: %+v", g.Edges)
	}
	for _, e := range g.Edges {
		if e.Relation == "flows_to" {
			t.Errorf("unexpected synthesized flows_to edge: %+v", g.Edges)
		}
	}
}

func TestGraphWithoutRefsHasNoEdges(t *testing.T) {
	src := "```group_table\nid: g1\n```\n\n```plate\nid: p1\n```\n\n```calculator\nid: c1\n```\n"
	out := mustInspect(t, src, "graph")
	if strings.Contains(out, `"flows_to"`) || !strings.Contains(out, `"g1"`) || !strings.Contains(out, `"c1"`) {
		t.Fatalf("graph without explicit refs must have nodes but no edges: %s", out)
	}
	var g struct {
		Nodes []string    `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
	}
	if err := json.Unmarshal([]byte(out), &g); err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 3 || len(g.Edges) != 0 {
		t.Fatalf("graph = %+v, want 3 nodes, 0 edges", g)
	}
}

func TestScheduleView(t *testing.T) {
	out := mustInspect(t, sample, "schedule")
	var s ScheduleSummary
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Timers) != 1 || s.Timers[0].ID != "timer-1" {
		t.Fatalf("timers = %+v", s.Timers)
	}
	if len(s.Timers[0].Durations) != 1 || s.Timers[0].Durations[0] != "44 h" {
		t.Errorf("timer durations = %v", s.Timers[0].Durations)
	}
	if len(s.Timers[0].Times) != 1 || s.Timers[0].Times[0] != "20:00" {
		t.Errorf("timer times = %v", s.Timers[0].Times)
	}
	contains := func(list []string, want string) bool {
		for _, v := range list {
			if v == want {
				return true
			}
		}
		return false
	}
	if !contains(s.Durations, "12 h") || !contains(s.Durations, "44 h") {
		t.Errorf("durations = %v, want 12 h and 44 h", s.Durations)
	}
	if !contains(s.Times, "20:00") {
		t.Errorf("times = %v, want 20:00", s.Times)
	}
}

func TestAssessHealthy(t *testing.T) {
	out := mustInspect(t, sample, "assess")
	var r AssessReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if !r.Ready || r.BlockCount != 5 || r.UnbalancedFences || len(r.MissingIDs) != 0 || len(r.DuplicateIDs) != 0 || len(r.Warnings) != 0 {
		t.Fatalf("assess = %+v", r)
	}
}

func TestAssessMissingAndDuplicateIDs(t *testing.T) {
	src := "# T\n\n```plate\nformat: 96-well\n```\n\n```calculator\nid: calc-1\n```\n\n```calculator\nid: calc-1\n```\n"
	out := mustInspect(t, src, "assess")
	var r AssessReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Ready || r.BlockCount != 3 {
		t.Fatalf("assess = %+v", r)
	}
	if len(r.MissingIDs) != 1 || !strings.Contains(r.MissingIDs[0], "plate") {
		t.Errorf("MissingIDs = %v", r.MissingIDs)
	}
	if len(r.DuplicateIDs) != 1 || r.DuplicateIDs[0] != "calc-1" {
		t.Errorf("DuplicateIDs = %v", r.DuplicateIDs)
	}
	if len(r.Warnings) == 0 {
		t.Error("expected warnings")
	}
}

func TestUnbalancedFences(t *testing.T) {
	src := "# T\n\n```timer\nid: t1\nduration: 1 h\n"
	doc, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if !doc.UnbalancedFences {
		t.Fatal("expected UnbalancedFences")
	}
	if len(doc.Blocks) != 1 || doc.Blocks[0].ID != "t1" {
		t.Fatalf("blocks = %+v", doc.Blocks)
	}
	out := mustInspect(t, src, "assess")
	var r AssessReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Ready || !r.UnbalancedFences || !strings.Contains(strings.Join(r.Warnings, ";"), "unbalanced") {
		t.Fatalf("assess = %+v", r)
	}
}

func TestReadURIRoutes(t *testing.T) {
	for _, view := range []string{"raw", "objects", "graph", "schedule", "assess"} {
		want := mustInspect(t, sample, view)
		got, err := ReadURI(sample, "asterml://current/"+view)
		if err != nil {
			t.Fatalf("ReadURI %s: %v", view, err)
		}
		if got != want {
			t.Errorf("ReadURI %s differs from Inspect", view)
		}
	}
	raw, err := ReadURI(sample, "asterml://current/block/calc-1")
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := Parse(sample)
	if raw != doc.Blocks[2].Raw {
		t.Fatalf("block route = %q, want %q", raw, doc.Blocks[2].Raw)
	}
	if !strings.Contains(raw, "replicates: 3") {
		t.Fatalf("block raw = %q", raw)
	}
	if _, err := ReadURI(sample, "asterml://current/block/nope"); err == nil {
		t.Error("expected error for unknown block")
	}
	if _, err := ReadURI(sample, "asterml://current/bogus"); err == nil {
		t.Error("expected error for unknown view")
	}
	if _, err := ReadURI(sample, "vault://exp.asterml"); err == nil {
		t.Error("expected error for non-asterml URI")
	}
	if _, err := Inspect(sample, "bogus"); err == nil {
		t.Error("expected error for unknown Inspect view")
	}
}

func TestEmptyDocument(t *testing.T) {
	doc, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Blocks) != 0 || len(doc.Headings) != 0 || doc.UnbalancedFences {
		t.Fatalf("empty doc = %+v", doc)
	}
	if out := mustInspect(t, "", "objects"); out != "[]" {
		t.Errorf("objects empty = %s", out)
	}
	var r AssessReport
	if err := json.Unmarshal([]byte(mustInspect(t, "", "assess")), &r); err != nil {
		t.Fatal(err)
	}
	if !r.Ready || r.BlockCount != 0 {
		t.Errorf("assess empty = %+v", r)
	}
	var g struct {
		Nodes []string `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(mustInspect(t, "", "graph")), &g); err != nil {
		t.Fatal(err)
	}
	if g.Nodes == nil {
		t.Error("graph nodes should be [] not null")
	}
	raw := mustInspect(t, "", "raw")
	want := fmt.Sprintf("%s | ", tx.HashlineTag(1, ""))
	if raw != want {
		t.Errorf("raw empty = %q, want %q", raw, want)
	}
}

func TestProseOnlyAndPlainFence(t *testing.T) {
	src := "# Only\n\n```\nplain code\n```\n"
	doc, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Blocks) != 1 || doc.Blocks[0].Kind != "" {
		t.Fatalf("blocks = %+v", doc.Blocks)
	}
	var r AssessReport
	if err := json.Unmarshal([]byte(mustInspect(t, src, "assess")), &r); err != nil {
		t.Fatal(err)
	}
	if r.Ready || len(r.MissingIDs) != 1 {
		t.Fatalf("plain fence assess = %+v", r)
	}
}
