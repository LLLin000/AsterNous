// Package asterml provides a read-only native inspector for .asterml
// documents: Markdown prose mixed with fenced ```<kind> blocks.
package asterml

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/tx"
)

// Block is one fenced ```<kind> block in a .asterml document.
type Block struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	StartLine int               `json:"start_line"`
	EndLine   int               `json:"end_line"`
	Fields    map[string]string `json:"fields"`
	Raw       string            `json:"raw,omitempty"`
}

// Document is a parsed .asterml source.
type Document struct {
	Headings         []string `json:"headings"`
	Blocks           []Block  `json:"blocks"`
	UnbalancedFences bool     `json:"unbalanced_fences"`
}

// AssessReport summarizes structural problems found by the assess view.
type AssessReport struct {
	UnbalancedFences bool     `json:"unbalanced_fences"`
	BlockCount       int      `json:"block_count"`
	MissingIDs       []string `json:"missing_ids"`
	DuplicateIDs     []string `json:"duplicate_ids"`
	Warnings         []string `json:"warnings"`
	Ready            bool     `json:"ready"`
}

// GraphEdge links two blocks (by ID, or a synthesized label for id-less blocks).
type GraphEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
}

// TimerSummary is a timer block plus the duration/time tokens found in it.
type TimerSummary struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	StartLine int               `json:"start_line"`
	EndLine   int               `json:"end_line"`
	Fields    map[string]string `json:"fields"`
	Durations []string          `json:"durations"`
	Times     []string          `json:"times"`
}

// ScheduleSummary is the schedule view: timer blocks plus every
// duration/time token in the document, in order of first appearance.
type ScheduleSummary struct {
	Timers    []TimerSummary `json:"timers"`
	Durations []string       `json:"durations"`
	Times     []string       `json:"times"`
}

type graphView struct {
	Nodes []string    `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// conciseBlock is the objects-view projection: metadata + fields, no Raw.
type conciseBlock struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	StartLine int               `json:"start_line"`
	EndLine   int               `json:"end_line"`
	Fields    map[string]string `json:"fields"`
}

var (
	refRe      = regexp.MustCompile(`@([A-Za-z0-9][A-Za-z0-9_-]*)`)
	tokenRe    = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_-]*`)
	durationRe = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s*(?:ms|seconds?|secs?|minutes?|mins?|hours?|hrs?|h|days?|d)\b`)
	clockRe    = regexp.MustCompile(`\b([01]?\d|2[0-3]):[0-5]\d(?::[0-5]\d)?\b`)
)

// Parse splits src into Markdown headings and fenced blocks, extracting
// top-level `key: value` fields (including `id:`) from each block.
// Unbalanced fences are reported via Document.UnbalancedFences, not as an
// error; the trailing block is still returned up to end of input.
func Parse(src string) (*Document, error) {
	doc := &Document{Headings: []string{}, Blocks: []Block{}}
	lines := strings.Split(src, "\n")

	var cur *Block
	var curLines []string
	flush := func(endLine int) {
		cur.EndLine = endLine
		cur.Raw = strings.Join(curLines, "\n")
		if cur.Fields == nil {
			cur.Fields = map[string]string{}
		}
		doc.Blocks = append(doc.Blocks, *cur)
		cur = nil
		curLines = nil
	}

	for i, line := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)

		if cur != nil {
			curLines = append(curLines, line)
			if isClosingFence(trimmed) {
				flush(lineNo)
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			kind := ""
			if rest := strings.TrimSpace(strings.TrimLeft(trimmed, "`")); rest != "" {
				kind = strings.ToLower(strings.Fields(rest)[0])
			}
			cur = &Block{Kind: kind, StartLine: lineNo, Fields: map[string]string{}}
			curLines = []string{line}
			continue
		}
		if h, ok := headingText(trimmed); ok {
			doc.Headings = append(doc.Headings, h)
		}
	}
	if cur != nil {
		doc.UnbalancedFences = true
		flush(len(lines))
	}
	// Extract fields now that block boundaries are known. (Top-level only:
	// indented lines are nested content, e.g. under `inputs:`.)
	for bi := range doc.Blocks {
		parseFields(&doc.Blocks[bi])
	}
	return doc, nil
}

func isClosingFence(trimmed string) bool {
	return len(trimmed) >= 3 && strings.Trim(trimmed, "`") == ""
}

