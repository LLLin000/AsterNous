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
	"github.com/LLLin000/AsterNous/pkg/host"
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
		return readVivariumURI(vaultRoot, hostPart, pathPart, qParam, offset, limit)
	case "calendar":
		return readCalendarURI(vaultRoot, hostPart, pathPart, u.Query(), qParam, offset, limit)
	case "timer":
		return marshalWorkspaceJSON(map[string]any{
			"engine": "astercore",
			"timers": []any{},
			"note":   "no active runtime timers on disk-only host",
		})
	case "vault":
		if hostPart == "index" || hostPart == "files" {
			return readVaultIndex(vaultRoot, qParam, offset, limit)
		}
		if hostPart == "file" && strings.TrimSpace(pathPart) != "" {
			return readVaultFile(vaultRoot, pathPart, offset, limit)
		}
		return "", fmt.Errorf("unsupported vault workspace URI %q", uri)
	default:
		return "", fmt.Errorf("unsupported workspace scheme %q", scheme)
	}
}

func readVaultFile(vaultRoot, rawRel string, offset, limit int) (string, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return "", fmt.Errorf("vault root is not configured")
	}
	rel := filepath.ToSlash(filepath.Clean(strings.TrimLeft(strings.TrimSpace(rawRel), "/")))
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rawRel) {
		return "", fmt.Errorf("[INVALID_ARGS] unsafe vault file path %q", rawRel)
	}
	absRoot, err := filepath.Abs(vaultRoot)
	if err != nil {
		return "", err
	}
	abs := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(rel)))
	checkRel, err := filepath.Rel(absRoot, abs)
	if err != nil || strings.HasPrefix(checkRel, "..") || filepath.IsAbs(checkRel) {
		return "", fmt.Errorf("[SECURITY_BLOCKED] path %q escapes vault root", rawRel)
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return "", fmt.Errorf("[NOT_FOUND] vault file %q: %w", rel, err)
	}
	content := string(raw)
	truncated := false
	if offset > 0 || limit > 0 {
		lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
		start := offset
		if start < 0 {
			start = 0
		}
		if start > len(lines) {
			start = len(lines)
		}
		end := len(lines)
		if limit > 0 && start+limit < end {
			end = start + limit
			truncated = true
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return marshalWorkspaceJSON(map[string]any{
		"engine":    "astercore",
		"rel_path":  rel,
		"content":   content,
		"truncated": truncated,
	})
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

type pantryMetaRecord struct {
	ItemType          string   `json:"item_type,omitempty"`
	SampleKind        string   `json:"sample_kind,omitempty"`
	Passage           string   `json:"passage,omitempty"`
	FrozenOn          string   `json:"frozen_on,omitempty"`
	CryoMedium        string   `json:"cryo_medium,omitempty"`
	Concentration     string   `json:"concentration,omitempty"`
	Operator          string   `json:"operator,omitempty"`
	VesselID          string   `json:"vessel_id,omitempty"`
	CatalogNo         string   `json:"catalog_no,omitempty"`
	LotNo             string   `json:"lot_no,omitempty"`
	VolumeNote        string   `json:"volume_note,omitempty"`
	ProductURL        string   `json:"product_url,omitempty"`
	Notes             string   `json:"notes,omitempty"`
	BoxID             string   `json:"box_id,omitempty"`
	BoxSlot           string   `json:"box_slot,omitempty"`
	BoxSlots          []string `json:"box_slots,omitempty"`
	RemainingQty      float64  `json:"remaining_qty,omitempty"`
	QtyUnit           string   `json:"qty_unit,omitempty"`
	LowStockThreshold float64  `json:"low_stock_threshold,omitempty"`
	ExpiresOn         string   `json:"expires_on,omitempty"`
	RestockBy         string   `json:"restock_by,omitempty"`
}

func (m *pantryMetaRecord) UnmarshalJSON(data []byte) error {
	var raw struct {
		// Real AsterLab camelCase tags
		ItemType          string   `json:"itemType"`
		SampleKind        string   `json:"sampleKind"`
		Passage           string   `json:"passage"`
		FrozenOn          string   `json:"frozenOn"`
		CryoMedium        string   `json:"cryoMedium"`
		Concentration     string   `json:"concentration"`
		Operator          string   `json:"operator"`
		VesselID          string   `json:"vesselId"`
		CatalogNo         string   `json:"catalogNo"`
		LotNo             string   `json:"lotNo"`
		VolumeNote        string   `json:"volumeNote"`
		ProductURL        string   `json:"productUrl"`
		Notes             string   `json:"notes"`
		BoxID             string   `json:"boxId"`
		BoxSlot           string   `json:"boxSlot"`
		BoxSlots          []string `json:"boxSlots"`
		RemainingQty      *float64 `json:"remainingQty"`
		QtyUnit           string   `json:"qtyUnit"`
		LowStockThreshold *float64 `json:"lowStockThreshold"`
		ExpiresOn         string   `json:"expiresOn"`
		RestockBy         string   `json:"restockBy"`

		// Legacy snake_case fallbacks
		ItemTypeSnake          string   `json:"item_type"`
		SampleKindSnake        string   `json:"sample_kind"`
		FrozenOnSnake          string   `json:"frozen_on"`
		CryoMediumSnake        string   `json:"cryo_medium"`
		VesselIDSnake          string   `json:"vessel_id"`
		CatalogNoSnake         string   `json:"catalog_no"`
		CatalogNumberSnake     string   `json:"catalog_number"`
		LotNoSnake             string   `json:"lot_no"`
		LotNumberSnake         string   `json:"lot_number"`
		VolumeNoteSnake        string   `json:"volume_note"`
		ProductURLSnake        string   `json:"product_url"`
		BoxIDSnake             string   `json:"box_id"`
		BoxSlotSnake           string   `json:"box_slot"`
		BoxSlotsSnake          []string `json:"box_slots"`
		RemainingQtySnake      *float64 `json:"remaining_qty"`
		QtyUnitSnake           string   `json:"qty_unit"`
		LowStockThresholdSnake *float64 `json:"low_stock_threshold"`
		ExpiresOnSnake         string   `json:"expires_on"`
		RestockBySnake         string   `json:"restock_by"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.ItemType = firstNonEmpty(raw.ItemType, raw.ItemTypeSnake)
	m.SampleKind = firstNonEmpty(raw.SampleKind, raw.SampleKindSnake)
	m.Passage = raw.Passage
	m.FrozenOn = firstNonEmpty(raw.FrozenOn, raw.FrozenOnSnake)
	m.CryoMedium = firstNonEmpty(raw.CryoMedium, raw.CryoMediumSnake)
	m.Concentration = raw.Concentration
	m.Operator = raw.Operator
	m.VesselID = firstNonEmpty(raw.VesselID, raw.VesselIDSnake)
	m.CatalogNo = firstNonEmpty(raw.CatalogNo, raw.CatalogNoSnake, raw.CatalogNumberSnake)
	m.LotNo = firstNonEmpty(raw.LotNo, raw.LotNoSnake, raw.LotNumberSnake)
	m.VolumeNote = firstNonEmpty(raw.VolumeNote, raw.VolumeNoteSnake)
	m.ProductURL = firstNonEmpty(raw.ProductURL, raw.ProductURLSnake)
	m.Notes = raw.Notes
	m.BoxID = firstNonEmpty(raw.BoxID, raw.BoxIDSnake)
	m.BoxSlot = firstNonEmpty(raw.BoxSlot, raw.BoxSlotSnake)
	if len(raw.BoxSlots) > 0 {
		m.BoxSlots = raw.BoxSlots
	} else if len(raw.BoxSlotsSnake) > 0 {
		m.BoxSlots = raw.BoxSlotsSnake
	}
	if raw.RemainingQty != nil {
		m.RemainingQty = *raw.RemainingQty
	} else if raw.RemainingQtySnake != nil {
		m.RemainingQty = *raw.RemainingQtySnake
	}
	m.QtyUnit = firstNonEmpty(raw.QtyUnit, raw.QtyUnitSnake)
	if raw.LowStockThreshold != nil {
		m.LowStockThreshold = *raw.LowStockThreshold
	} else if raw.LowStockThresholdSnake != nil {
		m.LowStockThreshold = *raw.LowStockThresholdSnake
	}
	m.ExpiresOn = firstNonEmpty(raw.ExpiresOn, raw.ExpiresOnSnake)
	m.RestockBy = firstNonEmpty(raw.RestockBy, raw.RestockBySnake)
	return nil
}

type pantryRecord struct {
	Type                string            `json:"type"`
	ID                  string            `json:"id"`
	LabelCode           string            `json:"label_code,omitempty"`
	ProjectID           string            `json:"project_id,omitempty"`
	Name                string            `json:"name"`
	Location            string            `json:"location,omitempty"`
	Status              string            `json:"status,omitempty"`
	PurchasedOn         string            `json:"purchased_on,omitempty"`
	OpenedOn            string            `json:"opened_on,omitempty"`
	ShelfLifeDays       *uint32           `json:"shelf_life_days,omitempty"`
	OpenedShelfLifeDays *uint32           `json:"opened_shelf_life_days,omitempty"`
	ExpiresOn           string            `json:"expires_on,omitempty"`
	RestockBy           string            `json:"restock_by,omitempty"`
	LotNumber           string            `json:"lot_number,omitempty"`
	CatalogNumber       string            `json:"catalog_number,omitempty"`
	RemainingQty        float64           `json:"remaining_qty,omitempty"`
	LowStockThreshold   float64           `json:"low_stock_threshold,omitempty"`
	QtyUnit             string            `json:"qty_unit,omitempty"`
	Exhausted           bool              `json:"exhausted,omitempty"`
	Revision            int64             `json:"revision,omitempty"`
	CreatedAt           string            `json:"created_at,omitempty"`
	UpdatedAt           string            `json:"updated_at,omitempty"`
	BoxID               string            `json:"box_id,omitempty"`
	BoxSlot             string            `json:"box_slot,omitempty"`
	BoxSlots            []string          `json:"box_slots,omitempty"`
	Notes               string            `json:"notes,omitempty"`
	Meta                *pantryMetaRecord `json:"meta,omitempty"`

	// Box fields
	Kind     string `json:"kind,omitempty"`
	ZoneKey  string `json:"zone_key,omitempty"`
	ShelfPos string `json:"shelf_pos,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Cols     int    `json:"cols,omitempty"`

	// Vivarium fields
	Species        string  `json:"species,omitempty"`
	Strain         string  `json:"strain,omitempty"`
	Genotype       string  `json:"genotype,omitempty"`
	CageCode       string  `json:"cage_code,omitempty"`
	MaleCount      int     `json:"male_count,omitempty"`
	FemaleCount    int     `json:"female_count,omitempty"`
	FacilityGrade  string  `json:"facility_grade,omitempty"`
	Room           string  `json:"room,omitempty"`
	RackPos        string  `json:"rack_pos,omitempty"`
	DOB            string  `json:"dob,omitempty"`
	ArrivedOn      string  `json:"arrived_on,omitempty"`
	QuarantineDays int     `json:"quarantine_days,omitempty"`
	WeightG        float64 `json:"weight_g,omitempty"`
	IACUCNo        string  `json:"iacuc_no,omitempty"`
	IACUCExpiresOn string  `json:"iacuc_expires_on,omitempty"`
	Vendor         string  `json:"vendor,omitempty"`
	CertNo         string  `json:"cert_no,omitempty"`
	IDMethod       string  `json:"id_method,omitempty"`
	AnimalIDs      string  `json:"animal_ids,omitempty"`
	ExperimentRef  string  `json:"experiment_ref,omitempty"`
	HealthNotes    string  `json:"health_notes,omitempty"`
}

// UnmarshalJSON decodes both real AsterLab camelCase pantry.jsonl records
// (including nested meta, box, and vivarium fields) and legacy snake_case records.
func (r *pantryRecord) UnmarshalJSON(data []byte) error {
	var raw struct {
		Type     string `json:"type"`
		ID       string `json:"id"`
		Name     string `json:"name"`
		Location string `json:"location"`
		Status   string `json:"status"`
		Notes    string `json:"notes"`
		Revision int64  `json:"revision"`

		// Reagent camelCase
		LabelCode           string            `json:"labelCode"`
		ProjectID           string            `json:"projectId"`
		PurchasedOn         string            `json:"purchasedOn"`
		OpenedOn            string            `json:"openedOn"`
		ShelfLifeDays       *uint32           `json:"shelfLifeDays"`
		OpenedShelfLifeDays *uint32           `json:"openedShelfLifeDays"`
		ExpiresOn           string            `json:"expiresOn"`
		RestockBy           string            `json:"restockBy"`
		LotNo               string            `json:"lotNo"`
		CatalogNo           string            `json:"catalogNo"`
		RemainingQty        *float64          `json:"remainingQty"`
		LowStockThreshold   *float64          `json:"lowStockThreshold"`
		QtyUnit             string            `json:"qtyUnit"`
		Exhausted           bool              `json:"exhausted"`
		CreatedAt           string            `json:"createdAt"`
		UpdatedAt           string            `json:"updatedAt"`
		BoxID               string            `json:"boxId"`
		BoxSlot             string            `json:"boxSlot"`
		BoxSlots            []string          `json:"boxSlots"`
		Meta                *pantryMetaRecord `json:"meta"`

		// Reagent snake_case
		LabelCodeSnake           string   `json:"label_code"`
		ProjectIDSnake           string   `json:"project_id"`
		PurchasedOnSnake         string   `json:"purchased_on"`
		OpenedOnSnake            string   `json:"opened_on"`
		ShelfLifeDaysSnake       *uint32  `json:"shelf_life_days"`
		OpenedShelfLifeDaysSnake *uint32  `json:"opened_shelf_life_days"`
		ExpiresOnSnake           string   `json:"expires_on"`
		RestockBySnake           string   `json:"restock_by"`
		LotNumberSnake           string   `json:"lot_number"`
		CatalogNumberSnake       string   `json:"catalog_number"`
		RemainingQtySnake        *float64 `json:"remaining_qty"`
		LowStockThresholdSnake   *float64 `json:"low_stock_threshold"`
		QtyUnitSnake             string   `json:"qty_unit"`
		CreatedAtSnake           string   `json:"created_at"`
		UpdatedAtSnake           string   `json:"updated_at"`
		BoxIDSnake               string   `json:"box_id"`
		BoxSlotSnake             string   `json:"box_slot"`
		BoxSlotsSnake            []string `json:"box_slots"`

		// Box camelCase & snake_case
		Kind          string `json:"kind"`
		ZoneKey       string `json:"zoneKey"`
		ZoneKeySnake  string `json:"zone_key"`
		ShelfPos      string `json:"shelfPos"`
		ShelfPosSnake string `json:"shelf_pos"`
		Rows          int    `json:"rows"`
		Cols          int    `json:"cols"`

		// Vivarium camelCase
		Species        string   `json:"species"`
		Strain         string   `json:"strain"`
		Genotype       string   `json:"genotype"`
		CageCode       string   `json:"cageCode"`
		MaleCount      *int     `json:"maleCount"`
		FemaleCount    *int     `json:"femaleCount"`
		FacilityGrade  string   `json:"facilityGrade"`
		Room           string   `json:"room"`
		RackPos        string   `json:"rackPos"`
		DOB            string   `json:"dob"`
		ArrivedOn      string   `json:"arrivedOn"`
		QuarantineDays *int     `json:"quarantineDays"`
		WeightG        *float64 `json:"weightG"`
		IACUCNo        string   `json:"iacucNo"`
		IACUCExpiresOn string   `json:"iacucExpiresOn"`
		Vendor         string   `json:"vendor"`
		CertNo         string   `json:"certNo"`
		IDMethod       string   `json:"idMethod"`
		AnimalIDs      string   `json:"animalIds"`
		ExperimentRef  string   `json:"experimentRef"`
		HealthNotes    string   `json:"healthNotes"`

		// Vivarium snake_case
		CageCodeSnake       string   `json:"cage_code"`
		MaleCountSnake      *int     `json:"male_count"`
		FemaleCountSnake    *int     `json:"female_count"`
		FacilityGradeSnake  string   `json:"facility_grade"`
		RackPosSnake        string   `json:"rack_pos"`
		ArrivedOnSnake      string   `json:"arrived_on"`
		QuarantineDaysSnake *int     `json:"quarantine_days"`
		WeightGSnake        *float64 `json:"weight_g"`
		IACUCNoSnake        string   `json:"iacuc_no"`
		IACUCExpiresOnSnake string   `json:"iacuc_expires_on"`
		CertNoSnake         string   `json:"cert_no"`
		IDMethodSnake       string   `json:"id_method"`
		AnimalIDsSnake      string   `json:"animal_ids"`
		ExperimentRefSnake  string   `json:"experiment_ref"`
		HealthNotesSnake    string   `json:"health_notes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}

	r.Type = raw.Type
	r.ID = raw.ID
	r.LabelCode = firstNonEmpty(raw.LabelCode, raw.LabelCodeSnake)
	r.ProjectID = firstNonEmpty(raw.ProjectID, raw.ProjectIDSnake)
	r.Name = raw.Name
	r.Location = raw.Location
	r.Status = raw.Status
	r.PurchasedOn = firstNonEmpty(raw.PurchasedOn, raw.PurchasedOnSnake)
	r.OpenedOn = firstNonEmpty(raw.OpenedOn, raw.OpenedOnSnake)
	if raw.ShelfLifeDays != nil {
		r.ShelfLifeDays = raw.ShelfLifeDays
	} else {
		r.ShelfLifeDays = raw.ShelfLifeDaysSnake
	}
	if raw.OpenedShelfLifeDays != nil {
		r.OpenedShelfLifeDays = raw.OpenedShelfLifeDays
	} else {
		r.OpenedShelfLifeDays = raw.OpenedShelfLifeDaysSnake
	}
	r.ExpiresOn = firstNonEmpty(raw.ExpiresOn, raw.ExpiresOnSnake)
	r.RestockBy = firstNonEmpty(raw.RestockBy, raw.RestockBySnake)
	r.LotNumber = firstNonEmpty(raw.LotNo, raw.LotNumberSnake)
	r.CatalogNumber = firstNonEmpty(raw.CatalogNo, raw.CatalogNumberSnake)
	if raw.RemainingQty != nil {
		r.RemainingQty = *raw.RemainingQty
	} else if raw.RemainingQtySnake != nil {
		r.RemainingQty = *raw.RemainingQtySnake
	}
	if raw.LowStockThreshold != nil {
		r.LowStockThreshold = *raw.LowStockThreshold
	} else if raw.LowStockThresholdSnake != nil {
		r.LowStockThreshold = *raw.LowStockThresholdSnake
	}
	r.QtyUnit = firstNonEmpty(raw.QtyUnit, raw.QtyUnitSnake)
	r.Exhausted = raw.Exhausted
	r.Revision = raw.Revision
	r.CreatedAt = firstNonEmpty(raw.CreatedAt, raw.CreatedAtSnake)
	r.UpdatedAt = firstNonEmpty(raw.UpdatedAt, raw.UpdatedAtSnake)
	r.BoxID = firstNonEmpty(raw.BoxID, raw.BoxIDSnake)
	r.BoxSlot = firstNonEmpty(raw.BoxSlot, raw.BoxSlotSnake)
	if len(raw.BoxSlots) > 0 {
		r.BoxSlots = raw.BoxSlots
	} else if len(raw.BoxSlotsSnake) > 0 {
		r.BoxSlots = raw.BoxSlotsSnake
	}
	r.Notes = raw.Notes
	r.Meta = raw.Meta

	// Box fields
	r.Kind = raw.Kind
	r.ZoneKey = firstNonEmpty(raw.ZoneKey, raw.ZoneKeySnake)
	r.ShelfPos = firstNonEmpty(raw.ShelfPos, raw.ShelfPosSnake)
	r.Rows = raw.Rows
	r.Cols = raw.Cols

	// Vivarium fields
	r.Species = raw.Species
	r.Strain = raw.Strain
	r.Genotype = raw.Genotype
	r.CageCode = firstNonEmpty(raw.CageCode, raw.CageCodeSnake)
	if raw.MaleCount != nil {
		r.MaleCount = *raw.MaleCount
	} else if raw.MaleCountSnake != nil {
		r.MaleCount = *raw.MaleCountSnake
	}
	if raw.FemaleCount != nil {
		r.FemaleCount = *raw.FemaleCount
	} else if raw.FemaleCountSnake != nil {
		r.FemaleCount = *raw.FemaleCountSnake
	}
	r.FacilityGrade = firstNonEmpty(raw.FacilityGrade, raw.FacilityGradeSnake)
	r.Room = raw.Room
	r.RackPos = firstNonEmpty(raw.RackPos, raw.RackPosSnake)
	r.DOB = raw.DOB
	r.ArrivedOn = firstNonEmpty(raw.ArrivedOn, raw.ArrivedOnSnake)
	if raw.QuarantineDays != nil {
		r.QuarantineDays = *raw.QuarantineDays
	} else if raw.QuarantineDaysSnake != nil {
		r.QuarantineDays = *raw.QuarantineDaysSnake
	}
	if raw.WeightG != nil {
		r.WeightG = *raw.WeightG
	} else if raw.WeightGSnake != nil {
		r.WeightG = *raw.WeightGSnake
	}
	r.IACUCNo = firstNonEmpty(raw.IACUCNo, raw.IACUCNoSnake)
	r.IACUCExpiresOn = firstNonEmpty(raw.IACUCExpiresOn, raw.IACUCExpiresOnSnake)
	r.Vendor = raw.Vendor
	r.CertNo = firstNonEmpty(raw.CertNo, raw.CertNoSnake)
	r.IDMethod = firstNonEmpty(raw.IDMethod, raw.IDMethodSnake)
	r.AnimalIDs = firstNonEmpty(raw.AnimalIDs, raw.AnimalIDsSnake)
	r.ExperimentRef = firstNonEmpty(raw.ExperimentRef, raw.ExperimentRefSnake)
	r.HealthNotes = firstNonEmpty(raw.HealthNotes, raw.HealthNotesSnake)

	if r.Meta != nil {
		r.applyMeta(r.Meta)
	}
	return nil
}

func (r *pantryRecord) applyMeta(m *pantryMetaRecord) {
	if m == nil {
		return
	}
	r.Meta = m
	if m.CatalogNo != "" {
		r.CatalogNumber = m.CatalogNo
	}
	if m.LotNo != "" {
		r.LotNumber = m.LotNo
	}
	if m.RemainingQty != 0 {
		r.RemainingQty = m.RemainingQty
	}
	if m.LowStockThreshold != 0 {
		r.LowStockThreshold = m.LowStockThreshold
	}
	if m.QtyUnit != "" {
		r.QtyUnit = m.QtyUnit
	}
	if m.BoxID != "" {
		r.BoxID = m.BoxID
	}
	if m.BoxSlot != "" {
		r.BoxSlot = m.BoxSlot
	}
	if len(m.BoxSlots) > 0 {
		r.BoxSlots = m.BoxSlots
	}
	if m.ExpiresOn != "" {
		r.ExpiresOn = m.ExpiresOn
	}
	if m.RestockBy != "" {
		r.RestockBy = m.RestockBy
	}
	if m.Notes != "" {
		r.Notes = m.Notes
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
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
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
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
		case "reagent", "item":
			if _, ok := reagents[rec.ID]; !ok {
				rOrder = append(rOrder, rec.ID)
			}
			reagents[rec.ID] = rec
		case "meta":
			if existing, ok := reagents[rec.ID]; ok && rec.Meta != nil {
				existing.applyMeta(rec.Meta)
				reagents[rec.ID] = existing
			}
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
	if hostPart == "box" && pathPart != "" {
		for _, b := range boxes {
			if b.ID == pathPart {
				return marshalWorkspaceJSON(b)
			}
		}
		return "", fmt.Errorf("pantry box %q not found", pathPart)
	}
	if hostPart == "item" && pathPart != "" {
		for _, r := range reagents {
			if r.ID == pathPart || (r.LabelCode != "" && r.LabelCode == pathPart) {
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
		case "", "all", "items", "search", "matched":
			// matched on disk-only returns all matching query
		default:
			return "", fmt.Errorf("unsupported pantry:// view %q", hostPart)
		}
		if q != "" {
			hay := strings.ToLower(r.ID + " " + r.LabelCode + " " + r.Name + " " + r.Location + " " + r.LotNumber + " " + r.CatalogNumber + " " + r.Status + " " + r.BoxID + " " + r.Notes)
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

func readVivariumURI(vaultRoot, hostPart, pathPart, query string, offset, limit int) (string, error) {
	_, _, viv, err := loadPantryJSONL(vaultRoot)
	if err != nil {
		return "", err
	}
	if hostPart == "cage" && pathPart != "" {
		for _, v := range viv {
			if v.ID == pathPart || (v.CageCode != "" && v.CageCode == pathPart) {
				return marshalWorkspaceJSON(v)
			}
		}
		return "", fmt.Errorf("vivarium cage %q not found", pathPart)
	}
	today := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	q := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]pantryRecord, 0, len(viv))
	for _, v := range viv {
		if hostPart == "alerts" && (v.IACUCExpiresOn == "" || v.IACUCExpiresOn > today) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(v.ID + " " + v.Name + " " + v.CageCode + " " + v.Strain + " " + v.Location + " " + v.Room + " " + v.RackPos + " " + v.IACUCNo)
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
	case "week":
		cutoff := time.Now().AddDate(0, 0, 7).Format("2006-01-02")
		for _, ev := range sorted {
			if ev.DateYMD >= today && ev.DateYMD <= cutoff {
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
	case "all", "events":
		matched = sorted
		if dateExpr := vals.Get("date"); dateExpr != "" {
			if parsed, perr := host.ParseWorkspaceURI("calendar://events?date=" + dateExpr); perr == nil {
				if fe, ok := parsed.Filters["date"]; ok {
					var dateMatched []schedule.Event
					for _, ev := range matched {
						if host.MatchStringFilter(ev.DateYMD, fe) {
							dateMatched = append(dateMatched, ev)
						}
					}
					matched = dateMatched
				}
			}
		}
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
