package astercore

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/astercmd"
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/schedule"
)

func (h *coreHost) ReadWorkspace(uri, query string, offset, limit int) (string, error) {
	return ReadBuiltinWorkspace(h.vaultRoot(), uri, query, offset, limit)
}

// ReadBuiltinWorkspace serves built-in read-only workspace URIs (cmd://,
// pantry://, vivarium://, calendar://, timer://, vault://index) directly
// in-process from AsterCore registries and the local vault directory.
func ReadBuiltinWorkspace(vaultRoot, uri, query string, offset, limit int) (string, error) {
	u, err := url.Parse(strings.TrimSpace(uri))
	if err != nil {
		return "", fmt.Errorf("invalid workspace URI %q: %w", uri, err)
	}
	scheme := strings.ToLower(u.Scheme)
	hostPart := strings.ToLower(u.Host)
	pathPart := strings.TrimPrefix(u.Path, "/")
	qParam := strings.TrimSpace(query)
	if qParam == "" {
		qParam = strings.TrimSpace(u.Query().Get("q"))
	}

	switch scheme {
	case "cmd":
		return readCmdURI(hostPart, pathPart, u.Query(), qParam)
	case "pantry":
		return readPantryURI(vaultRoot, hostPart, pathPart, qParam, offset, limit)
	case "vivarium":
		return readVivariumURI(vaultRoot, hostPart, qParam, offset, limit)
	case "calendar":
		return readCalendarURI(vaultRoot, hostPart, pathPart, u.Query(), qParam, offset, limit)
	case "timer":
		return marshalWorkspaceJSON(map[string]any{
			"engine": "astercore",
			"timers": []any{},
			"note":   "no active runtime timers on disk-only host",
		})
	case "vault":
		if hostPart == "index" {
			return readVaultIndex(vaultRoot, qParam, offset, limit)
		}
		return "", fmt.Errorf("unsupported vault workspace URI %q", uri)
	default:
		return "", fmt.Errorf("unsupported workspace scheme %q", scheme)
	}
}

func readCmdURI(hostPart, pathPart string, vals url.Values, query string) (string, error) {
	reg := astercmd.DefaultRegistry()
	switch hostPart {
	case "", "list":
		catFilter := strings.ToLower(strings.TrimSpace(vals.Get("category")))
		q := strings.ToLower(strings.TrimSpace(query))
		type cmdSummary struct {
			ID          string   `json:"id"`
			Label       string   `json:"label"`
			Category    string   `json:"category"`
			AllowInLab  bool     `json:"allow_in_lab"`
			Description string   `json:"description"`
			Required    []string `json:"required_args,omitempty"`
		}
		var out []cmdSummary
		for _, c := range reg.List() {
			if catFilter != "" && strings.ToLower(c.Category) != catFilter {
				continue
			}
			if q != "" {
				hay := strings.ToLower(c.ID + " " + c.Label + " " + c.Description + " " + strings.Join(c.Aliases, " "))
				if !strings.Contains(hay, q) {
					continue
				}
			}
			var reqArgs []string
			for k, spec := range c.InputSchema {
				if spec.Required {
					reqArgs = append(reqArgs, k)
				}
			}
			sort.Strings(reqArgs)
			out = append(out, cmdSummary{
				ID:          c.ID,
				Label:       c.Label,
				Category:    c.Category,
				AllowInLab:  c.AllowInLab,
				Description: c.Description,
				Required:    reqArgs,
			})
		}
		return marshalWorkspaceJSON(map[string]any{
			"engine":   "astercmd",
			"count":    len(out),
			"commands": out,
		})
	case "describe":
		if pathPart == "" {
			return "", fmt.Errorf("cmd://describe/<command_id> requires a command_id")
		}
		desc, ok := reg.Describe(pathPart)
		if !ok {
			ids := make([]string, 0, len(reg.List()))
			for _, c := range reg.List() {
				ids = append(ids, c.ID)
			}
			return "", fmt.Errorf("unknown astercmd %q; available: %s", pathPart, strings.Join(ids, ", "))
		}
		return marshalWorkspaceJSON(desc)
	default:
		return "", fmt.Errorf("unsupported cmd:// action %q (use cmd://list or cmd://describe/<command_id>)", hostPart)
	}
}

