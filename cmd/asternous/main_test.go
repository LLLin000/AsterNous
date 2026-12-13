package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLI_InspectCalcSkillsBench(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("# Assay\n\n```calculator\nid: calc-1\nreplicates: 3\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := runCLI([]string{"inspect", docPath, "assess"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !strings.Contains(buf.String(), `"ready":true`) {
		t.Fatalf("unexpected inspect output:\n%s", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"calc", "--unit", "uL", "4.5 mL - 22.5 uL"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("calc: %v", err)
	}
	if strings.TrimSpace(buf.String()) != "4477.5 uL" {
		t.Fatalf("calc got %q, want 4477.5 uL", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"skills", "list"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("skills list: %v", err)
	}
	if !strings.Contains(buf.String(), "scientific-principles") || !strings.Contains(buf.String(), "experimental-design") {
		t.Fatalf("unexpected skills output:\n%s", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"bench"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("bench: %v", err)
	}
	if !strings.Contains(buf.String(), "scientific_harness") {
		t.Fatalf("unexpected bench output:\n%s", buf.String())
	}
}
