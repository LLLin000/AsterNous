package scimath

import (
	"fmt"
	"math"
	"strings"
)

// Dim tracks scientific base dimensions [Mass(g), Volume(L), Time(s), Amount(mol)].
type Dim struct {
	Mass   int
	Volume int
	Time   int
	Amount int
}

func (d Dim) Equal(other Dim) bool {
	return d == other
}

func (d Dim) Add(other Dim) Dim {
	return Dim{
		Mass:   d.Mass + other.Mass,
		Volume: d.Volume + other.Volume,
		Time:   d.Time + other.Time,
		Amount: d.Amount + other.Amount,
	}
}

func (d Dim) Sub(other Dim) Dim {
	return Dim{
		Mass:   d.Mass - other.Mass,
		Volume: d.Volume - other.Volume,
		Time:   d.Time - other.Time,
		Amount: d.Amount - other.Amount,
	}
}

func (d Dim) String() string {
	switch d {
	case Dim{}:
		return "Dimensionless"
	case Dim{Mass: 1}:
		return "Mass"
	case Dim{Volume: 1}:
		return "Volume"
	case Dim{Time: 1}:
		return "Time"
	case Dim{Amount: 1}:
		return "Amount"
	case Dim{Mass: 1, Volume: -1}:
		return "MassConcentration"
	case Dim{Amount: 1, Volume: -1}:
		return "Molarity"
	case Dim{Volume: -1}:
		return "CellConcentration"
	default:
		return fmt.Sprintf("Dim{M:%d,V:%d,T:%d,N:%d}", d.Mass, d.Volume, d.Time, d.Amount)
	}
}

type unitDef struct {
	scale float64
	dim   Dim
}

var unitTable = map[string]unitDef{
	"":       {1, Dim{}},
	"1":      {1, Dim{}},
	"%":      {0.01, Dim{}},
	"well":       {1, Dim{}},
	"wells":      {1, Dim{}},
	"group":      {1, Dim{}},
	"groups":     {1, Dim{}},
	"cell":       {1, Dim{}},
	"cells":      {1, Dim{}},
	"cell/well":  {1, Dim{}},
	"cells/well": {1, Dim{}},
	"cell/wells": {1, Dim{}},
	"cells/wells": {1, Dim{}},
	// Cell Concentration (base: cells/L)
	"cells/L":  {1, Dim{Volume: -1}},
	"cells/l":  {1, Dim{Volume: -1}},
	"cell/L":   {1, Dim{Volume: -1}},
	"cell/l":   {1, Dim{Volume: -1}},
	"cells/mL": {1e3, Dim{Volume: -1}},
	"cells/ml": {1e3, Dim{Volume: -1}},
	"cell/mL":  {1e3, Dim{Volume: -1}},
	"cell/ml":  {1e3, Dim{Volume: -1}},
	"cells/uL": {1e6, Dim{Volume: -1}},
	"cells/ul": {1e6, Dim{Volume: -1}},
	"cells/µL": {1e6, Dim{Volume: -1}},
	"cells/μL": {1e6, Dim{Volume: -1}},
	"cell/uL":  {1e6, Dim{Volume: -1}},
	"cell/ul":  {1e6, Dim{Volume: -1}},
	"cell/µL":  {1e6, Dim{Volume: -1}},
	"cell/μL":  {1e6, Dim{Volume: -1}},
	// Mass (base: g)
	"kg": {1000, Dim{Mass: 1}},
	"g":  {1, Dim{Mass: 1}},
	"mg": {1e-3, Dim{Mass: 1}},
	"ug": {1e-6, Dim{Mass: 1}},
	"µg": {1e-6, Dim{Mass: 1}},
	"ng": {1e-9, Dim{Mass: 1}},
	"pg": {1e-12, Dim{Mass: 1}},
	// Volume (base: L)
	"L":  {1, Dim{Volume: 1}},
	"mL": {1e-3, Dim{Volume: 1}},
	"uL": {1e-6, Dim{Volume: 1}},
	"µL": {1e-6, Dim{Volume: 1}},
	"nL": {1e-9, Dim{Volume: 1}},
	// Time (base: s)
	"h":   {3600, Dim{Time: 1}},
	"hr":  {3600, Dim{Time: 1}},
	"min": {60, Dim{Time: 1}},
	"s":   {1, Dim{Time: 1}},
	// Amount (base: mol)
	"mol":  {1, Dim{Amount: 1}},
	"mmol": {1e-3, Dim{Amount: 1}},
	"umol": {1e-6, Dim{Amount: 1}},
	"µmol": {1e-6, Dim{Amount: 1}},
	"nmol": {1e-9, Dim{Amount: 1}},
	// Mass Concentration (base: g/L)
	"g/L":   {1, Dim{Mass: 1, Volume: -1}},
	"mg/mL": {1, Dim{Mass: 1, Volume: -1}},
	"ug/mL": {1e-3, Dim{Mass: 1, Volume: -1}},
	"µg/mL": {1e-3, Dim{Mass: 1, Volume: -1}},
	"ng/mL": {1e-6, Dim{Mass: 1, Volume: -1}},
	// Molarity (base: mol/L)
	"M":  {1, Dim{Amount: 1, Volume: -1}},
	"mM": {1e-3, Dim{Amount: 1, Volume: -1}},
	"uM": {1e-6, Dim{Amount: 1, Volume: -1}},
	"µM": {1e-6, Dim{Amount: 1, Volume: -1}},
	"nM": {1e-9, Dim{Amount: 1, Volume: -1}},
}

// Quantity stores a value normalized to base units alongside its dimension.
type Quantity struct {
	Base float64
	Dim  Dim
}

func NewQuantity(val float64, unit string) (Quantity, error) {
	u, ok := unitTable[strings.TrimSpace(unit)]
	if !ok {
		return Quantity{}, fmt.Errorf("unknown unit %q", unit)
	}
	return Quantity{Base: val * u.scale, Dim: u.dim}, nil
}

func MustQuantity(val float64, unit string) Quantity {
	q, err := NewQuantity(val, unit)
	if err != nil {
		panic(err)
	}
	return q
}

func (q Quantity) In(unit string) (float64, error) {
	u, ok := unitTable[strings.TrimSpace(unit)]
	if !ok {
		return 0, fmt.Errorf("unknown target unit %q", unit)
	}
	if !q.Dim.Equal(u.dim) {
		return 0, fmt.Errorf("dimension mismatch: cannot convert %s to %s (%s)", q.Dim, unit, u.dim)
	}
	return roundFloat(q.Base/u.scale, 9), nil
}

func (q Quantity) Format(unit string) (string, error) {
	v, err := q.In(unit)
	if err != nil {
		return "", err
	}
	if unit == "" || unit == "1" {
		return fmt.Sprintf("%g", v), nil
	}
	if unit == "%" {
		return fmt.Sprintf("%g%%", v), nil
	}
	return fmt.Sprintf("%g %s", v, unit), nil
}

func roundFloat(val float64, places int) float64 {
	p := math.Pow10(places)
	return math.Round(val*p) / p
}
