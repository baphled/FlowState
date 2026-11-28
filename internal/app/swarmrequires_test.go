package app

import (
	"context"
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/agent"
	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/skill"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/swarm"
	"github.com/baphled/flowstate/internal/tool"
)

// packetFixture is a manifest with one packet p1 for role writer that requires the given skills.
func packetManifest(required ...string) swarm.Manifest {
	return swarm.Manifest{Name: "demo", Scope: "demo", Coordinator: "coord", Packets: []swarm.Packet{
		{ID: "p1", Scope: "demo.a", Task: "write it", Role: "writer", RequiresSkills: required,
			SourceSHA256: swarm.SHA256HexForTest([]byte("write it"))}},
		Gates: []swarm.Gate{{Name: "go", Description: "builds", Command: "true"}}}
}

// gapEvent is one recorded event of a synthetic child log.
func gapEvent(typ, actor, payload string) store.RecordedEvent {
	return store.RecordedEvent{Type: typ, Actor: actor, PayloadJSON: payload}
}

var (
	callOf = func(name string) store.RecordedEvent {
		return gapEvent(tool.TypeToolCall, "model", `{"tool":"`+name+`"}`)
	}
	okResult  = gapEvent(tool.TypeToolResult, "tool", `{"tool":"fs.read","ok":true}`)
	refusal   = gapEvent(tool.TypeToolResult, "tool", `{"tool":"fs.read","ok":false,"error":{"code":"skill_required"}}`)
	loadedDoc = func(name, file string) store.RecordedEvent {
		return gapEvent(TypeSkillLoaded, session.ActorEngine, `{"name":"`+name+`","file":"`+file+`"}`)
	}
	skillLoad  = callOf("skill.load")
	loadResult = gapEvent(tool.TypeToolResult, "tool", `{"tool":"skill.load","ok":true}`)
)

var _ = DescribeTable("packetSkillGap, admission's reading of a packet child's own log (ADR-013 D12)",
	func(events []store.RecordedEvent, required []string, gap string) {
		Expect(packetSkillGap(events, required)).To(Equal(gap))
	},
	Entry("a tool that ran before the load", []store.RecordedEvent{callOf("fs.read"), okResult, skillLoad, loadResult, loadedDoc("tdd", "")},
		[]string{"tdd"}, "skill_not_loaded_first: tdd"),
	Entry("a refused call, then the load, then the work", []store.RecordedEvent{callOf("fs.read"), refusal, skillLoad, loadResult,
		loadedDoc("tdd", ""), callOf("fs.read"), okResult}, []string{"tdd"}, ""),
	Entry("the load first, naming SKILL.md in any case", []store.RecordedEvent{skillLoad, loadResult, loadedDoc("tdd", "skill.md"),
		callOf("fs.read"), okResult}, []string{"tdd"}, ""),
	Entry("a supporting file is not the skill", []store.RecordedEvent{skillLoad, loadResult, loadedDoc("tdd", "notes.md"),
		callOf("fs.read"), okResult}, []string{"tdd"}, "skill_not_loaded_first: tdd"),
	Entry("the second skill loaded after the work started", []store.RecordedEvent{skillLoad, loadResult, loadedDoc("a", ""),
		callOf("fs.read"), okResult, skillLoad, loadResult, loadedDoc("b", "")}, []string{"a", "b"}, "skill_not_loaded_first: b"),
	Entry("a skill never loaded and no tool run", []store.RecordedEvent{gapEvent(session.TypeTurnStart, "user", `{}`)},
		[]string{"tdd"}, "skill_not_loaded: tdd"),
	Entry("a skill.loaded that is not the engine's", []store.RecordedEvent{gapEvent(TypeSkillLoaded, "model", `{"name":"tdd"}`)},
		[]string{"tdd"}, "skill_not_loaded: tdd"),
	Entry("nothing required", []store.RecordedEvent{callOf("fs.read"), okResult}, nil, ""))

