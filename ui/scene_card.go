package ui

import (
	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"
)

// SceneCardState aliases the shared AsterCore/vizui SceneCardState so
// AsterNous Chat and AsterLab Notebook/Run share one authoritative renderer.
type SceneCardState = vizui.SceneCardState

// NewSceneCardState wraps an evaluated AsterCore/asterviz.InteractiveScene.
func NewSceneCardState(sc *asterviz.InteractiveScene) *SceneCardState {
	return vizui.NewSceneCardState(sc)
}

// RenderInteractiveSceneCard delegates directly to the shared AsterCore/vizui
// renderer supporting inline, small, medium, and large widget classes.
func RenderInteractiveSceneCard(tok tokens.Tokens, st *SceneCardState, onInsert func(asterml string)) ui.Element {
	return vizui.RenderInteractiveSceneCard(tok, st, onInsert)
}