type pantryRecord struct {
	Type              string  `json:"type"`
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Location          string  `json:"location,omitempty"`
	Status            string  `json:"status,omitempty"`
	PurchasedOn       string  `json:"purchased_on,omitempty"`
	OpenedOn          string  `json:"opened_on,omitempty"`
	ExpiresOn         string  `json:"expires_on,omitempty"`
	RestockBy         string  `json:"restock_by,omitempty"`
	LotNumber         string  `json:"lot_number,omitempty"`
	CatalogNumber     string  `json:"catalog_number,omitempty"`
	RemainingQty      float64 `json:"remaining_qty,omitempty"`
	LowStockThreshold float64 `json:"low_stock_threshold,omitempty"`
	QtyUnit           string  `json:"qty_unit,omitempty"`
	Exhausted         bool    `json:"exhausted,omitempty"`
	Strain            string  `json:"strain,omitempty"`
	CageCode          string  `json:"cage_code,omitempty"`
	IACUCExpiresOn    string  `json:"iacuc_expires_on,omitempty"`
}

func loadPantryJSONL(vaultRoot string) ([]pantryRecord, []pantryRecord, []pantryRecord, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil, nil, nil, nil
	}
	p := filepath.Join(vaultRoot, ".asterlab", "pantry.jsonl")
	f, err := os.Open(p)
	if os.IsNotExist(err) {
		return nil, nil, nil, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	defer f.Close()

	reagents := map[string]pantryRecord{}
	boxes := map[string]pantryRecord{}
	vivarium := map[string]pantryRecord{}
	var rOrder, bOrder, vOrder []string

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec pantryRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec.ID == "" {
			continue
		}
		switch strings.ToLower(rec.Type) {
		case "reagent":
			if _, ok := reagents[rec.ID]; !ok {
				rOrder = append(rOrder, rec.ID)
			}
			reagents[rec.ID] = rec
		case "box":
			if _, ok := boxes[rec.ID]; !ok {
				bOrder = append(bOrder, rec.ID)
			}
			boxes[rec.ID] = rec
		case "vivarium":
			if _, ok := vivarium[rec.ID]; !ok {
				vOrder = append(vOrder, rec.ID)
			}
			vivarium[rec.ID] = rec
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, nil, err
	}

	rOut := make([]pantryRecord, 0, len(rOrder))
	for _, id := range rOrder {
		rOut = append(rOut, reagents[id])
	}
	bOut := make([]pantryRecord, 0, len(bOrder))
	for _, id := range bOrder {
		bOut = append(bOut, boxes[id])
	}
	vOut := make([]pantryRecord, 0, len(vOrder))
	for _, id := range vOrder {
		vOut = append(vOut, vivarium[id])
	}
	return rOut, bOut, vOut, nil
}

func readPantryURI(vaultRoot, hostPart, pathPart, query string, offset, limit int) (string, error) {
	reagents, boxes, _, err := loadPantryJSONL(vaultRoot)
	if err != nil {
		return "", err
	}
	if hostPart == "boxes" {
		items := sliceWindow(boxes, offset, limit)
		return marshalWorkspaceJSON(map[string]any{"engine": "astercore", "count": len(boxes), "boxes": items})
	}
	if hostPart == "item" && pathPart != "" {
		for _, r := range reagents {
			if r.ID == pathPart {
				return marshalWorkspaceJSON(r)
			}
		}
		return "", fmt.Errorf("pantry item %q not found", pathPart)
	}

	today := time.Now().Format("2006-01-02")
	soon := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	q := strings.ToLower(strings.TrimSpace(query))

	filtered := make([]pantryRecord, 0, len(reagents))
	for _, r := range reagents {
		st := strings.ToLower(strings.TrimSpace(r.Status))
		isExpired := st == "expired" || (!r.Exhausted && r.ExpiresOn != "" && r.ExpiresOn < today)
		isExpiring := st == "near_expiry" || (!r.Exhausted && !isExpired && r.ExpiresOn != "" && r.ExpiresOn <= soon)
		isLow := !r.Exhausted && r.LowStockThreshold > 0 && r.RemainingQty <= r.LowStockThreshold

		switch hostPart {
		case "low":
			if !isLow {
				continue
			}
		case "expired":
			if !isExpired {
				continue
			}
		case "expiring":
			if !isExpiring && !isExpired {
				continue
			}
		case "", "all", "search", "matched":
			// matched on disk-only returns all matching query
		default:
			return "", fmt.Errorf("unsupported pantry:// view %q", hostPart)
		}
		if q != "" {
			hay := strings.ToLower(r.ID + " " + r.Name + " " + r.Location + " " + r.LotNumber + " " + r.CatalogNumber + " " + r.Status)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, r)
	}
	window := sliceWindow(filtered, offset, limit)
	return marshalWorkspaceJSON(map[string]any{
		"engine": "astercore",
		"view":   hostPart,
		"total":  len(filtered),
		"items":  window,
	})
}