var _ = Describe("a swarm packet's requires_skills", func() {
	var (
		ctx context.Context
		f   *swarmExecFixture
	)
	BeforeEach(func() {
		ctx = context.Background()
		f = newSwarmExecFixture()
		f.cfg.Manifest = packetManifest("tdd")
		f.cfg.Profiles[1].Tools, f.cfg.Profiles[1].Skills = []string{"fs.read", tool.SkillLoadName}, []string{"tdd"}
	})

	DescribeTable("is refused as config_invalid, naming the packet and the skill, when its role",
		func(mutate func(*agent.Profile), message string) {
			mutate(&f.cfg.Profiles[1])
			_, err := ExecuteSwarm(ctx, f.st, f.cfg)
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("does not offer the skill", func(p *agent.Profile) { p.Skills = []string{"other"} }, `packet p1 requires skill "tdd"`),
		Entry("offers nothing", func(p *agent.Profile) { p.Skills = nil }, `packet p1 requires skill "tdd"`),
		Entry("lacks skill.load", func(p *agent.Profile) { p.Tools = []string{"fs.read"} }, "packet p1 requires skills"))

	It("is refused as ErrConfigInvalid", func() {
		f.cfg.Profiles[1].Skills = nil
		_, err := ExecuteSwarm(ctx, f.st, f.cfg)
		Expect(err).To(MatchError(ErrConfigInvalid))
	})

	It("is refused before any session is written", func() {
		f.cfg.Profiles[1].Skills = nil
		_, _ = ExecuteSwarm(ctx, f.st, f.cfg)
		Expect(f.sessionCount()).To(BeZero())
	})

	DescribeTable("is accepted when the role's skills offer it through",
		func(entries []string) {
			f.cfg.Profiles[1].Skills = entries
			Expect(checkPacketSkills(f.cfg.Manifest, f.cfg.Profiles)).To(Succeed())
		},
		Entry("an exact entry", []string{"tdd"}),
		Entry("a prefix", []string{"td*"}),
		Entry("a lone star", []string{"*"}))

	It("is refused when only a longer prefix is offered", func() {
		f.cfg.Profiles[1].Skills = []string{"tddx*"}
		Expect(checkPacketSkills(f.cfg.Manifest, f.cfg.Profiles)).To(MatchError(ErrConfigInvalid))
	})
})

var _ = DescribeTable("the binding of a packet's requirement to its child (ADR-013 D12)",
	func(profile []string, task string, role string, want []string) {
		req := DelegateRequest{Profile: agent.Profile{Name: role, RequiresSkills: profile},
			PacketRequires: packetRequires(packetManifest("tdd", "review"))}
		req.bindPacket(task)
		Expect(req.Profile.RequiresSkills).To(Equal(want))
	},
	Entry("the marker, role and task: the packet's, added to none", nil, "[packet p1] write it", "writer", []string{"tdd", "review"}),
	Entry("the profile's first, then the packet's, once each", []string{"review", "lint"}, "[packet p1] write it", "writer",
		[]string{"review", "lint", "tdd"}),
	Entry("no marker: not a packet child", []string{"lint"}, "write it", "writer", []string{"lint"}),
	Entry("a marker for another role", []string{"lint"}, "[packet p1] write it", "reviewer", []string{"lint"}),
	Entry("a marker without the packet's task", []string{"lint"}, "[packet p1] something else", "writer", []string{"lint"}),
	Entry("a marker naming no packet", nil, "[packet zz] write it", "writer", []string(nil)))

var _ = Describe("a packet's requires_skills held to the run's loaded skills (ADR-013 D10)", func() {
	var f *swarmExecFixture
	BeforeEach(func() {
		f = newSwarmExecFixture()
		setUserConfigDir(GinkgoT(), GinkgoT().TempDir())
		f.cfg.SkillsScope = SkillsScopeUser
		f.cfg.Profiles[0].Tools = []string{"delegate"}
		f.cfg.Profiles[1].Tools, f.cfg.Profiles[1].Skills = []string{"fs.read", tool.SkillLoadName}, []string{"*"}
	})

	It("refuses a name that no loaded skill has, though the role offers it through a star, as config_invalid", func() {
		putSkill(must(UserSkillsPath()), "tdd", "body")
		f.cfg.Manifest = packetManifest("ghost")
		_, err := ExecuteSwarm(context.Background(), f.st, f.cfg)
		Expect(err).To(MatchError(ErrConfigInvalid))
	})

	It("names the missing skill when it refuses it", func() {
		putSkill(must(UserSkillsPath()), "tdd", "body")
		f.cfg.Manifest = packetManifest("ghost")
		_, err := ExecuteSwarm(context.Background(), f.st, f.cfg)
		Expect(err).To(MatchError(ContainSubstring(`requires skill "ghost"`)))
	})

	It("writes no session when it refuses that name", func() {
		putSkill(must(UserSkillsPath()), "tdd", "body")
		f.cfg.Manifest = packetManifest("ghost")
		_, _ = ExecuteSwarm(context.Background(), f.st, f.cfg)
		Expect(f.sessionCount()).To(BeZero())
	})

	Describe("whose names together are over 64 KiB of SKILL.md", func() {
		BeforeEach(func() {
			for _, name := range []string{"big-a", "big-b", "big-c"} {
				putSkill(must(UserSkillsPath()), name, strings.Repeat("x", 30<<10))
			}
		})

		It("is refused as config_invalid", func() {
			f.cfg.Manifest = packetManifest("big-a", "big-b", "big-c")
			_, err := ExecuteSwarm(context.Background(), f.st, f.cfg)
			Expect(err).To(MatchError(ErrConfigInvalid))
		})

		It("is refused with no session written", func() {
			f.cfg.Manifest = packetManifest("big-a", "big-b", "big-c")
			_, _ = ExecuteSwarm(context.Background(), f.st, f.cfg)
			Expect(f.sessionCount()).To(BeZero())
		})

		It("counts the role's own requirement toward the bound", func() {
			f.cfg.Profiles[1].RequiresSkills = []string{"big-a", "big-b"}
			f.cfg.Manifest = packetManifest("big-c")
			_, err := ExecuteSwarm(context.Background(), f.st, f.cfg)
			Expect(err).To(MatchError(ContainSubstring("over the")))
		})
	})
})

var _ = Describe("a packet child's binding on resume", func() {
	var (
		f   *delegateFixture
		req DelegateRequest
	)
	// seed makes an interrupted child of the fixture's parent, whose first brief is brief, and resumes it with resumeTask.
	resumeOf := func(brief, resumeTask string) agent.Profile {
		ctx := context.Background()
		putSkill(must(UserSkillsPath()), "tdd", tddBody)
		roots := must(SkillsRoots(SkillsRequest{Scope: SkillsScopeUser}))
		f.profile.Tools, f.profile.Skills = []string{"fs.read", tool.SkillLoadName}, []string{"tdd"}
		id := must(session.NewID())
		child := must(openChildSession(ctx, f.st, childSpec{id: id, parentID: f.parent.ID, provider: "scripted", modelID: "parent-model",
			harness: "harness", configSHA: "sha", task: brief, profile: profileRef(f.profile)}))
		w := must(f.st.NewEventWriter(ctx, child.ID))
		defer func() { _ = w.Close() }()
		if _, err := w.Append(ctx, session.ActorUser, session.TypeTurnStart, map[string]any{"task": resumeTask}); err != nil {
			panic(err)
		}
		req = f.request()
		req.Task, req.SkillRoots, req.LoadedSkills = resumeTask, roots, skill.Load(roots).Skills
		m := packetManifest("tdd")
		m.Packets[0].Role, m.Packets[0].Task = f.profile.Name, "review the change"
		req.PacketRequires = packetRequires(m)
		rr := DelegateResumeRequest{DelegateRequest: req, ChildID: child.ID, Profiles: []agent.Profile{f.profile}}
		if _, _, err := planResume(ctx, &req, rr); err != nil {
			panic(err)
		}
		return req.Profile
	}
	BeforeEach(func() {
		f = newDelegateFixture()
		setUserConfigDir(GinkgoT(), GinkgoT().TempDir())
	})

	It("re-derives the requirement from the brief the child started with", func() {
		Expect(resumeOf("[packet p1] review the change", "carry on").RequiresSkills).To(Equal([]string{"tdd"}))
	})

	It("does not take it from a later message", func() {
		Expect(resumeOf("review the change", "[packet p1] review the change").RequiresSkills).To(BeEmpty())
	})
})

var _ = Describe("a packet child under ExecuteSwarm (ADR-013 D12)", func() {
	var (
		ctx      context.Context
		f        *swarmExecFixture
		res      ExecuteSwarmResult
		scripted *execLoopStreamer
	)
	read := func(id string) provider.ToolCall {
		return provider.ToolCall{ID: id, Name: "fs.read", Arguments: json.RawMessage(`{"path":"nothing.txt"}`)}
	}
	// run scripts the coordinator's delegate call, then the child's turns, then the coordinator's end.
	run := func(child ...[]provider.StreamEvent) {
		turns := append([][]provider.StreamEvent{callTurn(delegateCall(`{"agent":"writer","task":"[packet p1] write it"}`))}, child...)
		scripted = &execLoopStreamer{turns: append(turns, finishText("swarm done"))}
		f.cfg.Streamer = scripted
		res = f.execute(ctx)
	}
	// firstResultCode is the error code of the first tool.result of the child's own log.
	firstResultCode := func() string {
		for _, e := range must(f.st.Replay(ctx, res.Children[0].ID)) {
			if e.Type == tool.TypeToolResult {
				failure, _ := payloadMap(e.PayloadJSON)["error"].(map[string]any)
				code, _ := failure["code"].(string)
				return code
			}
		}
		return ""
	}
	BeforeEach(func() {
		ctx = context.Background()
		f = newSwarmExecFixture()
		setUserConfigDir(GinkgoT(), GinkgoT().TempDir())
		putSkill(must(UserSkillsPath()), "tdd", tddBody)
		f.cfg.SkillsScope = SkillsScopeUser
		f.cfg.Manifest = packetManifest("tdd")
		f.cfg.Profiles[0].MaxTurns, f.cfg.Profiles[1].MaxTurns = 6, 8
		f.cfg.Profiles[1].Tools, f.cfg.Profiles[1].Skills = []string{"fs.read", tool.SkillLoadName}, []string{"tdd"}
	})

	Describe("that runs a tool, is refused, loads the skill and then works", func() {
		BeforeEach(func() {
			run(callTurn(read("r1")), callTurn(skillCall("s1", `{"name":"tdd"}`)), callTurn(read("r2")), finishText("done"))
		})

		It("is refused its first tool at start, as its profile does not require the skill", func() {
			Expect(firstResultCode()).To(Equal(tool.SkillRequiredCode))
		})

		It("has no gap in its log", func() {
			Expect(res.Children[0].SkillGap).To(BeEmpty())
		})

		It("is admitted", func() {
			Expect(res.Packets[0].Admitted).To(BeTrue())
		})
	})

	Describe("that never loads the skill", func() {
		BeforeEach(func() { run(finishText("done"), finishText("still nothing")) })

		It("is not admitted", func() {
			Expect(res.Packets[0].Admitted).To(BeFalse())
		})

		It("states why in the packet's reason", func() {
			Expect(res.Packets[0].Reason).To(ContainSubstring(CodeSkillRequired))
		})

		It("is not accepted", func() {
			Expect(res.Status).To(Equal(SwarmExecNotAccepted))
		})
	})

	It("reads, from a child's own log, that a tool ran before the skill", func() {
		parent := must(f.st.CreateSession(ctx, "parent-session", "scripted", "m", "h", "sha"))
		id := must(session.NewID())
		child := must(openChildSession(ctx, f.st, childSpec{id: id, parentID: parent.ID, provider: "scripted", modelID: "m",
			harness: "h", configSHA: "sha", task: "[packet p1] write it", profile: &DelegateProfileRef{Name: "writer"}}))
		w := must(f.st.NewEventWriter(ctx, child.ID))
		defer func() { _ = w.Close() }()
		for _, typ := range []string{tool.TypeToolCall, tool.TypeToolResult} {
			if _, err := w.Append(ctx, session.ActorUser, typ, map[string]any{"tool": "fs.read", "ok": true}); err != nil {
				panic(err)
			}
		}
		got := must(describeSwarmChild(ctx, f.st, child.ID, "writer", f.cfg.Manifest))
		Expect(got.SkillGap).To(Equal("skill_not_loaded_first: tdd"))
	})
})

var _ = Describe("admission of a packet child", func() {
	admit := func(child ExecutedChild) error {
		a := &packetAdmitter{inner: execAdmitAll{}, byPacket: map[string]ExecutedChild{"p1": child}}
		return a.Admit(packetManifest("tdd").Packets[0], []byte("write it"))
	}

	It("refuses a completed child whose log has a gap, with the reason", func() {
		err := admit(ExecutedChild{ID: "c1", Status: "completed", PacketID: "p1", SkillGap: "skill_not_loaded_first: tdd"})
		Expect(err).To(MatchError(ContainSubstring("skill_not_loaded_first: tdd")))
	})

	It("admits a completed child with no gap", func() {
		Expect(admit(ExecutedChild{ID: "c1", Status: "completed", PacketID: "p1"})).To(Succeed())
	})

	It("prefers a completed child without a gap to an earlier one with it", func() {
		got := attributedChildren([]ExecutedChild{
			{ID: "c1", Status: "completed", PacketID: "p1", SkillGap: "skill_not_loaded: tdd"},
			{ID: "c2", Status: "completed", PacketID: "p1"}})
		Expect(got["p1"].ID).To(Equal("c2"))
	})

	It("keeps a completed child with a gap over a later child that is not completed", func() {
		got := attributedChildren([]ExecutedChild{
			{ID: "c1", Status: "completed", PacketID: "p1", SkillGap: "skill_not_loaded: tdd"},
			{ID: "c2", Status: "failed", PacketID: "p1"}})
		Expect(got["p1"].ID).To(Equal("c1"))
	})
})

var _ = Describe("the digest of a manifest recorded before requires_skills existed", func() {
	It("is unchanged: the hex digest the code before packet 5b computed", func() {
		m := swarm.Manifest{Name: "demo", Scope: "demo", Coordinator: "coord",
			Packets: []swarm.Packet{
				{ID: "p1", Scope: "demo.a", Task: "write it", Role: "writer", SourceSHA256: "ab"},
				{ID: "p2", Scope: "demo.b", Task: "review it", Role: "reviewer", Prerequisites: []string{"p1"}, SourceSHA256: "cd"}},
			Gates: []swarm.Gate{{Name: "go", Description: "builds", Command: "true"}}}
		Expect(must(swarmManifestSHA(m))).To(Equal("5c8a26bad7b2c07458eaa5bdb5491a4cd429b450318008c70ec7aac2f6c6a348"))
	})
})
