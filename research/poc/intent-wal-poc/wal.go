package intentwal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var (
	ErrUnsavedDraft   = errors.New("UNSAVED_DRAFT")
	ErrConflict       = errors.New("CONFLICT")
	ErrDeclined       = errors.New("DECLINED")
	ErrSimulatedCrash = errors.New("SIMULATED_CRASH_AFTER_ATOMIC_WRITE")
)

type WALState string

const (
	WALPending   WALState = "PENDING"
	WALCommitted WALState = "COMMITTED"
	WALAborted   WALState = "ABORTED"
)

type WALRecord struct {
	TxID           string   `json:"tx_id"`
	IdempotencyKey string   `json:"idempotency_key"`
	DocPath        string   `json:"doc_path"`
	PrevHash       string   `json:"prev_hash"`
	NextHash       string   `json:"next_hash"`
	State          WALState `json:"state"`
	Timestamp      string   `json:"ts"`
}

type CommitResult struct {
	Deduplicated bool
	NewHash      string
	WritesCount  int
}

type HarnessGate struct {
	WALPath               string
	ApproveFn             func(diffPreview string) bool
	InjectCrashAfterWrite bool
	DiskWrites            int
}

func NewHarnessGate(vaultRoot string, approve func(string) bool) *HarnessGate {
	return &HarnessGate{
		// Explicitly stored under .asterlab/tx/ — NEVER under disposable .asterlab/cache/
		WALPath:   filepath.Join(vaultRoot, ".asterlab", "tx", "wal.jsonl"),
		ApproveFn: approve,
	}
}

func (g *HarnessGate) appendWAL(rec WALRecord) error {
	if err := os.MkdirAll(filepath.Dir(g.WALPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(g.WALPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	rec.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(rec)
	if _, err := f.Write(append(b, '\n')); err != nil {
		return err
	}
	return f.Sync()
}

func (g *HarnessGate) readWAL() ([]WALRecord, error) {
	f, err := os.Open(g.WALPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []WALRecord
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r WALRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

func (g *HarnessGate) isCommitted(idempotencyKey string) (WALRecord, bool, error) {
	recs, err := g.readWAL()
	if err != nil {
		return WALRecord{}, false, err
	}
	for _, r := range recs {
		if r.IdempotencyKey == idempotencyKey && r.State == WALCommitted {
			return r, true, nil
		}
	}
	return WALRecord{}, false, nil
}

// Recover reconciles any PENDING WAL intent against actual disk SHA-256.
func (g *HarnessGate) Recover() (reconciled int, err error) {
	recs, err := g.readWAL()
	if err != nil {
		return 0, err
	}
	latest := map[string]WALRecord{}
	var order []string
	for _, r := range recs {
		if _, seen := latest[r.TxID]; !seen {
			order = append(order, r.TxID)
		}
		latest[r.TxID] = r
	}
	for _, txID := range order {
		r := latest[txID]
		if r.State != WALPending {
			continue
		}
		b, err := os.ReadFile(r.DocPath)
		if err != nil {
			return reconciled, err
		}
		diskHash := SHA256Hex(b)
		if diskHash == r.NextHash {
			r.State = WALCommitted
			if err := g.appendWAL(r); err != nil {
				return reconciled, err
			}
			reconciled++
		} else if diskHash == r.PrevHash {
			r.State = WALAborted
			if err := g.appendWAL(r); err != nil {
				return reconciled, err
			}
			reconciled++
		}
	}
	return reconciled, nil
}

// ExecuteEdit runs the full Harness Gate:
// 1. WAL idempotency deduplication
// 2. LiveDocument dirty-buffer guard
// 3. ExpectedHash conflict guard
// 4. Surgical edit + AsterML validation
// 5. User approval callback
// 6. Two-phase Intent WAL (PENDING -> writeFileAtomic -> COMMITTED)
func (g *HarnessGate) ExecuteEdit(doc *LiveDocument, expectedHash, idempotencyKey string, ops []EditOp) (CommitResult, error) {
	if prev, ok, err := g.isCommitted(idempotencyKey); err != nil {
		return CommitResult{}, err
	} else if ok {
		return CommitResult{Deduplicated: true, NewHash: prev.NextHash, WritesCount: 0}, nil
	}

	if doc.Dirty {
		return CommitResult{}, fmt.Errorf("%w: save or sync live buffer before applying edit", ErrUnsavedDraft)
	}

	diskBytes, err := os.ReadFile(doc.Path)
	if err != nil {
		return CommitResult{}, err
	}
	curHash := SHA256Hex(diskBytes)
	if curHash != expectedHash {
		return CommitResult{}, fmt.Errorf("%w: disk=%s expected=%s", ErrConflict, curHash[:8], expectedHash[:8])
	}

	nextContent, err := ApplyHybridEdit(string(diskBytes), ops)
	if err != nil {
		return CommitResult{}, err
	}
	nextBytes := []byte(nextContent)
	nextHash := SHA256Hex(nextBytes)

	if g.ApproveFn != nil && !g.ApproveFn(nextContent) {
		return CommitResult{}, ErrDeclined
	}

	rec := WALRecord{
		TxID:           fmt.Sprintf("tx-%d", time.Now().UnixNano()),
		IdempotencyKey: idempotencyKey,
		DocPath:        doc.Path,
		PrevHash:       curHash,
		NextHash:       nextHash,
		State:          WALPending,
	}
	if err := g.appendWAL(rec); err != nil {
		return CommitResult{}, err
	}

	if err := writeFileAtomic(doc.Path, nextBytes); err != nil {
		return CommitResult{}, err
	}
	g.DiskWrites++

	if g.InjectCrashAfterWrite {
		return CommitResult{}, ErrSimulatedCrash
	}

	rec.State = WALCommitted
	if err := g.appendWAL(rec); err != nil {
		return CommitResult{}, err
	}

	doc.DiskHash = nextHash
	doc.Buffer = nextContent
	doc.LastCommittedHash = nextHash

	return CommitResult{Deduplicated: false, NewHash: nextHash, WritesCount: 1}, nil
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
