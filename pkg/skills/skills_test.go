package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var builtinNames = []string{
	"evidence-verification",
	"experimental-design",
	"scientific-critique",
	"scientific-principles",
}

func TestBuiltinSkillsLoad(t *testing.T) {
	r, err := NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	list := r.List()
	if len(list) != len(builtinNames) {
		t.Fatalf("List() = %d skills, want %d: %+v", len(list), len(builtinNames), list)
	}
	for i := 1; i != len(list); i++ {
		if strings.Compare(list[i-1].Name, list[i].Name) != -1 {
			t.Fatalf("List() not sorted: %q before %q", list[i-1].Name, list[i].Name)
		}
	}
	wantRefs := map[string][]string{
		"evidence-verification": {},
		"experimental-design":   {"control-design-checklist.md", "microplate-layout-rules.md"},
		"scientific-critique":   {},
		"scientific-principles": {},
	}
	for _, m := range list {
		if m.Version == "" || m.Description == "" || len(m.Triggers) == 0 {
			t.Errorf("%s: incomplete metadata %+v", m.Name, m)
		}
		if m.Overridden {
			t.Errorf("%s: builtin marked Overridden", m.Name)
		}
		if len(m.References) != len(wantRefs[m.Name]) {
			t.Errorf("%s: References = %v, want %v", m.Name, m.References, wantRefs[m.Name])
		}
		for i, ref := range wantRefs[m.Name] {
			if i >= len(m.References) || m.References[i] != ref {
				t.Errorf("%s: References[%d] mismatch: %v", m.Name, i, m.References)
			}
		}
		s, err := r.Get(m.Name)
		if err != nil {
			t.Fatalf("Get(%q): %v", m.Name, err)
		}
		if strings.TrimSpace(s.Body) == "" {
			t.Errorf("%s: empty body", m.Name)
		}
		n := strings.Count(strings.ReplaceAll(s.Raw, "\r\n", "\n"), "\n") + 1
		if !(n-39 > 0) || n-70 > 0 {
			t.Errorf("%s: SKILL.md lines = %d, want 40-70", m.Name, n)
		}
	}
}

func TestMissingOverrideDirIsIgnored(t *testing.T) {
	r, err := NewRegistry(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.List()) != len(builtinNames) {
		t.Fatalf("got %d skills, want %d", len(r.List()), len(builtinNames))
	}
}

func TestWorkspaceOverride(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "scientific-critique")
	refDir := filepath.Join(skillDir, "references")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	override := "---\nname: scientific-critique\nversion: \"9.9.9\"\ndescription: Local override for critique.\ntriggers:\n  - local override trigger\n---\n\n# Local Critique\n\nOVERRIDE BODY MARKER\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "extra.md"), []byte("EXTRA REF MARKER\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.List()) != len(builtinNames) {
		t.Fatalf("override shadowed builtin, got %d skills, want %d", len(r.List()), len(builtinNames))
	}
	s, err := r.Get("scientific-critique")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Overridden {
		t.Error("overridden skill not marked Overridden=true")
	}
	if s.Version != "9.9.9" || !strings.Contains(s.Body, "OVERRIDE BODY MARKER") {
		t.Errorf("override not applied: version=%q body=%q", s.Version, s.Body)
	}
	if len(s.References) != 1 || s.References[0] != "extra.md" {
		t.Errorf("override References = %v, want [extra.md]", s.References)
	}
	ref, err := r.ReadURI("skill://scientific-critique/references/extra.md")
	if err != nil {
		t.Fatalf("override Level3: %v", err)
	}
	if !strings.Contains(ref, "EXTRA REF MARKER") {
		t.Errorf("override Level3 content = %q", ref)
	}
	other, err := r.Get("scientific-principles")
	if err != nil {
		t.Fatal(err)
	}
	if other.Overridden {
		t.Error("non-overridden builtin marked Overridden=true")
	}
}

func TestMatch(t *testing.T) {
	r, err := NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	top := func(query string) string {
		hits := r.Match(query)
		if len(hits) == 0 {
			t.Fatalf("Match(%q) returned no hits", query)
		}
		return hits[0].Name
	}
	if got := top("dilution volume units"); got != "scientific-principles" {
		t.Errorf("Match(dilution) top = %q, want scientific-principles", got)
	}
	if got := top("controls critique fatal"); got != "scientific-critique" {
		t.Errorf("Match(controls critique) top = %q, want scientific-critique", got)
	}
	if got := top("microplate layout randomization"); got != "experimental-design" {
		t.Errorf("Match(microplate) top = %q, want experimental-design", got)
	}
	if got := top("retracted preprint species"); got != "evidence-verification" {
		t.Errorf("Match(retracted) top = %q, want evidence-verification", got)
	}
	if hits := r.Match(""); len(hits) != 0 {
		t.Errorf("Match(empty) = %d hits, want 0", len(hits))
	}
}

func TestReadURI(t *testing.T) {
	r, err := NewRegistry("")
	if err != nil {
		t.Fatal(err)
	}
	index, err := r.ReadURI("skill://index")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range builtinNames {
		if !strings.Contains(index, name) {
			t.Errorf("skill://index missing %q", name)
		}
	}
	if strings.Contains(index, "RejectedOption") || strings.Contains(index, "triggers:") {
		t.Errorf("Level1 index must be meta-only, got %q", index)
	}
	if n := strings.Count(strings.TrimSpace(index), "\n") + 1; n > 6 {
		t.Errorf("Level1 index lines = %d, want at most 6: %q", n, index)
	}
	full, err := r.ReadURI("skill://experimental-design")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(full, "name: experimental-design") || !strings.Contains(full, "Reconstruction Gate") {
		t.Errorf("Level2 unexpected: %.120q", full)
	}
	for _, link := range []string{
		"skill://experimental-design/references/microplate-layout-rules.md",
		"skill://experimental-design/references/control-design-checklist.md",
	} {
		if !strings.Contains(full, link) {
			t.Errorf("Level2 missing reference link %q", link)
		}
	}
	plate, err := r.ReadURI("skill://experimental-design/references/microplate-layout-rules.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plate, "PBS") || !strings.Contains(plate, "24 h") {
		t.Errorf("Level3 microplate unexpected: %.120q", plate)
	}
	ctrl, err := r.ReadURI("skill://experimental-design/references/control-design-checklist.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Blank", "Vehicle", "Negative", "Positive", "Time-matched"} {
		if !strings.Contains(ctrl, want) {
			t.Errorf("Level3 controls missing %q", want)
		}
	}
	plain, err := r.ReadURI("skill://scientific-principles")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain, "RejectedOption") {
		t.Errorf("Level2 principles missing RejectedOption: %.120q", plain)
	}
	bad := []string{
		"skill://no-such-skill",
		"skill://scientific-principles/references/nope.md",
		"skill://experimental-design/references/../SKILL.md",
		"skill://experimental-design/references/../../secret.md",
		"skill://../experimental-design",
		"skill://experimental-design/references\\..\\secret.md",
		"skill://experimental-design/unknown/file.md",
		"skill://experimental-design/references",
		"http://experimental-design",
	}
	for _, uri := range bad {
		if _, err := r.ReadURI(uri); err == nil {
			t.Errorf("ReadURI(%q) succeeded, want error", uri)
		}
	}
	if _, err := r.Get("no-such-skill"); err == nil {
		t.Error("Get(unknown) succeeded, want error")
	}
}
