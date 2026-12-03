package lintconfig_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/scripts/lintconfig"
)

// repoConfig is the repository's golangci-lint configuration, named under the repository root.
const (
	repoRoot   = "../.."
	repoConfig = ".golangci.yml"
)

// testRulePath is the only exclusion pattern allowed to cover test files for the new linters.
const testRulePath = `_test\.go`

// newLinters are the five defect linters PLAN-QUALITY-001 LINT1a enables over the whole tree.
var newLinters = []string{"containedctx", "errchkjson", "forcetypeassert", "nilerr", "noctx"}

// originalLinters were enabled before LINT1a; pinned so that none is dropped silently.
var originalLinters = []string{
	"errcheck", "ginkgolinter", "govet", "ineffassign", "staticcheck", "unused", "gocritic", "revive", "unparam",
	"copyloopvar", "bodyclose", "errorlint", "gocyclo", "misspell", "nakedret", "prealloc", "rowserrcheck", "unconvert",
	"whitespace",
}

// allLinters is every linter the enable list must hold, originals first.
var allLinters = append(slices.Clone(originalLinters), newLinters...)

// pinnedRules is the exact (path, linter, source) set of the non-test exclusions of PLAN-QUALITY-001 6.1.
var pinnedRules = []lintconfig.Rule{
	{Path: `cmd/flowstate/serve\.go`, Linters: []string{"nilerr"}, Source: `^\s*return nil$`},
	{Path: `cmd/flowstate/sessionrun\.go`, Linters: []string{"nilerr"}, Source: `^\s*return nil$`},
	{Path: `internal/app/delegateresume\.go`, Linters: []string{"nilerr"}, Source: `reservation is not live`},
	{Path: `internal/app/execloop\.go`, Linters: []string{"nilerr"}, Source: `unserialisable result`},
	{Path: `internal/provider/tool_contract\.go`, Linters: []string{"nilerr"}, Source: `^\s*return nil$`},
	{Path: `internal/provider/zai/anthropic_tools\.go`, Linters: []string{"nilerr"}, Source: `^\s*return true, nil$`},
	{Path: `internal/skill/load\.go`, Linters: []string{"nilerr"}, Source: `^\s*return nil$`},
	{Path: `cmd/flowstate/sessiondoctor\.go`, Linters: []string{"forcetypeassert"}, Source: `\["(unmatched|denials)"\]\.\(\[\]any\)`},
	{Path: `internal/provider/zai/anthropic_tools\.go`, Linters: []string{"forcetypeassert"}, Source: `last\.Content\.\(\[\]anthropicBlock\)`},
	{Path: `cmd/flowstate/serve\.go`, Linters: []string{"noctx"}, Source: `net\.Listen\(`},
	{Path: `internal/tool/hookrun_types\.go`, Linters: []string{"containedctx"}, Source: `^\s*parent\s+context\.Context$`},
}

// triple is the comparable form of a rule: its path, linters and source.
type triple struct{ path, linters, source string }

