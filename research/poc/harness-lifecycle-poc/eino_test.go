package lifecyclepoc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

func init() {
	schema.Register[*einoEditState]()
	schema.Register[*einoApproval]()
}

type diskCheckpointStore struct {
	dir string
}

func (s *diskCheckpointStore) Get(_ context.Context, checkPointID string) ([]byte, bool, error) {
	b, err := os.ReadFile(filepath.Join(s.dir, checkPointID+".chk"))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (s *diskCheckpointStore) Set(_ context.Context, checkPointID string, checkPoint []byte) error {
	return os.WriteFile(filepath.Join(s.dir, checkPointID+".chk"), checkPoint, 0o644)
}

type einoEditState struct {
	DocPath    string
	NewContent string
}

type einoApproval struct {
	Approved bool
}

func compileEinoEditGraph(t *testing.T, cp *diskCheckpointStore, runs *atomic.Int32) compose.Runnable[string, string] {
	t.Helper()
	g := compose.NewGraph[string, string]()
	node := compose.InvokableLambda(func(ctx context.Context, input string) (string, error) {
		wasInterrupted, hasState, st := compose.GetInterruptState[*einoEditState](ctx)
		if !wasInterrupted {
			var req einoEditState
			if err := json.Unmarshal([]byte(input), &req); err != nil {
				return "", err
			}
			return "", compose.StatefulInterrupt(ctx,
				map[string]any{"tool": "edit", "path": req.DocPath},
				&req,
			)
		}
		if !hasState {
			return "", os.ErrInvalid
		}
		_, hasData, ans := compose.GetResumeContext[*einoApproval](ctx)
		if !hasData || !ans.Approved {
			return "edit_rejected", nil
		}
		runs.Add(1)
		if err := os.WriteFile(st.DocPath, []byte(st.NewContent), 0o644); err != nil {
			return "", err
		}
		return "edit_committed", nil
	})
	if err := g.AddLambdaNode("edit_gate", node); err != nil {
		t.Fatal(err)
	}
	if err := g.AddEdge(compose.START, "edit_gate"); err != nil {
		t.Fatal(err)
	}
	if err := g.AddEdge("edit_gate", compose.END); err != nil {
		t.Fatal(err)
	}
	r, err := g.Compile(context.Background(), compose.WithCheckPointStore(cp), compose.WithGraphName("sci-edit"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEino_StatefulInterruptAndResumeFromDiskCheckpoint(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp := &diskCheckpointStore{dir: dir}
	var runs atomic.Int32

	// Process 1: invoke and hit StatefulInterrupt.
	g1 := compileEinoEditGraph(t, cp, &runs)
	reqJSON, _ := json.Marshal(einoEditState{DocPath: docPath, NewContent: "replicates: 4\n"})
	cpID := "cp-edit-001"
	_, err := g1.Invoke(context.Background(), string(reqJSON), compose.WithCheckPointID(cpID))
	if err == nil {
		t.Fatal("expected interrupt error, got nil")
	}
	info, ok := compose.ExtractInterruptInfo(err)
	if !ok || len(info.InterruptContexts) != 1 {
		t.Fatalf("ExtractInterruptInfo failed: err=%v ok=%v info=%+v", err, ok, info)
	}
	if runs.Load() != 0 {
		t.Fatalf("edit executed before approval!")
	}

	// Process 2: fresh compiled graph reading from disk checkpoint.
	g2 := compileEinoEditGraph(t, cp, &runs)
	ctx := compose.ResumeWithData(context.Background(), info.InterruptContexts[0].ID, &einoApproval{Approved: true})
	out, err := g2.Invoke(ctx, "", compose.WithCheckPointID(cpID))
	if err != nil {
		t.Fatalf("resume Invoke: %v", err)
	}
	if out != "edit_committed" || runs.Load() != 1 {
		t.Fatalf("unexpected result out=%q runs=%d", out, runs.Load())
	}
	got, _ := os.ReadFile(docPath)
	if string(got) != "replicates: 4\n" {
		t.Fatalf("unexpected file content: %q", string(got))
	}
}

func TestEino_EditRejectedOnResume(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("replicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp := &diskCheckpointStore{dir: dir}
	var runs atomic.Int32

	g := compileEinoEditGraph(t, cp, &runs)
	reqJSON, _ := json.Marshal(einoEditState{DocPath: docPath, NewContent: "replicates: 99\n"})
	cpID := "cp-edit-002"
	_, err := g.Invoke(context.Background(), string(reqJSON), compose.WithCheckPointID(cpID))
	info, ok := compose.ExtractInterruptInfo(err)
	if !ok || len(info.InterruptContexts) != 1 {
		t.Fatalf("ExtractInterruptInfo failed: err=%v ok=%v", err, ok)
	}

	ctx := compose.ResumeWithData(context.Background(), info.InterruptContexts[0].ID, &einoApproval{Approved: false})
	out, err := g.Invoke(ctx, "", compose.WithCheckPointID(cpID))
	if err != nil {
		t.Fatalf("resume Invoke: %v", err)
	}
	if out != "edit_rejected" || runs.Load() != 0 {
		t.Fatalf("unexpected out=%q runs=%d", out, runs.Load())
	}
	got, _ := os.ReadFile(docPath)
	if string(got) != "replicates: 3\n" {
		t.Fatalf("file mutated despite rejection: %q", string(got))
	}
}