func readVivariumURI(vaultRoot, hostPart, query string, offset, limit int) (string, error) {
	_, _, viv, err := loadPantryJSONL(vaultRoot)
	if err != nil {
		return "", err
	}
	today := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	q := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]pantryRecord, 0, len(viv))
	for _, v := range viv {
		if hostPart == "alerts" && (v.IACUCExpiresOn == "" || v.IACUCExpiresOn > today) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(v.ID + " " + v.Name + " " + v.CageCode + " " + v.Strain + " " + v.Location)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, v)
	}
	return marshalWorkspaceJSON(map[string]any{
		"engine": "astercore",
		"total":  len(filtered),
		"cages":  sliceWindow(filtered, offset, limit),
	})
}

func readCalendarURI(vaultRoot, hostPart, pathPart string, vals url.Values, query string, offset, limit int) (string, error) {
	events := collectDiskCalendarEvents(vaultRoot)
	today := time.Now().Format("2006-01-02")

	flt := schedule.DefaultFilter()
	flt.Query = query
	sorted := schedule.FilterEvents(events, flt)

	var matched []schedule.Event
	switch hostPart {
	case "", "today":
		for _, ev := range sorted {
			if ev.DateYMD == today {
				matched = append(matched, ev)
			}
		}
	case "upcoming":
		days := 7
		if dStr := vals.Get("days"); dStr != "" {
			if d, err := strconv.Atoi(dStr); err == nil && d > 0 {
				days = d
			}
		}
		cutoff := time.Now().AddDate(0, 0, days).Format("2006-01-02")
		for _, ev := range sorted {
			if ev.DateYMD >= today && ev.DateYMD <= cutoff {
				matched = append(matched, ev)
			}
		}
	case "date":
		target := strings.TrimSpace(pathPart)
		if target == "" {
			target = today
		}
		for _, ev := range sorted {
			if ev.DateYMD == target {
				matched = append(matched, ev)
			}
		}
	case "range":
		from := strings.TrimSpace(vals.Get("from"))
		to := strings.TrimSpace(vals.Get("to"))
		for _, ev := range sorted {
			if (from == "" || ev.DateYMD >= from) && (to == "" || ev.DateYMD <= to) {
				matched = append(matched, ev)
			}
		}
	case "all":
		matched = sorted
	default:
		return "", fmt.Errorf("unsupported calendar:// view %q", hostPart)
	}

	summary := schedule.SummarizeUpcoming(sorted, today, 7)
	return marshalWorkspaceJSON(map[string]any{
		"engine":   "astercore",
		"today":    today,
		"view":     hostPart,
		"total":    len(matched),
		"events":   sliceWindow(matched, offset, limit),
		"upcoming": summary,
	})
}

