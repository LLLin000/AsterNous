package tx

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
)

func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type LiveDocument struct {
	Path              string
	DiskHash          string
	Buffer            string
	Dirty             bool
	LastCommittedHash string
}

func OpenLiveDocument(path string) (*LiveDocument, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return &LiveDocument{Path: path, DiskHash: SHA256Hex(b), Buffer: string(b)}, nil
}

func (d *LiveDocument) EditUnsaved(newBuf string) {
	d.Buffer = newBuf
	d.Dirty = true
}

type ContextNotice struct {
	UnsavedDraft bool
	UserUndidAI  bool
	Message      string
}

func (d *LiveDocument) RefreshContext() (ContextNotice, error) {
	if d.Dirty {
		return ContextNotice{UnsavedDraft: true, Message: "LiveDocument has unsaved in-memory draft; disk hash is stale"}, nil
	}
	b, err := os.ReadFile(d.Path)
	if err != nil {
		return ContextNotice{}, err
	}
	cur := SHA256Hex(b)
	d.DiskHash, d.Buffer = cur, string(b)
	if d.LastCommittedHash != "" && cur != d.LastCommittedHash {
		return ContextNotice{UserUndidAI: true, Message: fmt.Sprintf("user reverted or modified document after AI commit (%s -> %s)", d.LastCommittedHash[:8], cur[:8])}, nil
	}
	return ContextNotice{}, nil
}
