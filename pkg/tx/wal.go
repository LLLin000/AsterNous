package tx

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var (
	ErrUnsavedDraft   = errors.New("UNSAVED_DRAFT")
	ErrConflict       = errors.New("CONFLICT")
	ErrDeclined       = errors.New("DECLINED")
	ErrModeLabShield  = errors.New("MODE_LAB_WRITE_SHIELD")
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
	CreatedIDs   map[string]string `json:"created_ids,omitempty"`
	AffectedIDs  []string          `json:"affected_ids,omitempty"`
	DiffSummary  []string          `json:"diff_summary,omitempty"`
}

// ApplyResult carries the next document text plus structured astercmd metadata.
type ApplyResult struct {
	NextSource  string
	CreatedIDs  map[string]string
	AffectedIDs []string
	DiffSummary []string
}

type HarnessGate struct {
	WALPath               string
	ModeLab               bool
	ApproveFn             func(diffPreview string) bool
	ApplyFn               func(src string, ops []EditOp, modeLab bool) (string, error)
	ApplyMetaFn           func(src string, ops []EditOp, modeLab bool) (ApplyResult, error)
	InjectCrashAfterWrite bool
	DiskWrites            int
	mu                    sync.Mutex
}

func NewHarnessGate(vaultRoot string, approveFn func(string) bool) *HarnessGate {
	return &HarnessGate{WALPath: filepath.Join(vaultRoot, ".asterlab", "tx", "wal.jsonl"), ApproveFn: approveFn}
}

func (g *HarnessGate) appendWAL(rec WALRecord) error {
	if err := os.MkdirAll(filepath.Dir(g.WALPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(g.WALPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	rec.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(b, '\n')); err != nil {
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
	var records []WALRecord
	s := bufio.NewScanner(f)
	for s.Scan() {
		var r WALRecord
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, s.Err()
}

func (g *HarnessGate) isCommitted(key string) (WALRecord, bool, error) {
	records, err := g.readWAL()
	if err != nil {
		return WALRecord{}, false, err
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].IdempotencyKey == key && records[i].State == WALCommitted {
			return records[i], true, nil
		}
	}
	return WALRecord{}, false, nil
}

func (g *HarnessGate) Recover() (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	records, err := g.readWAL()
	if err != nil {
		return 0, err
	}
	latest := make(map[string]WALRecord, len(records))
	for _, r := range records {
		latest[r.TxID] = r
	}
	reconciled := 0
	for _, r := range latest {
		if r.State != WALPending {
			continue
		}
		b, err := os.ReadFile(r.DocPath)
		if err != nil {
			return reconciled, err
		}
		switch SHA256Hex(b) {
		case r.NextHash:
			r.State = WALCommitted
		case r.PrevHash:
			r.State = WALAborted
		default:
			continue
		}
		if err := g.appendWAL(r); err != nil {
			return reconciled, err
		}
		reconciled++
	}
	return reconciled, nil
}

func (g *HarnessGate) ExecuteEdit(doc *LiveDocument, expectedHash, idempotencyKey string, ops []EditOp) (CommitResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ModeLab && g.ApplyFn == nil {
		return CommitResult{}, ErrModeLabShield
	}
	if prior, ok, err := g.isCommitted(idempotencyKey); err != nil {
		return CommitResult{}, err
	} else if ok {
		return CommitResult{Deduplicated: true, NewHash: prior.NextHash}, nil
	}
	if doc.Dirty {
		return CommitResult{}, fmt.Errorf("%w: save or sync live buffer before applying edit", ErrUnsavedDraft)
	}
	current, err := os.ReadFile(doc.Path)
	if err != nil {
		return CommitResult{}, err
	}
	currentHash := SHA256Hex(current)
	if NormalizeHash(currentHash) != NormalizeHash(expectedHash) {
		return CommitResult{}, fmt.Errorf("%w: disk=%s expected=%s", ErrConflict, currentHash[:8], prefixHash(expectedHash))
	}
	var applyRes ApplyResult
	if g.ApplyMetaFn != nil {
		applyRes, err = g.ApplyMetaFn(string(current), ops, g.ModeLab)
	} else if g.ApplyFn != nil {
		var next string
		next, err = g.ApplyFn(string(current), ops, g.ModeLab)
		applyRes.NextSource = next
	} else {
		var next string
		next, err = ApplyHybridEdit(string(current), ops)
		applyRes.NextSource = next
	}
	if err != nil {
		return CommitResult{}, err
	}
	next := applyRes.NextSource
	preview := UnifiedDiff(string(current), next, doc.Path)
	if g.ApproveFn != nil && !g.ApproveFn(preview) {
		return CommitResult{}, ErrDeclined
	}
	nextBytes := []byte(next)
	rec := WALRecord{TxID: newTxID(), IdempotencyKey: idempotencyKey, DocPath: doc.Path, PrevHash: currentHash, NextHash: SHA256Hex(nextBytes), State: WALPending}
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
	doc.DiskHash, doc.Buffer, doc.LastCommittedHash = rec.NextHash, next, rec.NextHash
	return CommitResult{
		NewHash:     rec.NextHash,
		WritesCount: 1,
		CreatedIDs:  applyRes.CreatedIDs,
		AffectedIDs: applyRes.AffectedIDs,
		DiffSummary: applyRes.DiffSummary,
	}, nil
}

func prefixHash(hash string) string {
	if len(hash) > 8 {
		return hash[:8]
	}
	return hash
}

func newTxID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("tx-%d", time.Now().UnixNano())
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tx-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
