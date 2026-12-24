package runtime

import (
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

// ACIMode selects optional advisory hints over the single converged 5-primitive
// scientific tool surface (read, edit, compute, viz, delegate).
// ACIUnified (the zero value) uses the unified tool surface with no advisory hints.
// ACIAll/ACIKeyword/ACINLRouter enable optional advisory hints over the exact
// same 5-primitive tool surface.
type ACIMode string

const (
	ACIUnified  ACIMode = ""
	ACIAll      ACIMode = "aci_all"
	ACIKeyword  ACIMode = "aci_keyword"
	ACINLRouter ACIMode = "aci_nl_router"
	// Deprecated: unified 5-primitive harness is now the sole runtime surface.
	ACILegacy ACIMode = ACIUnified
)

type (
	ToolRankItem       = aci.ToolRankItem
	ObjectLocateHint   = aci.ObjectLocateHint
	SemanticAdvisor    = aci.SemanticAdvisor
	DraftWidget        = aci.DraftWidget
	OperationTargetRef = asterdoc.OperationTargetRef
	ACIResponse        = aci.Response
)
