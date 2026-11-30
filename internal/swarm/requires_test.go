package swarm_test

import (
	"encoding/json"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/swarm"
)

var _ = Describe("a packet's requires_skills (ADR-013 D10, D12)", func() {
	// doc is a one-packet manifest whose packet carries the given requires_skills line(s).
	doc := func(requires string) []byte {
		return []byte("name: demo\nscope: m2\npackets:\n  - id: a\n    scope: m2\n    task: build it\n" +
			"    source_sha256: " + bodyHashOf("build it") + "\n    role: builder\n" + requires +
			"gates:\n  - name: tests\n    description: pass\n    command: \"true\"\n")
	}
	list := func(names ...string) string {
		out := "    requires_skills:\n"
		for _, n := range names {
			out += fmt.Sprintf("      - %q\n", n)
		}
		return out
	}
	many := func(n int) []string {
		names := make([]string, n)
		for i := range names {
			names[i] = fmt.Sprintf("skill-%d", i)
		}
		return names
	}

	packetJSON := func(p swarm.Packet) string {
		raw, err := json.Marshal(p)
		if err != nil {
			panic(err)
		}
		return string(raw)
	}

	It("is read from the manifest's requires_skills key, in order", func() {
		m, err := swarm.ParseManifest(doc(list("tdd", "review")))
		if err != nil {
			panic(err)
		}
		Expect(m.Packets[0].RequiresSkills).To(Equal([]string{"tdd", "review"}))
	})

	It("is nil for a packet that names none", func() {
		m, err := swarm.ParseManifest(doc(""))
		if err != nil {
			panic(err)
		}
		Expect(m.Packets[0].RequiresSkills).To(BeNil())
	})

	It("accepts the largest list: 16 names", func() {
		m, err := swarm.ParseManifest(doc(list(many(16)...)))
		if err != nil {
			panic(err)
		}
		Expect(m.Packets[0].RequiresSkills).To(HaveLen(16))
	})

	DescribeTable("refuses, naming the packet",
		func(requires, why string) {
			_, err := swarm.ParseManifest(doc(requires))
			Expect(err).To(MatchError(And(ContainSubstring("packet a"), ContainSubstring(why))))
		},
		Entry("a pattern", list("td*"), "exact skill name"),
		Entry("a bare star", list("*"), "exact skill name"),
		Entry("a name that is not a skill name", list("Not A Name"), "exact skill name"),
		Entry("a name over 64 characters", list(strings.Repeat("a", 65)), "exact skill name"),
		Entry("a name twice", list("tdd", "tdd"), `lists "tdd" twice`),
		Entry("17 names", list(many(17)...), "more than 16"),
		Entry("a null entry", "    requires_skills:\n      - ~\n", "must be a string"),
		Entry("a number", "    requires_skills:\n      - 123\n", "must be a string"),
		Entry("a boolean", "    requires_skills:\n      - true\n", "must be a string"))

	It("is left out of the JSON a manifest is digested from when it is empty", func() {
		raw := packetJSON(swarm.Packet{ID: "a"})
		Expect(raw).NotTo(ContainSubstring("RequiresSkills"))
	})

	It("is part of the JSON when it names a skill", func() {
		raw := packetJSON(swarm.Packet{ID: "a", RequiresSkills: []string{"tdd"}})
		Expect(raw).To(ContainSubstring(`"RequiresSkills":["tdd"]`))
	})
})