func collectDiskCalendarEvents(vaultRoot string) []schedule.Event {
	var events []schedule.Event
	reagents, _, _, _ := loadPantryJSONL(vaultRoot)
	today := time.Now().Format("2006-01-02")
	soon := time.Now().AddDate(0, 0, 30).Format("2006-01-02")

	for _, r := range reagents {
		if r.ExpiresOn != "" && !r.Exhausted {
			kind := schedule.KindReagentExpirySoon
			sev := schedule.SeverityInfo
			if r.ExpiresOn < today {
				kind = schedule.KindReagentExpired
				sev = schedule.SeverityDanger
			} else if r.ExpiresOn <= soon {
				sev = schedule.SeverityWarning
			}
			events = append(events, schedule.Event{
				ID:         "reagent-exp-" + r.ID,
				Domain:     schedule.DomainReagent,
				Kind:       kind,
				DateYMD:    r.ExpiresOn,
				Title:      r.Name,
				Subtitle:   r.Location,
				Severity:   sev,
				SourceID:   r.ID,
				SourceType: "reagent",
			})
		}
		if r.RestockBy != "" && !r.Exhausted {
			events = append(events, schedule.Event{
				ID:         "reagent-restock-" + r.ID,
				Domain:     schedule.DomainReagent,
				Kind:       schedule.KindReagentRestock,
				DateYMD:    r.RestockBy,
				Title:      "补货 · " + r.Name,
				Subtitle:   r.Location,
				Severity:   schedule.SeverityWarning,
				SourceID:   r.ID,
				SourceType: "reagent",
			})
		}
	}

	if strings.TrimSpace(vaultRoot) != "" {
		files := scanVaultAsterML(vaultRoot)
		for _, f := range files {
			if f.Date == "" {
				continue
			}
			events = append(events, schedule.Event{
				ID:         "exp-" + f.RelPath,
				Domain:     schedule.DomainExperiment,
				Kind:       schedule.KindExpPlanned,
				DateYMD:    f.Date,
				Title:      f.Title,
				Subtitle:   f.RelPath,
				Severity:   schedule.SeverityInfo,
				SourceID:   f.RelPath,
				SourceType: "experiment",
			})
		}
	}
	return events
}

type vaultIndexEntry struct {
	RelPath string `json:"rel_path"`
	Title   string `json:"title"`
	Date    string `json:"date,omitempty"`
	Folder  string `json:"folder,omitempty"`
	Size    int64  `json:"size_bytes"`
}

func scanVaultAsterML(vaultRoot string) []vaultIndexEntry {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil
	}
	var out []vaultIndexEntry
	_ = filepath.WalkDir(vaultRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(name), ".asterml") {
			return nil
		}
		rel, rerr := filepath.Rel(vaultRoot, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		info, _ := d.Info()
		var sz int64
		if info != nil {
			sz = info.Size()
		}
		title := strings.TrimSuffix(name, filepath.Ext(name))
		date := ""
		if raw, rerr := os.ReadFile(p); rerr == nil {
			meta := asterdoc.InspectExperiment(string(raw), nil)
			if meta.Title != "" {
				title = meta.Title
			}
			if len(meta.ScheduledDate) >= 10 {
				date = meta.ScheduledDate[:10]
			} else {
				date = extractFrontmatterDate(string(raw))
			}
		}
		folder := filepath.ToSlash(filepath.Dir(rel))
		if folder == "." {
			folder = ""
		}
		out = append(out, vaultIndexEntry{
			RelPath: rel,
			Title:   title,
			Date:    date,
			Folder:  folder,
			Size:    sz,
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out
}

func readVaultIndex(vaultRoot, query string, offset, limit int) (string, error) {
	all := scanVaultAsterML(vaultRoot)
	q := strings.ToLower(strings.TrimSpace(query))
	var filtered []vaultIndexEntry
	for _, e := range all {
		if q != "" {
			hay := strings.ToLower(e.RelPath + " " + e.Title + " " + e.Date + " " + e.Folder)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, e)
	}
	return marshalWorkspaceJSON(map[string]any{
		"engine": "astercore",
		"total":  len(filtered),
		"files":  sliceWindow(filtered, offset, limit),
	})
}

func extractFrontmatterDate(raw string) string {
	lines := strings.Split(raw, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	for _, line := range lines[1:] {
		trim := strings.TrimSpace(line)
		if trim == "---" {
			break
		}
		if strings.HasPrefix(trim, "date:") {
			val := strings.TrimSpace(strings.TrimPrefix(trim, "date:"))
			val = strings.Trim(val, `"'`)
			if len(val) >= 10 {
				return val[:10]
			}
		}
	}
	return ""
}

func sliceWindow[T any](items []T, offset, limit int) []T {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return []T{}
	}
	end := len(items)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	return items[offset:end]
}

func marshalWorkspaceJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}