var _ = Describe("Lint configuration", func() {
	var cfg lintconfig.Config

	BeforeEach(func() {
		var err error
		cfg, err = lintconfig.Load(os.DirFS(repoRoot), repoConfig)
		Expect(err).NotTo(HaveOccurred())
	})

	Describe("Load", func() {
		It("returns a wrapped error for a missing file", func() {
			_, err := lintconfig.Load(fstest.MapFS{}, repoConfig)
			Expect(err).To(MatchError(ContainSubstring("read lint config")))
		})

		It("returns a wrapped error for undecodable YAML", func() {
			broken := fstest.MapFS{repoConfig: &fstest.MapFile{Data: []byte("linters: [enable\n")}}
			_, err := lintconfig.Load(broken, repoConfig)
			Expect(err).To(MatchError(ContainSubstring("decode lint config")))
		})
	})

	Describe("enabled linters", func() {
		DescribeTable("enables each new linter",
			func(linter string) {
				Expect(missingEnabled(cfg, linter)).To(BeEmpty())
			},
			Entry("containedctx", "containedctx"),
			Entry("errchkjson", "errchkjson"),
			Entry("forcetypeassert", "forcetypeassert"),
			Entry("nilerr", "nilerr"),
			Entry("noctx", "noctx"),
		)

		It("keeps every original linter enabled", func() {
			Expect(missingEnabled(cfg, originalLinters...)).To(BeEmpty())
		})

		DescribeTable("reports a new linter removed from the enable list",
			func(linter string) {
				mutated := withoutLinter(cfg, linter)
				Expect(missingEnabled(mutated, allLinters...)).To(ConsistOf(linter))
			},
			Entry("containedctx", "containedctx"),
			Entry("errchkjson", "errchkjson"),
			Entry("forcetypeassert", "forcetypeassert"),
			Entry("nilerr", "nilerr"),
			Entry("noctx", "noctx"),
		)

		It("reports an original linter removed from the enable list", func() {
			mutated := withoutLinter(cfg, "whitespace")
			Expect(missingEnabled(mutated, originalLinters...)).To(ConsistOf("whitespace"))
		})
	})

	Describe("exclusions for the new linters", func() {
		It("gives every rule a path, and a source unless it is the test rule", func() {
			Expect(unscopedRules(cfg)).To(BeEmpty())
		})

		It("reports every pinned rule whose path is blanked", func() {
			mutated := editPinned(cfg, func(rule *lintconfig.Rule) { rule.Path = "" })
			Expect(unscopedRules(mutated)).To(ConsistOf(problemsFor("rule without a path")))
		})

		It("reports every pinned rule whose source is blanked", func() {
			mutated := editPinned(cfg, func(rule *lintconfig.Rule) { rule.Source = "" })
			Expect(unscopedRules(mutated)).To(ConsistOf(problemsFor("rule without a source")))
		})

		It("keeps exactly the pinned (path, linter, source) rules", func() {
			Expect(ruleDrift(cfg)).To(BeEmpty())
		})

		It("reports a changed source", func() {
			mutated := editRule(cfg, `internal/app/execloop\.go`, "nilerr", func(rule *lintconfig.Rule) {
				rule.Source = "unseriali[s]able result"
			})
			Expect(ruleDrift(mutated)).To(ConsistOf(
				`missing internal/app/execloop\.go nilerr unserialisable result`,
				`unexpected internal/app/execloop\.go nilerr unseriali[s]able result`,
			))
		})

		It("keeps one test rule that names exactly the new linters", func() {
			Expect(testRuleProblems(cfg)).To(BeEmpty())
		})

		It("reports the test rule widened to every file", func() {
			mutated := editRule(cfg, testRulePath, "nilerr", func(rule *lintconfig.Rule) { rule.Path = `\.go` })
			Expect(testRuleProblems(mutated)).To(ConsistOf(fmt.Sprintf("0 %s rules name the new linters, want 1", testRulePath)))
		})

		It("reports the test rule naming another linter", func() {
			mutated := editRule(cfg, testRulePath, "nilerr", func(rule *lintconfig.Rule) {
				rule.Linters = append(rule.Linters, "errcheck")
			})
			Expect(testRuleProblems(mutated)).To(ConsistOf(testRulePath + " rule also names errcheck"))
		})
	})
})

// withoutLinter returns a copy of cfg whose enable list lacks linter.
func withoutLinter(cfg lintconfig.Config, linter string) lintconfig.Config {
	cfg.Linters.Enable = slices.DeleteFunc(slices.Clone(cfg.Linters.Enable), func(name string) bool { return name == linter })
	return cfg
}

// edited returns a copy of cfg with edit applied to every exclusion rule. The copy owns its
// slices, so the loaded configuration is never mutated.
func edited(cfg lintconfig.Config, edit func(*lintconfig.Rule)) lintconfig.Config {
	rules := slices.Clone(cfg.Linters.Exclusions.Rules)
	for i := range rules {
		rules[i].Linters = slices.Clone(rules[i].Linters)
		edit(&rules[i])
	}
	cfg.Linters.Exclusions.Rules = rules
	return cfg
}

