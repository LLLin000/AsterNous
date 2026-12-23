package runtime

import (
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

// ACIMode selects which tool surface is exposed to the model.
// ACIUnified (the zero value) is the converged, orthogonal scientific tool
// surface (11 tools: read/edit/viz + 7 typed scientific ACI tools + delegate).
// ACIAll/ACIKeyword/ACINLRouter enable optional advisory hints over the exact
// same unified tool surface.
// ACILegacy is an explicit historical 4-primitive mode (read/edit/calc/viz)
// reserved strictly for historical benchmark regression comparisons.
type ACIMode string

const (
	ACIUnified  ACIMode = ""
	ACIAll      ACIMode = "aci_all"
	ACIKeyword  ACIMode = "aci_keyword"
	ACINLRouter ACIMode = "aci_nl_router"
	ACILegacy   ACIMode = "legacy"
)

// IsLegacy reports whether mode explicitly opts into the historical 4-primitive harness.
func (m ACIMode) IsLegacy() bool {
	return m == ACILegacy
}

type (
	ToolRankItem       = aci.ToolRankItem
	ObjectLocateHint   = aci.ObjectLocateHint
	SemanticAdvisor    = aci.SemanticAdvisor
	DraftWidget        = aci.DraftWidget
	OperationTargetRef = asterdoc.OperationTargetRef
	ACIResponse        = aci.Response
)
