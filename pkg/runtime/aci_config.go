package runtime

import (
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

// ACIMode selects which tool surface is exposed to the model.
// ACILegacy is the pre-ACI 4-primitive harness (read/edit/calc/viz).
// ACIAll exposes all Scientific ACI actions alongside the 4 primitives.
// ACIKeyword exposes all tools plus keyword-based discover_tools / advisory hints.
// ACINLRouter exposes all tools plus optional INT8 ONNX NL-Router advisory hints,
// degrading cleanly to no advisor (ACIAll) when unavailable.
type ACIMode string

const (
	ACILegacy   ACIMode = ""
	ACIAll      ACIMode = "aci_all"
	ACIKeyword  ACIMode = "aci_keyword"
	ACINLRouter ACIMode = "aci_nl_router"
)

type (
	ToolRankItem       = aci.ToolRankItem
	ObjectLocateHint   = aci.ObjectLocateHint
	SemanticAdvisor    = aci.SemanticAdvisor
	DraftWidget        = aci.DraftWidget
	OperationTargetRef = asterdoc.OperationTargetRef
	ACIResponse        = aci.Response
)