// headingText returns ATX heading text ("## Title" -> "Title") for trimmed lines.
func headingText(trimmed string) (string, bool) {
	n := 0
	for n < len(trimmed) && trimmed[n] == '#' {
		n++
	}
	if n == 0 || n > 6 {
		return "", false
	}
	rest := trimmed[n:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return "", false
	}
	text := strings.TrimSpace(rest)
	text = strings.TrimSpace(strings.TrimRight(text, "#"))
	return text, true
}

func parseFields(b *Block) {
	for _, line := range strings.Split(b.Raw, "\n") {
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue // fence line handled below; indented lines are nested
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if key == "" || strings.ContainsAny(key, " \t") || strings.HasPrefix(key, "-") {
			continue
		}
		val := strings.TrimSpace(line[idx+1:])
		b.Fields[key] = val
		if key == "id" {
			b.ID = val
		}
	}
}

// blockLabel identifies a block in graph/assess output: its ID, or a
// synthesized "<kind>@<startLine>" label when it has no ID.
func blockLabel(b *Block) string {
	if b.ID != "" {
		return b.ID
	}
	kind := b.Kind
	if kind == "" {
		kind = "block"
	}
	return fmt.Sprintf("%s@%d", kind, b.StartLine)
}

func assess(doc *Document) AssessReport {
	r := AssessReport{
		UnbalancedFences: doc.UnbalancedFences,
		BlockCount:       len(doc.Blocks),
		MissingIDs:       []string{},
		DuplicateIDs:     []string{},
		Warnings:         []string{},
	}
	seen := map[string]bool{}
	dupDone := map[string]bool{}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if b.ID == "" {
			label := blockLabel(b)
			r.MissingIDs = append(r.MissingIDs, label)
			r.Warnings = append(r.Warnings, fmt.Sprintf("block %s missing id", label))
			continue
		}
		if seen[b.ID] && !dupDone[b.ID] {
			dupDone[b.ID] = true
			r.DuplicateIDs = append(r.DuplicateIDs, b.ID)
			r.Warnings = append(r.Warnings, fmt.Sprintf("duplicate id %q", b.ID))
		}
		seen[b.ID] = true
	}
	if doc.UnbalancedFences {
		r.Warnings = append(r.Warnings, "unbalanced fences")
	}
	r.Ready = !r.UnbalancedFences && len(r.MissingIDs) == 0 && len(r.DuplicateIDs) == 0
	return r
}

// flowRank is the natural scientific flow: group_table -> plate -> calculator.
var flowRank = map[string]int{"group_table": 0, "plate": 1, "calculator": 2}
var rankKind = map[int]string{0: "group_table", 1: "plate", 2: "calculator"}

func buildGraph(doc *Document) graphView {
	g := graphView{Nodes: []string{}, Edges: []GraphEdge{}}
	known := map[string]bool{}
	for i := range doc.Blocks {
		if doc.Blocks[i].ID != "" {
			known[doc.Blocks[i].ID] = true
		}
	}
	nodeSeen := map[string]bool{}
	edgeSeen := map[string]bool{}
	addEdge := func(from, to, rel string) {
		if from == "" || to == "" || from == to {
			return
		}
		k := from + "\x00" + to + "\x00" + rel
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		g.Edges = append(g.Edges, GraphEdge{From: from, To: to, Relation: rel})
	}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		label := blockLabel(b)
		if !nodeSeen[label] {
			nodeSeen[label] = true
			g.Nodes = append(g.Nodes, label)
		}
		// Explicit @id references anywhere in the block raw text.
		for _, m := range refRe.FindAllStringSubmatch(b.Raw, -1) {
			if known[m[1]] {
				addEdge(label, m[1], "references")
			}
		}
		// Bare top-level field values that name another block's ID.
		for _, v := range b.Fields {
			for _, tok := range tokenRe.FindAllString(v, -1) {
				if known[tok] && tok != b.ID {
					addEdge(label, tok, "references")
				}
			}
		}
	}
	// Natural flow: each plate follows the latest group_table, each
	// calculator follows the latest plate.
	lastByKind := map[string]string{}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if rank, ok := flowRank[b.Kind]; ok && rank > 0 {
			if prev, ok := lastByKind[rankKind[rank-1]]; ok {
				addEdge(prev, blockLabel(b), "flows_to")
			}
		}
		lastByKind[b.Kind] = blockLabel(b)
	}
	return g
}