// editPinned applies edit to the pinned rules only.
func editPinned(cfg lintconfig.Config, edit func(*lintconfig.Rule)) lintconfig.Config {
	return edited(cfg, func(rule *lintconfig.Rule) {
		if slices.Contains(pinnedTriples(), tripleOf(*rule)) {
			edit(rule)
		}
	})
}

// editRule applies edit to the rules for path that name linter.
func editRule(cfg lintconfig.Config, path, linter string, edit func(*lintconfig.Rule)) lintconfig.Config {
	return edited(cfg, func(rule *lintconfig.Rule) {
		if rule.Path == path && slices.Contains(rule.Linters, linter) {
			edit(rule)
		}
	})
}

// missingEnabled returns the linters absent from the enable list, in the given order.
func missingEnabled(cfg lintconfig.Config, linters ...string) []string {
	var absent []string
	for _, linter := range linters {
		if !slices.Contains(cfg.Linters.Enable, linter) {
			absent = append(absent, linter)
		}
	}
	return absent
}

// unscopedRules returns every rule naming a new linter that has no path, or no source unless
// it is the test rule: a rule without both is a blanket waiver.
func unscopedRules(cfg lintconfig.Config) []string {
	var problems []string
	for _, rule := range cfg.RulesNaming(newLinters...) {
		named := strings.Join(newLintersIn(rule), ",")
		if rule.Path == "" {
			problems = append(problems, named+" rule without a path")
		}
		if rule.Source == "" && rule.Path != testRulePath {
			problems = append(problems, named+" rule without a source")
		}
	}
	return problems
}

// newLintersIn returns the new linters the rule names, in newLinters order.
func newLintersIn(rule lintconfig.Rule) []string {
	var named []string
	for _, linter := range newLinters {
		if slices.Contains(rule.Linters, linter) {
			named = append(named, linter)
		}
	}
	return named
}

// problemsFor returns the problem unscopedRules reports for each pinned rule.
func problemsFor(problem string) []string {
	problems := make([]string, len(pinnedRules))
	for i, rule := range pinnedRules {
		problems[i] = rule.Linters[0] + " " + problem
	}
	return problems
}

// ruleDrift returns, sorted, the pinned rules the configuration lacks and the non-test rules
// it has beyond them.
func ruleDrift(cfg lintconfig.Config) []string {
	var actual []triple
	for _, rule := range cfg.RulesNaming(newLinters...) {
		if rule.Path != testRulePath {
			actual = append(actual, tripleOf(rule))
		}
	}
	var drift []string
	for _, want := range pinnedTriples() {
		if !slices.Contains(actual, want) {
			drift = append(drift, "missing "+describe(want))
		}
	}
	for _, have := range actual {
		if !slices.Contains(pinnedTriples(), have) {
			drift = append(drift, "unexpected "+describe(have))
		}
	}
	slices.Sort(drift)
	return drift
}

func pinnedTriples() []triple {
	var triples []triple
	for _, rule := range pinnedRules {
		triples = append(triples, tripleOf(rule))
	}
	return triples
}

func tripleOf(rule lintconfig.Rule) triple {
	return triple{rule.Path, strings.Join(rule.Linters, ","), rule.Source}
}

func describe(rule triple) string {
	return rule.path + " " + rule.linters + " " + rule.source
}

// testRuleProblems returns how the rules at testRulePath fail to be exactly one rule naming
// exactly the new linters.
func testRuleProblems(cfg lintconfig.Config) []string {
	var found []lintconfig.Rule
	for _, rule := range cfg.RulesNaming(newLinters...) {
		if rule.Path == testRulePath {
			found = append(found, rule)
		}
	}
	if len(found) != 1 {
		return []string{fmt.Sprintf("%d %s rules name the new linters, want 1", len(found), testRulePath)}
	}
	var problems []string
	for _, linter := range newLinters {
		if !slices.Contains(found[0].Linters, linter) {
			problems = append(problems, testRulePath+" rule lacks "+linter)
		}
	}
	for _, linter := range found[0].Linters {
		if !slices.Contains(newLinters, linter) {
			problems = append(problems, testRulePath+" rule also names "+linter)
		}
	}
	return problems
}
