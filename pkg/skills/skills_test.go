package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var builtinNames = []string{
	"scientific-inquiry",
	"evidence-research",
	"design-reasoning",
	"protocol-refinement",
	"design-critique",
	"scientific-composition",
	"quantitative-reasoning",
	"run-assistance",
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
		if list[i-1].Name >= list[i].Name {
			t.Fatalf("List() not sorted by name: %q before %q", list[i-1].Name, list[i].Name)
		}
	}
	seen := map[string]bool{}
	for _, m := range list {
		seen[m.Name] = true
		if m.Version == "" || m.Description == "" || len(m.Triggers) == 0 {
			t.Errorf("%s: incomplete metadata %+v", m.Name, m)
		}
		if m.Overridden {
			t.Errorf("%s: builtin must not be marked Overridden", m.Name)
		}
		s, err := r.Get(m.Name)
		if err != nil {
			t.Fatalf("Get(%q): %v", m.Name, err)
		}
		if strings.TrimSpace(s.Body) == "" {
			t.Errorf("%s: empty body", m.Name)
		}
		if !strings.Contains(s.Raw, "name: "+m.Name) {
			t.Errorf("%s: raw missing frontmatter name", m.Name)
		}
	}
	for _, name := range builtinNames {
		if !seen[name] {
			t.Errorf("missing builtin skill %q", name)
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
	override := "---\n" +
		"name: design-critique\n" +
		"version: \"9.9.9\"\n" +
		"description: Local override for critique.\n" +
		"triggers:\n" +
		"  - local override trigger\n" +
		"---\n\n# Local Critique\n\nOVERRIDE BODY MARKER\n"
	if err := os.WriteFile(filepath.Join(dir, "design-critique.md"), []byte(override), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.List()) != len(builtinNames) {
		t.Fatalf("override shadowed builtin, got %d skills, want %d", len(r.List()), len(builtinNames))
	}
	s, err := r.Get("design-critique")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Overridden {
		t.Error("overridden skill not marked Overridden=true")
	}
	if s.Version != "9.9.9" || !strings.Contains(s.Body, "OVERRIDE BODY MARKER") {
		t.Errorf("override not applied: version=%q body=%q", s.Version, s.Body)
	}
	other, err := r.Get("run-assistance")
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
	if got := top("dilution volume"); got != "quantitative-reasoning" {
		t.Errorf("Match(dilution volume) top = %q, want quantitative-reasoning", got)
	}
	if got := top("controls critique"); got != "design-critique" {
		t.Errorf("Match(controls critique) top = %q, want design-critique", got)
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
	full, err := r.ReadURI("skill://design-critique")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(full, "name: design-critique") || !strings.Contains(full, "Design Critique") {
		t.Errorf("skill://design-critique unexpected content: %.120q", full)
	}
	if _, err := r.ReadURI("skill://no-such-skill"); err == nil {
		t.Error("ReadURI(unknown skill) succeeded, want error")
	}
	if _, err := r.Get("no-such-skill"); err == nil {
		t.Error("Get(unknown skill) succeeded, want error")
	}
	if _, err := r.ReadURI("http://design-critique"); err == nil {
		t.Error("ReadURI(non-skill scheme) succeeded, want error")
	}
}