func durationsIn(s string) []string {
	out := []string{}
	for _, m := range durationRe.FindAllString(s, -1) {
		out = append(out, strings.TrimSpace(m))
	}
	return out
}

func timesIn(s string) []string {
	return clockRe.FindAllString(s, -1)
}

func dedupPreserve(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func buildSchedule(doc *Document, src string) ScheduleSummary {
	sum := ScheduleSummary{Timers: []TimerSummary{}, Durations: []string{}, Times: []string{}}
	for i := range doc.Blocks {
		b := &doc.Blocks[i]
		if !strings.EqualFold(b.Kind, "timer") {
			continue
		}
		fields := b.Fields
		if fields == nil {
			fields = map[string]string{}
		}
		sum.Timers = append(sum.Timers, TimerSummary{
			ID: b.ID, Kind: b.Kind, StartLine: b.StartLine, EndLine: b.EndLine,
			Fields: fields, Durations: durationsIn(b.Raw), Times: timesIn(b.Raw),
		})
	}
	for _, line := range strings.Split(src, "\n") {
		sum.Durations = append(sum.Durations, durationsIn(line)...)
		sum.Times = append(sum.Times, timesIn(line)...)
	}
	sum.Durations = dedupPreserve(sum.Durations)
	sum.Times = dedupPreserve(sum.Times)
	return sum
}

func marshal(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Inspect renders src in one of: raw, objects, graph, schedule, assess.
func Inspect(src string, view string) (string, error) {
	view = strings.Trim(strings.TrimSpace(view), "/")
	switch view {
	case "raw", "objects", "graph", "schedule", "assess":
	default:
		return "", fmt.Errorf("unknown asterml view %q (want raw, objects, graph, schedule, or assess)", view)
	}
	doc, err := Parse(src)
	if err != nil {
		return "", err
	}
	switch view {
	case "raw":
		lines := strings.Split(src, "\n")
		out := make([]string, len(lines))
		for i, line := range lines {
			out[i] = fmt.Sprintf("%s | %s", tx.HashlineTag(i+1, line), line)
		}
		return strings.Join(out, "\n"), nil
	case "objects":
		objs := make([]conciseBlock, 0, len(doc.Blocks))
		for _, b := range doc.Blocks {
			fields := b.Fields
			if fields == nil {
				fields = map[string]string{}
			}
			objs = append(objs, conciseBlock{ID: b.ID, Kind: b.Kind, StartLine: b.StartLine, EndLine: b.EndLine, Fields: fields})
		}
		return marshal(objs)
	case "graph":
		return marshal(buildGraph(doc))
	case "schedule":
		return marshal(buildSchedule(doc, src))
	case "assess":
		return marshal(assess(doc))
	}
	return "", fmt.Errorf("unknown asterml view %q", view)
}

// ReadURI routes asterml://current/{raw,objects,graph,schedule,assess} and
// asterml://current/block/<id> (the block's exact raw text) over src.
func ReadURI(src string, uri string) (string, error) {
	const prefix = "asterml://current"
	uri = strings.TrimSpace(uri)
	if !strings.HasPrefix(uri, prefix) {
		return "", fmt.Errorf("unsupported asterml URI %q (want %s/raw, %s/objects, %s/graph, %s/schedule, %s/assess, or %s/block/<id>)", uri, prefix, prefix, prefix, prefix, prefix, prefix)
	}
	rest := strings.TrimPrefix(uri, prefix)
	rest = strings.TrimPrefix(rest, "/")
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" {
		return "", fmt.Errorf("missing asterml view in URI %q (want raw, objects, graph, schedule, assess, or block/<id>)", uri)
	}
	if strings.HasPrefix(rest, "block/") {
		id := strings.TrimPrefix(rest, "block/")
		if un, err := url.PathUnescape(id); err == nil {
			id = un
		}
		if id == "" {
			return "", fmt.Errorf("missing block id in URI %q", uri)
		}
		doc, err := Parse(src)
		if err != nil {
			return "", err
		}
		for _, b := range doc.Blocks {
			if b.ID == id {
				return b.Raw, nil
			}
		}
		return "", fmt.Errorf("block %q not found", id)
	}
	return Inspect(src, rest)
}
