package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/baphled/flowstate/internal/agent"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/swarm"
	"github.com/baphled/flowstate/internal/tool"
)

// checkPacketSkills holds each packet's requires_skills to its role's profile (ADR-013 D10, D12), before any session
// exists: the role must list skill.load and offer every required name, else config_invalid naming packet and skill.
func checkPacketSkills(m swarm.Manifest, profiles []agent.Profile) error {
	for _, p := range m.Packets {
		if len(p.RequiresSkills) == 0 {
			continue
		}
		i := slices.IndexFunc(profiles, func(r agent.Profile) bool { return r.Name == p.Role })
		if i < 0 {
			continue // CheckExecutable refuses a role that is not loaded
		}
		role := profiles[i]
		if !slices.Contains(role.Tools, agent.SkillLoadTool) {
			return fmt.Errorf("%w: packet %s requires skills, but its role %q does not list %s in its tools",
				ErrConfigInvalid, p.ID, role.Name, agent.SkillLoadTool)
		}
		for _, name := range p.RequiresSkills {
			if !offersSkill(role.Skills, name) {
				return fmt.Errorf("%w: packet %s requires skill %q, which its role %q does not offer in its skills",
					ErrConfigInvalid, p.ID, name, role.Name)
			}
		}
	}
	return nil
}

// offersSkill reports whether a profile's `skills` list offers an exact name: an equal entry, or a `*`-suffixed
// prefix of it (a lone star offers every skill), as the profile loader reads the list.
func offersSkill(entries []string, name string) bool {
	return slices.ContainsFunc(entries, func(e string) bool {
		prefix, star := strings.CutSuffix(e, "*")
		return e == name || star && strings.HasPrefix(name, prefix)
	})
}

// packetNamed is the manifest's packet of that id; the zero packet when there is none.
func packetNamed(m swarm.Manifest, id string) swarm.Packet {
	i := slices.IndexFunc(m.Packets, func(p swarm.Packet) bool { return p.ID == id })
	if i < 0 || id == "" {
		return swarm.Packet{}
	}
	return m.Packets[i]
}

// packetRequires is the binding rule of the swarm's delegate path: the requires_skills of the packet a brief is
// attributed to under the profile (attributedPacket: marker, role and verbatim task); nothing for a brief without
// the marker, so a child that is not a packet child is not bound.
func packetRequires(m swarm.Manifest) func(profile, task string) []string {
	return func(profile, task string) []string {
		return packetNamed(m, attributedPacket(task, profile, m)).RequiresSkills
	}
}

// bindPacket adds the requirement of the packet the task is attributed to to the child's profile, after the
// profile's own and without repeats, so the 5a gate, the listing and the reminder treat it as a profile's.
func (req *DelegateRequest) bindPacket(task string) {
	if req.PacketRequires == nil {
		return
	}
	extra := req.PacketRequires(req.Profile.Name, task)
	if len(extra) == 0 {
		return
	}
	req.Profile.RequiresSkills = mergeRequires(req.Profile.RequiresSkills, extra)
}

// mergeRequires is base followed by the names of extra it lacks, as a new list.
func mergeRequires(base, extra []string) []string {
	merged := slices.Clone(base)
	for _, name := range extra {
		if !slices.Contains(merged, name) {
			merged = append(merged, name)
		}
	}
	return merged
}

// firstTurnTask is the task of a session's first turn.start: the brief a delegated child started with, which a
// resume re-derives its packet binding from (ADR-013 D12); "" when the log has none.
func firstTurnTask(ctx context.Context, st *store.Store, id string) (string, error) {
	events, err := st.Replay(ctx, id)
	if err != nil {
		return "", fmt.Errorf("app: delegate: replay child: %w", err)
	}
	for _, e := range events {
		if e.Type == session.TypeTurnStart {
			return payloadFieldText(e.PayloadJSON, "task"), nil
		}
	}
	return "", nil
}

// packetSkillGap is admission's check of a packet child's own log (ADR-013 D12): each required skill must have a
// skill.loaded (SKILL.md) before the child's first tool call that is not skill.load and was not refused with
// skill_required, and before the log ends. It returns `skill_not_loaded_first: <name>` for a tool that ran first,
// `skill_not_loaded: <name>` for a skill never loaded, and "" when the log satisfies it or nothing is required.
func packetSkillGap(events []store.RecordedEvent, required []string) string {
	if len(required) == 0 {
		return ""
	}
	loaded := map[string]bool{}
	unmet := func() string {
		for _, name := range required {
			if !loaded[name] {
				return name
			}
		}
		return ""
	}
	var callTool, callUnmet string
	for _, e := range events {
		switch e.Type {
		case TypeSkillLoaded:
			var p struct {
				Name string `json:"name"`
				File string `json:"file"`
			}
			if e.Actor == session.ActorEngine && json.Unmarshal([]byte(e.PayloadJSON), &p) == nil && tool.IsSkillDoc(p.File) {
				loaded[p.Name] = true
			}
		case tool.TypeToolCall:
			callTool, callUnmet = payloadFieldText(e.PayloadJSON, "tool"), unmet()
		case tool.TypeToolResult:
			if callTool != agent.SkillLoadTool && callUnmet != "" && !refusedRequired(e.PayloadJSON) {
				return "skill_not_loaded_first: " + callUnmet
			}
			callTool, callUnmet = "", ""
		}
	}
	if name := unmet(); name != "" {
		return "skill_not_loaded: " + name
	}
	return ""
}

// refusedRequired reports whether a tool.result payload is the skill_required refusal of the gate.
func refusedRequired(payloadJSON string) bool {
	var p struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal([]byte(payloadJSON), &p) == nil && p.Error.Code == tool.SkillRequiredCode
}
