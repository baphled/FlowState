package swarm

import (
	"fmt"
	"regexp"

	"gopkg.in/yaml.v3"
)

// MaxRequiredSkills is the most names one packet's requires_skills may hold, as a profile's (ADR-013 D10).
const MaxRequiredSkills = 16

// maxSkillNameChars is the longest skill name (the loader's rule, internal/skill).
const maxSkillNameChars = 64

// skillNameRE is the loader's rule for a skill name, repeated here as internal/agent repeats it: the swarm
// package imports neither. A `*` can never match it, so a pattern is refused as any other bad name.
var skillNameRE = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// validateRequiredSkills checks a packet's requires_skills: at most MaxRequiredSkills exact skill names, none twice.
// Whether the packet's role offers them is checked where the profiles are known (app.ExecuteSwarm).
func validateRequiredSkills(p Packet) error {
	if len(p.RequiresSkills) > MaxRequiredSkills {
		return fmt.Errorf("packet %s: requires_skills lists more than %d entries", p.ID, MaxRequiredSkills)
	}
	seen := make(map[string]bool, len(p.RequiresSkills))
	for _, name := range p.RequiresSkills {
		if len(name) > maxSkillNameChars || !skillNameRE.MatchString(name) {
			return fmt.Errorf("packet %s: a requires_skills entry must be an exact skill name: %+q", p.ID, name)
		}
		if seen[name] {
			return fmt.Errorf("packet %s: requires_skills lists %q twice", p.ID, name)
		}
		seen[name] = true
	}
	return nil
}

// UnmarshalYAML reads a packet, holding each requires_skills entry to a YAML string as a profile's are: a null
// (`~`), number or boolean entry is refused, never dropped or coerced to a name.
func (d *packetDoc) UnmarshalYAML(n *yaml.Node) error {
	var raw struct {
		ID             string      `yaml:"id"`
		Scope          string      `yaml:"scope"`
		Task           string      `yaml:"task"`
		SourceSHA256   string      `yaml:"source_sha256"`
		ParentID       string      `yaml:"parent_id"`
		Prerequisites  []string    `yaml:"prerequisites"`
		Role           string      `yaml:"role"`
		RequiresSkills []yaml.Node `yaml:"requires_skills"`
	}
	if err := n.Decode(&raw); err != nil {
		return err
	}
	*d = packetDoc{ID: raw.ID, Scope: raw.Scope, Task: raw.Task, SourceSHA256: raw.SourceSHA256, ParentID: raw.ParentID,
		Prerequisites: raw.Prerequisites, Role: raw.Role}
	for _, e := range raw.RequiresSkills {
		if e.Kind == yaml.AliasNode && e.Alias != nil {
			e = *e.Alias
		}
		if e.Kind != yaml.ScalarNode || e.Tag != "!!str" {
			return fmt.Errorf("packet %s: a requires_skills entry must be a string skill name", raw.ID)
		}
		d.RequiresSkills = append(d.RequiresSkills, e.Value)
	}
	return nil
}
