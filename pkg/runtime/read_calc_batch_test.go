package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/source"
)

func TestCalcBatchLinkedUnits(t *testing.T) {
	got, err := (&CalcTool{}).InvokableRun(context.Background(), `{"steps":[{"id":"volume","expr":"2 mL"},{"id":"mass","expr":"3 mg"},{"id":"concentration","expr":"mass / volume","display_unit":"mg/mL"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Steps []struct {
			ID        string  `json:"id"`
			Formatted string  `json:"formatted"`
			Base      float64 `json:"base"`
			Dim       string  `json:"dim"`
		} `json:"steps"`
		Final struct {
			ID   string  `json:"id"`
			Base float64 `json:"base"`
			Dim  string  `json:"dim"`
		} `json:"final"`
	}
	if err := json.Unmarshal([]byte(got), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Steps) != 3 || result.Final.ID != "concentration" ||
		result.Final.Dim != "MassConcentration" || result.Final.Base != 1.5 {
		t.Fatalf("unexpected linked calc result: %s", got)
	}
}

func TestReadPublishesSourceProvenance(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "paper.md"), []byte("# Example\nsource text"), 0o600); err != nil {
		t.Fatal(err)
	}
	bus := control.NewEventBus()
	defer bus.Close()
	events, unsubscribe := bus.Subscribe(4)
	defer unsubscribe()
	telemetry := &toolTelemetry{Bus: bus}
	telemetry.SetActiveTurn("session", "turn")
	router := source.NewRouter(source.RouterConfig{VaultRoot: root})
	if _, err := (&ReadTool{Router: router, Telemetry: telemetry}).InvokableRun(
		context.Background(), `{"uri":"vault://paper.md"}`,
	); err != nil {
		t.Fatal(err)
	}
	ev := <-events
	if ev.Kind != control.EventToolResult || ev.ToolName != "read" ||
		ev.SourceID == "" || ev.SourceLabel != "paper.md" || ev.SourceURI != "vault://paper.md" {
		t.Fatalf("missing read provenance: %+v", ev)
	}
}
