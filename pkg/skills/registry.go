// Package skills provides the Composable Scientific Skills Registry:
// eight embedded Markdown skills, optionally shadowed by workspace
// overrides in a directory such as .asterlab/skills.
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

//go:embed builtin/*.md
var builtinFS embed.FS

// SkillMeta is the catalog metadata of a skill.
type SkillMeta struct {
	Name        string
	Version     string
	Description string
	Triggers    []string
	Overridden  bool
}

// Skill is a skill's metadata plus its parsed body and raw file text.
type Skill struct {
	SkillMeta
	Body string
	Raw  string
}

// Registry holds the loaded skills, keyed by name.
type Registry struct {
	skills map[string]*Skill
}

// NewRegistry loads the embedded builtin skills and, when overrideDir
// exists, *.md overrides from it (same frontmatter name shadows the
// builtin and is marked Overridden).
func NewRegistry(overrideDir string) (*Registry, error) {
	r := &Registry{skills: make(map[string]*Skill)}
	entries, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		return nil, fmt.Errorf("skills: read embedded builtin: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		data, err := fs.ReadFile(builtinFS, "builtin/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("skills: read builtin %s: %w", e.Name(), err)
		}
		s, err := parseSkill(string(data), strings.TrimSuffix(e.Name(), ".md"))
		if err != nil {
			return nil, fmt.Errorf("skills: builtin %s: %w", e.Name(), err)
		}
		r.skills[s.Name] = s
	}
	if overrideDir != "" {
		if _, err := os.Stat(overrideDir); err == nil {
			err := filepath.WalkDir(overrideDir, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return fmt.Errorf("skills: read override %s: %w", path, err)
				}
				s, err := parseSkill(string(data), strings.TrimSuffix(d.Name(), ".md"))
				if err != nil {
					return fmt.Errorf("skills: override %s: %w", path, err)
				}
				s.Overridden = true
				r.skills[s.Name] = s
				return nil
			})
			if err != nil {
				return nil, err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("skills: stat override dir %s: %w", overrideDir, err)
		}
	}
	return r, nil
}

// List returns all skill metadata sorted by name.
func (r *Registry) List() []SkillMeta {
	out := make([]SkillMeta, 0, len(r.skills))
	for _, s := range r.skills {
		out = append(out, s.SkillMeta)
	}
	sort.Slice(out, func(i, j int) bool { return strings.Compare(out[i].Name, out[j].Name) == -1 })
	return out
}

// Get returns the named skill.
func (r *Registry) Get(name string) (*Skill, error) {
	s, ok := r.skills[strings.TrimSpace(name)]
	if !ok {
		return nil, fmt.Errorf("skills: unknown skill %q", name)
	}
	cp := *s
	return &cp, nil
}

// Match scores skills against query terms appearing in the name,
// description, or triggers, and returns hits best-first (ties by name).
// A trigger containing the whole query scores highest.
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
			hits = append(hits, hit{s.SkillMeta, score})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return strings.Compare(hits[i].meta.Name, hits[j].meta.Name) == -1
	})
	out := make([]SkillMeta, len(hits))
	for i, h := range hits {
		out[i] = h.meta
	}
	return out
}

// ReadURI resolves skill://index (compact catalog) and skill://NAME (full markdown).
func (r *Registry) ReadURI(uri string) (string, error) {
	const prefix = "skill://"
	if !strings.HasPrefix(uri, prefix) {
		return "", fmt.Errorf("skills: unsupported URI %q: want skill://index or skill://NAME", uri)
	}
	name := strings.TrimSpace(uri[len(prefix):])
	if name == "index" {
		var b strings.Builder
		b.WriteString("# Scientific Skills Index\n\n")
		for _, m := range r.List() {
			fmt.Fprintf(&b, "- %s (v%s): %s [triggers: %s]\n", m.Name, m.Version, m.Description, strings.Join(m.Triggers, ", "))
		}
		return b.String(), nil
	}
	s, err := r.Get(name)
	if err != nil {
		return "", err
	}
	return s.Raw, nil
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

// parseSkill parses YAML-style frontmatter between --- fences. Body is
// everything after the closing fence. Triggers accept an inline
// bracketed list or "- item" lines following the triggers key.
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
