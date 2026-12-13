package scimath

import (
	"fmt"
	"strings"
)

type InputDecl struct {
	ID    string
	Label string
	Value float64
	Unit  string
}

type DerivedDecl struct {
	ID          string
	Label       string
	Expr        string
	DisplayUnit string
}

type ConstraintDecl struct {
	ID      string
	Expr    string
	Message string
}

type PlateAssignment struct {
	Well  string
	Group string
}

type SceneSpec struct {
	ID          string
	Title       string
	Groups      []string
	Inputs      []InputDecl
	Derived     []DerivedDecl
	Constraints []ConstraintDecl
}

type EvalResult struct {
	Vars       map[string]Quantity
	Formatted  map[string]string
	Violations []string
	Wells      []PlateAssignment
	LLMCalls   int
}

type RuntimeScene struct {
	Spec     SceneSpec
	LastEval EvalResult
}

func NewRuntimeScene(spec SceneSpec) (*RuntimeScene, error) {
	rs := &RuntimeScene{Spec: spec}
	if err := rs.Evaluate(); err != nil {
		return nil, err
	}
	return rs, nil
}

// Patch mutates an input locally and re-evaluates with 0 LLM calls.
func (rs *RuntimeScene) Patch(inputID string, val float64) error {
	found := false
	for i := range rs.Spec.Inputs {
		if rs.Spec.Inputs[i].ID == inputID {
			rs.Spec.Inputs[i].Value = val
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("unknown input %q", inputID)
	}
	return rs.Evaluate()
}

func (rs *RuntimeScene) Evaluate() error {
	vars := make(map[string]Quantity, len(rs.Spec.Inputs)+len(rs.Spec.Derived))
	formatted := make(map[string]string, len(rs.Spec.Inputs)+len(rs.Spec.Derived))

	for _, in := range rs.Spec.Inputs {
		q, err := NewQuantity(in.Value, in.Unit)
		if err != nil {
			return fmt.Errorf("input %s: %w", in.ID, err)
		}
		vars[in.ID] = q
		f, _ := q.Format(in.Unit)
		formatted[in.ID] = f
	}

	for _, d := range rs.Spec.Derived {
		q, err := Eval(d.Expr, vars)
		if err != nil {
			return fmt.Errorf("derived %s (%s): %w", d.ID, d.Expr, err)
		}
		vars[d.ID] = q
		f, err := q.Format(d.DisplayUnit)
		if err != nil {
			return fmt.Errorf("derived %s format: %w", d.ID, err)
		}
		formatted[d.ID] = f
	}

	var violations []string
	for _, c := range rs.Spec.Constraints {
		q, err := Eval(c.Expr, vars)
		if err != nil {
			return fmt.Errorf("constraint %s: %w", c.ID, err)
		}
		if q.Base == 0 {
			violations = append(violations, c.Message)
		}
	}

	var wells []PlateAssignment
	if repQ, ok := vars["replicates"]; ok && len(rs.Spec.Groups) > 0 {
		reps := int(repQ.Base)
		idx := 0
		for _, g := range rs.Spec.Groups {
			for r := 0; r < reps; r++ {
				wellIdx := idx % 96
				row := "ABCDEFGH"[wellIdx/12]
				col := (wellIdx % 12) + 1
				well := fmt.Sprintf("%c%02d", row, col)
				if plate := idx/96 + 1; plate > 1 {
					well = fmt.Sprintf("P%d:%s", plate, well)
				}
				wells = append(wells, PlateAssignment{
					Well:  well,
					Group: g,
				})
				idx++
			}
		}
	}

	rs.LastEval = EvalResult{
		Vars:       vars,
		Formatted:  formatted,
		Violations: violations,
		Wells:      wells,
		LLMCalls:   0,
	}
	return nil
}

// CompileToAsterML losslessly projects the live scene into standard .asterml fenced blocks.
func (rs *RuntimeScene) CompileToAsterML() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("## %s\n\n", rs.Spec.Title))

	if len(rs.Spec.Groups) > 0 && len(rs.LastEval.Wells) > 0 {
		b.WriteString("```group_table\n")
		b.WriteString("id: grp-1\n")
		b.WriteString("columns: [Group, Replicates]\n")
		b.WriteString("rows:\n")
		repStr := rs.LastEval.Formatted["replicates"]
		for _, g := range rs.Spec.Groups {
			b.WriteString(fmt.Sprintf("  - [%s, %s]\n", g, repStr))
		}
		b.WriteString("```\n\n")

		plates := (len(rs.LastEval.Wells) + 95) / 96
		b.WriteString("```plate\n")
		b.WriteString("id: plate-1\n")
		if plates > 1 {
			b.WriteString(fmt.Sprintf("format: 96-well x %d plates\n", plates))
		} else {
			b.WriteString("format: 96-well\n")
		}
		b.WriteString("assignments:\n")
		for _, w := range rs.LastEval.Wells {
			b.WriteString(fmt.Sprintf("  %s: %s\n", w.Well, w.Group))
		}
		b.WriteString("```\n\n")
	}

	b.WriteString("```calculator\n")
	b.WriteString(fmt.Sprintf("id: calc-%s\n", rs.Spec.ID))
	b.WriteString("inputs:\n")
	for _, in := range rs.Spec.Inputs {
		b.WriteString(fmt.Sprintf("  %s: %s\n", in.ID, rs.LastEval.Formatted[in.ID]))
	}
	b.WriteString("outputs:\n")
	for _, d := range rs.Spec.Derived {
		b.WriteString(fmt.Sprintf("  %s: %s\n", d.ID, rs.LastEval.Formatted[d.ID]))
	}
	if len(rs.Spec.Derived) > 0 {
		b.WriteString("derived:\n")
		for _, d := range rs.Spec.Derived {
			b.WriteString(fmt.Sprintf("  - id: %s\n", d.ID))
			if d.Label != "" {
				b.WriteString(fmt.Sprintf("    label: %s\n", d.Label))
			}
			b.WriteString(fmt.Sprintf("    expr: %s\n", d.Expr))
			b.WriteString(fmt.Sprintf("    display_unit: %s\n", d.DisplayUnit))
			b.WriteString(fmt.Sprintf("    value: %s\n", rs.LastEval.Formatted[d.ID]))
		}
	}
	if len(rs.Spec.Constraints) > 0 {
		b.WriteString("constraints:\n")
		for _, c := range rs.Spec.Constraints {
			b.WriteString(fmt.Sprintf("  - id: %s\n", c.ID))
			b.WriteString(fmt.Sprintf("    expr: %s\n", c.Expr))
			b.WriteString(fmt.Sprintf("    message: %s\n", c.Message))
		}
	}
	b.WriteString("```\n")
	return b.String()
}
