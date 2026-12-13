package tx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type DiskCheckPointStore struct{ root string }

func NewDiskCheckPointStore(vaultRoot string) *DiskCheckPointStore {
	return &DiskCheckPointStore{root: filepath.Join(vaultRoot, ".asterlab", "sessions")}
}

func (s *DiskCheckPointStore) checkpointPath(id string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\\`) || filepath.Base(id) != id {
		return "", fmt.Errorf("invalid checkpoint id %q", id)
	}
	return filepath.Join(s.root, id+".chk"), nil
}

func (s *DiskCheckPointStore) Get(ctx context.Context, checkPointID string) ([]byte, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	path, err := s.checkpointPath(checkPointID)
	if err != nil {
		return nil, false, err
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (s *DiskCheckPointStore) Set(ctx context.Context, checkPointID string, checkPoint []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := s.checkpointPath(checkPointID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.root, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(s.root, ".checkpoint-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(checkPoint); err != nil {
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
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *DiskCheckPointStore) Delete(ctx context.Context, checkPointID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := s.checkpointPath(checkPointID)
	if err != nil {
		return err
	}
	if err := os.Remove(path); os.IsNotExist(err) {
		return nil
	} else {
		return err
	}
}
