package compaction

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/cloudwego/eino/schema"
)

const supersededReadPrefix = "[superseded by later read("

// ReadSupersedeResult reports the outcome of a duplicate-read superseding pass.
type ReadSupersedeResult struct {
	Messages        []*schema.Message
	SupersededCount int
	SavedBytes      int
	SupersededURIs  []string
}

type readOccurrence struct {
	msgIdx   int
	uri      string
	key      string
	docEpoch int
	docHash  string
}

// SupersedeDuplicateReads scans conversation history for repeated identical
// read(uri) tool results recorded under the same document state (no intervening
// edit/act/write mutation and matching doc_hash) and replaces older duplicate
// bodies with a 1-line pointer:
//
//	[superseded by later read(uri) at msg #K]
//
// Progressive-disclosure help:// responses are strictly exempt. The caller's
// slice and Message structs are never mutated in place.
func SupersedeDuplicateReads(messages []*schema.Message) *ReadSupersedeResult {
	out := make([]*schema.Message, len(messages))
	copy(out, messages)
	res := &ReadSupersedeResult{Messages: out}
	if len(messages) == 0 {
		return res
	}

	// Map tool call ID -> (toolName, rawArgs) from assistant messages.
	type callMeta struct {
		name string
		args string
	}
	callsByID := make(map[string]callMeta)
	for _, m := range messages {
		if m == nil || m.Role != schema.Assistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" {
				callsByID[tc.ID] = callMeta{name: tc.Function.Name, args: tc.Function.Arguments}
			}
		}
	}

	docEpoch := 0
	var reads []readOccurrence

	for i, m := range messages {
		if m == nil || m.Role != schema.Tool {
			continue
		}
		toolName := strings.ToLower(strings.TrimSpace(m.ToolName))
		rawArgs := ""
		if cm, ok := callsByID[m.ToolCallID]; ok {
			if toolName == "" {
				toolName = strings.ToLower(strings.TrimSpace(cm.name))
			}
			rawArgs = cm.args
		}

		// Any mutating tool advances the document state epoch so reads before vs
		// after an edit/act are never treated as identical doc-state duplicates.
		if isMutatingToolForReadSupersede(toolName, m.Content) {
			docEpoch++
			continue
		}
		if toolName != "read" {
			continue
		}
		if isHelpToolMessage(messages, i, m) {
			continue
		}

		uri, readKey := extractReadURIAndKey(rawArgs, m.Content)
		if uri == "" || strings.HasPrefix(strings.ToLower(uri), "help://") {
			continue
		}
		trimmed := strings.TrimSpace(m.Content)
		if strings.HasPrefix(trimmed, supersededReadPrefix) || strings.HasPrefix(trimmed, archivedOutputPrefix) {
			continue
		}

		docHash := extractDocHashFromJSON(trimmed)
		reads = append(reads, readOccurrence{
			msgIdx:   i,
			uri:      uri,
			key:      readKey,
			docEpoch: docEpoch,
			docHash:  docHash,
		})
	}

	// Group occurrences by (docEpoch, docHash, readKey) and find the latest msgIdx per group.
	type groupKey struct {
		docEpoch int
		docHash  string
		readKey  string
	}
	latestIdx := make(map[groupKey]int, len(reads))
	for _, r := range reads {
		gk := groupKey{docEpoch: r.docEpoch, docHash: r.docHash, readKey: r.key}
		if prev, ok := latestIdx[gk]; !ok || r.msgIdx > prev {
			latestIdx[gk] = r.msgIdx
		}
	}

	for _, r := range reads {
		gk := groupKey{docEpoch: r.docEpoch, docHash: r.docHash, readKey: r.key}
		later := latestIdx[gk]
		if r.msgIdx >= later {
			continue
		}
		orig := messages[r.msgIdx]
		if orig == nil {
			continue
		}
		pointer := fmt.Sprintf("[superseded by later read(%s) at msg #%d]", r.uri, later)
		if len(pointer) >= len(orig.Content) {
			continue
		}
		cp := *orig
		cp.Content = pointer
		out[r.msgIdx] = &cp
		res.SupersededCount++
		res.SavedBytes += len(orig.Content) - len(pointer)
		res.SupersededURIs = append(res.SupersededURIs, r.uri)
	}

	return res
}

func isMutatingToolForReadSupersede(toolName, content string) bool {
	switch toolName {
	case "edit", "write", "act", "patch", "commit", "save", "delete", "create":
		return true
	}
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "tx_committed") {
		var probe struct {
			TxCommitted bool `json:"tx_committed"`
		}
		if json.Unmarshal([]byte(trimmed), &probe) == nil && probe.TxCommitted {
			return true
		}
	}
	return false
}

func extractReadURIAndKey(rawArgs, content string) (uri string, key string) {
	var argsMap map[string]any
	if strings.TrimSpace(rawArgs) != "" && json.Unmarshal([]byte(rawArgs), &argsMap) == nil && argsMap != nil {
		if u, ok := argsMap["uri"].(string); ok {
			uri = strings.TrimSpace(u)
		}
		if uri != "" {
			// Include slice/selector params in key so distinct ranges don't collide.
			var extras []string
			for k, v := range argsMap {
				if k == "uri" || v == nil {
					continue
				}
				vb, _ := json.Marshal(v)
				s := string(vb)
				if s == "" || s == `""` || s == "0" || s == "null" {
					continue
				}
				extras = append(extras, k+"="+s)
			}
			if len(extras) == 0 {
				return uri, uri
			}
			sort.Strings(extras)
			return uri, uri + "|" + strings.Join(extras, "&")
		}
	}
	// Fallback: inspect structured JSON payload for top-level "uri".
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"uri"`) {
		var probe struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal([]byte(trimmed), &probe) == nil && strings.TrimSpace(probe.URI) != "" {
			u := strings.TrimSpace(probe.URI)
			return u, u
		}
	}
	return "", ""
}

func extractDocHashFromJSON(trimmed string) string {
	if !strings.HasPrefix(trimmed, "{") {
		return ""
	}
	if !strings.Contains(trimmed, "doc_hash") && !strings.Contains(trimmed, "NewHash") && !strings.Contains(trimmed, "disk_hash") {
		return ""
	}
	var probe struct {
		DocHash  string `json:"doc_hash"`
		NewHash  string `json:"NewHash"`
		DiskHash string `json:"disk_hash"`
	}
	if json.Unmarshal([]byte(trimmed), &probe) != nil {
		return ""
	}
	if probe.DocHash != "" {
		return probe.DocHash
	}
	if probe.NewHash != "" {
		return probe.NewHash
	}
	return probe.DiskHash
}
