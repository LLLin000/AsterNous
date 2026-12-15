package runtime

import "github.com/LLLin000/AsterNous/pkg/aci"

// ACIMode selects which tool surface is exposed to the model.
// ACILegacy is the pre-ACI 4-primitive harness (read/edit/calc/viz).
// ACIAll exposes all 12 Scientific ACI actions alongside the 4 primitives.
// ACIKeyword exposes all tools plus keyword-based discover_tools / advisory hints.
// ACINLRouter exposes all tools plus optional INT8 ONNX NL-Router advisory hints.
type ACIMode string

const (
	ACILegacy   ACIMode = ""
	ACIAll      ACIMode = "aci_all"
	ACIKeyword  ACIMode = "aci_keyword"
	ACINLRouter ACIMode = "aci_nl_router"
)

type (
	ToolRankItem     = aci.ToolRankItem
	ObjectLocateHint = aci.ObjectLocateHint
	SemanticAdvisor  = aci.SemanticAdvisor
	DraftWidget      = aci.DraftWidget
	ACIResponse      = aci.Response
)
