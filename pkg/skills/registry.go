// Package skills provides the Scientific Skills Registry: four
// embedded agentskills.io directory skills, optionally shadowed
// by workspace overrides in a directory such as .asterlab/skills.
package skills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed all:builtin
var builtinFS embed.FS

// SkillMeta is the catalog metadata of a skill.
type SkillMeta struct {
	Name        string
	Version     string
	Description string
	Triggers    []string
	References  []string // reference filenames, e.g. "microplate-layout-rules.md"
	Overridden  bool
}

// Skill is a skill's metadata plus its parsed body and raw file text.
type Skill struct {
	SkillMeta
	Body string
	Raw  string
	refs map[string]string // filename -> content (Level 3)
}

// Registry holds the loaded skills, keyed by name.
type Registry struct {
	skills map[string]*Skill
}

// NewRegistry loads embedded builtin skills from
// builtin/
// (name/SKILL.md plus references).
func NewRegistry(overrideDir string) (*Registry, error) {
	r := &Registry{skills: make(map[string]*Skill)}
	dirs, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		return nil, fmt.Errorf("skills: read embedded builtin: %w", err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		data, err := fs.ReadFile(builtinFS, "builtin/"+d.Name()+"/SKILL.md")
		if err != nil {
			return nil, fmt.Errorf("skills: read builtin %s: %w", d.Name(), err)
		}
		s, err := parseSkill(string(data), d.Name())
		if err != nil {
			return nil, fmt.Errorf("skills: builtin %s: %w", d.Name(), err)
		}
		s.refs = map[string]string{}
		refs, err := fs.ReadDir(builtinFS, "builtin/"+d.Name()+"/references")
		if err == nil {
			for _, rf := range refs {
				if rf.IsDir() || !strings.HasSuffix(rf.Name(), ".md") {
					continue
				}
				b, err := fs.ReadFile(builtinFS, "builtin/"+d.Name()+"/references/"+rf.Name())
				if err != nil {
					return nil, fmt.Errorf("skills: read builtin reference %s/%s: %w", d.Name(), rf.Name(), err)
				}
				s.refs[rf.Name()] = string(b)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("skills: read builtin references %s: %w", d.Name(), err)
		}
		s.finishRefs()
		r.skills[s.Name] = s
	}
	if overrideDir != "" {
		if err := r.loadOverrides(overrideDir); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (s *Skill) finishRefs() {
	s.References = make([]string, 0, len(s.refs))
	for name := range s.refs {
		s.References = append(s.References, name)
	}
	sort.Strings(s.References)
}

func (r *Registry) loadOverrides(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("skills: read override dir %s: %w", dir, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		skillPath := filepath.Join(dir, e.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		refs, rerr := readOverrideRefs(filepath.Join(dir, e.Name(), "references"))
		if rerr != nil {
			return rerr
		}
		if errors.Is(err, fs.ErrNotExist) {
			if old, ok := r.skills[e.Name()]; ok && len(refs) > 0 {
				old.refs = refs
				old.finishRefs()
				old.Overridden = true
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("skills: read override %s: %w", skillPath, err)
		}
		s, err := parseSkill(string(data), e.Name())
		if err != nil {
			return fmt.Errorf("skills: override %s: %w", skillPath, err)
		}
		s.refs = refs
		s.finishRefs()
		s.Overridden = true
		r.skills[s.Name] = s
	}
	return nil
}

func readOverrideRefs(dir string) (map[string]string, error) {
	out := map[string]string{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("skills: read override references %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("skills: read override reference %s: %w", e.Name(), err)
		}
		out[e.Name()] = string(b)
	}
	return out, nil
}

// List returns all skill metadata sorted by name.
func (r *Registry) List() []SkillMeta {
	out := make([]SkillMeta, 0, len(r.skills))
	for _, s := range r.skills {
		out = append(out, cloneMeta(s.SkillMeta))
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Name, out[j].Name) == -1 })
	return out
}

func cloneMeta(m SkillMeta) SkillMeta {
	m.Triggers = append([]string(nil), m.Triggers...)
	m.References = append([]string(nil), m.References...)
	return m
}

// Get returns the named skill.
func (r *Registry) Get(name string) (*Skill, error) {
	s, ok := r.skills[strings.TrimSpace(name)]
	if !ok {
		return nil, fmt.Errorf("skills: unknown skill %q", name)
	}
	cp := *s
	cp.SkillMeta = cloneMeta(s.SkillMeta)
	cp.refs = make(map[string]string, len(s.refs))
	for k, v := range s.refs {
		cp.refs[k] = v
	}
	return &cp, nil
}

// Match scores skills against query terms in name, description, or
// triggers, best-first (ties by name). Whole-query trigger hit scores highest.
func (r *Registry) Match(query string) []SkillMeta {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	terms := strings.Fields(q)
	type hit struct {
		meta  SkillMeta
		score int
	}
	var hits []hit
	for _, s := range r.skills {
		score := 0
		for _, tr := range s.Triggers {
			lt := strings.ToLower(tr)
			if strings.Contains(lt, q) {
				score += 10
			}
			for _, term := range terms {
				if strings.Contains(lt, term) {
					score += 3
				}
			}
		}
		for _, term := range terms {
			if strings.Contains(strings.ToLower(s.Name), term) {
				score += 2
			}
			if strings.Contains(strings.ToLower(s.Description), term) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{cloneMeta(s.SkillMeta), score})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score-hits[j].score > 0
		}
		return strings.Compare(hits[i].meta.Name, hits[j].meta.Name) == -1
	})
	out := make([]SkillMeta, len(hits))
	for i, h := range hits {
		out[i] = h.meta
	}
	return out
}

// ReadURI resolves skill://index (Level 1), skill://NAME (Level 2),
// and skill://NAME/references/FILE (Level 3).
func (r *Registry) ReadURI(uri string) (string, error) {
	const prefix = "skill://"
	if !strings.HasPrefix(uri, prefix) {
		return "", fmt.Errorf("skills: unsupported URI %q", uri)
	}
	rest := strings.TrimSpace(uri[len(prefix):])
	if strings.Contains(rest, "\\") || strings.Contains(rest, "..") {
		return "", fmt.Errorf("skills: invalid URI %q: path traversal not allowed", uri)
	}
	if rest == "index" {
		var b strings.Builder
		b.WriteString("# Scientific Skills Index\n\n")
		for _, m := range r.List() {
			b.WriteString("- " + m.Name + ": " + m.Description + "\n")
		}
		return b.String(), nil
	}
	parts := strings.Split(rest, "/")
	for _, p := range parts {
		if p == "" || p == "." {
			return "", fmt.Errorf("skills: invalid URI %q", uri)
		}
	}
	if len(parts) == 1 {
		s, err := r.Get(parts[0])
		if err != nil {
			return "", err
		}
		if len(s.References) == 0 {
			return s.Raw, nil
		}
		out := s.Raw
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		out += "\n## References\n\n"
		for _, ref := range s.References {
			out += "- skill://" + parts[0] + "/references/" + ref + "\n"
		}
		return out, nil
	}
	if len(parts) == 3 && parts[1] == "references" {
		if !strings.HasSuffix(parts[2], ".md") {
			return "", fmt.Errorf("skills: invalid reference URI %q", uri)
		}
		s, err := r.Get(parts[0])
		if err != nil {
			return "", err
		}
		content, ok := s.refs[parts[2]]
		if !ok {
			return "", fmt.Errorf("skills: unknown reference %q for skill %q", parts[2], parts[0])
		}
		return content, nil
	}
	return "", fmt.Errorf("skills: unsupported URI %q", uri)
}

func unquote(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

func parseSkill(raw, fallbackName string) (*Skill, error) {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	s := &Skill{Raw: raw}
	body := text
	if len(lines) != 0 && strings.TrimSpace(lines[0]) == "---" {
		end := -1
		for i := 1; i != len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				end = i
				break
			}
		}
		if end == -1 {
			return nil, errors.New("unterminated frontmatter")
		}
		inTriggers := false
		for _, line := range lines[1:end] {
			trimmed := strings.TrimSpace(line)
			if inTriggers && strings.HasPrefix(trimmed, "- ") {
				s.Triggers = append(s.Triggers, unquote(strings.TrimSpace(trimmed[2:])))
				continue
			}
			inTriggers = false
			key, value, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			switch key {
			case "name":
				s.Name = unquote(value)
			case "version":
				s.Version = unquote(value)
			case "description":
				s.Description = unquote(value)
			case "triggers":
				inTriggers = true
				v := strings.TrimSpace(value)
				v = strings.TrimPrefix(v, "[")
				v = strings.TrimSuffix(v, "]")
				if strings.TrimSpace(v) != "" {
					for _, part := range strings.Split(v, ",") {
						s.Triggers = append(s.Triggers, unquote(part))
					}
					inTriggers = false
				}
			}
		}
		body = strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	}
	if s.Name == "" {
		s.Name = fallbackName
	}
	if s.Name == "" {
		return nil, errors.New("missing skill name")
	}
	s.Body = body
	return s, nil
}
