package source

import (
	"context"
	"strings"
	"testing"
)

func TestNilRouter_ReadAndResolveVaultPath_NoPanic(t *testing.T) {
	var r *Router

	rec, err := r.Read(context.Background(), "vault://protocol.asterml")
	if err == nil {
		t.Fatalf("expected error from (*Router)(nil).Read, got rec=%+v", rec)
	}
	if !strings.Contains(err.Error(), "UNAVAILABLE") {
		t.Fatalf("expected [UNAVAILABLE] coded error from (*Router)(nil).Read, got: %v", err)
	}

	abs, err := r.resolveVaultPath("protocol.asterml")
	if err == nil {
		t.Fatalf("expected error from (*Router)(nil).resolveVaultPath, got abs=%q", abs)
	}
	if !strings.Contains(err.Error(), "not initialized") {
		t.Fatalf("expected clear initialization error from (*Router)(nil).resolveVaultPath, got: %v", err)
	}
}
