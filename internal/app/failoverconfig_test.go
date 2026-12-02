package app

import (
	"errors"
	"fmt"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/provider/anthropic"
)

// subscriptionResolver resolves anthropic to the subscription route and every other name to an API-key adapter.
func subscriptionResolver(name string) (provider.Provider, error) {
	if name == "anthropic" {
		return anthropic.NewSubscription("claude", nil), nil
	}
	return anthropic.NewAPIKey("k", "", nil), nil
}

// failoverBase is a request whose head and fallback have known, equal windows.
func failoverBase() FailoverRequest {
	return FailoverRequest{
		Identity: FailoverCandidate{Provider: "z.ai", Model: "glm-4.7"},
		Keys:     FailoverKeys{Chain: []string{"z.ai/glm-4.7"}},
		Resolve:  subscriptionResolver,
	}
}

var _ = Describe("BuildFailoverChain", func() {
	var req FailoverRequest

	BeforeEach(func() { req = failoverBase() })

	build := func() (FailoverChain, error) { return BuildFailoverChain(req) }
	mustBuild := func() FailoverChain {
		chain, err := build()
		if err != nil {
			panic(err)
		}
		return chain
	}

	It("splits provider/model at the first slash", func() {
		req.Compaction = CompactionConfig{ContextWindow: intp(1000)}
		req.Keys.Chain = []string{"openrouter/vendor/model"}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates[1]).To(Equal(FailoverCandidate{Provider: "openrouter", Model: "vendor/model"}))
	})

	It("puts the identity first", func() {
		req.Keys.Chain = []string{"z.ai/glm-5.2"}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates[0]).To(Equal(req.Identity))
	})

	It("drops a repeated candidate", func() {
		req.Keys.Chain = []string{"z.ai/glm-4.7", "z.ai/glm-5.2", "z.ai/glm-5.2"}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates).To(HaveLen(2))
	})

	It("drops a later candidate that is the same provider under an alias", func() {
		req.Identity = FailoverCandidate{Provider: "zai", Model: "glm-4.7"}
		req.Keys.Chain = []string{"z.ai/glm-4.7", "z.ai/glm-5.2"}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates).To(HaveLen(2))
	})

	It("keeps the first spelling of an aliased candidate", func() {
		req.Keys.Chain = []string{"zai/glm-5.2", "z.ai/glm-5.2"}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates).To(Equal([]FailoverCandidate{req.Identity, {Provider: "zai", Model: "glm-5.2"}}))
	})

	It("drops a fallback equal to the head", func() {
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates).To(Equal([]FailoverCandidate{req.Identity}))
	})

	It("applies Pi's defaults to unset keys", func() {
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Settings).To(Equal(FailoverSettings{Retries: 3, BaseDelayMS: 2000, MaxDelayMS: 60000,
			CooldownSeconds: 300, QuotaCooldownMinutes: 60}))
	})

	It("keeps a configured zero retries instead of the default", func() {
		req.Keys.Retries = intp(0)
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Settings.Retries).To(Equal(0))
	})

	It("keeps a configured delay", func() {
		req.Keys.BaseDelayMS = intp(5)
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Settings.BaseDelayMS).To(Equal(5))
	})

	It("is one candidate with only tuning keys", func() {
		req.Keys = FailoverKeys{Retries: intp(2)}
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Candidates).To(HaveLen(1))
	})

	It("keeps an absolute state path", func() {
		path := filepath.Join(GinkgoT().TempDir(), "health.json")
		req.Keys.StatePath = path
		chain, err := build()
		if err != nil {
			panic(err)
		}
		Expect(chain.Settings.StatePath).To(Equal(path))
	})

	Describe("a pin (D8)", func() {
		BeforeEach(func() {
			req.Pinned = true
			req.Identity = FailoverCandidate{Provider: "z.ai", Model: "glm-5.2"}
		})

		It("is one candidate", func() {
			req.Keys.Chain = []string{"z.ai/glm-4.7"}
			chain, err := build()
			if err != nil {
				panic(err)
			}
			Expect(chain.Candidates).To(Equal([]FailoverCandidate{req.Identity}))
		})

		It("is marked pinned", func() {
			chain, err := build()
			if err != nil {
				panic(err)
			}
			Expect(chain.Pinned).To(BeTrue())
		})

		It("skips the subscription check (D9)", func() {
			req.ToolSurface = true
			req.Keys.Chain = []string{"anthropic/claude-sonnet-5-5"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("skips the window check (D12)", func() {
			req.Keys.Chain = []string{"z.ai/glm-5-turbo"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})
	})

	Describe("the subscription route (D9)", func() {
		BeforeEach(func() {
			req.Identity = FailoverCandidate{Provider: "z.ai", Model: "glm-5.2"}
			req.Keys.Chain = []string{"anthropic/claude-sonnet-5-5"}
			req.Compaction = CompactionConfig{ContextWindow: intp(1000)}
		})

		It("is refused in the chain of a run with a tool surface", func() {
			req.ToolSurface = true
			_, err := build()
			Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
		})

		It("is refused in the chain of any swarm run", func() {
			req.Swarm = true
			_, err := build()
			Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
		})

		It("names the candidate it refuses", func() {
			req.ToolSurface = true
			_, err := build()
			Expect(err).To(MatchError(ContainSubstring("anthropic/claude-sonnet-5-5")))
		})

		It("is allowed in the chain of a text-only run", func() {
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("is allowed through the API-key route in a tool run", func() {
			req.ToolSurface = true
			req.Resolve = func(string) (provider.Provider, error) { return anthropic.NewAPIKey("k", "", nil), nil }
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("is not checked for a chain of one candidate", func() {
			req.ToolSurface = true
			req.Identity = FailoverCandidate{Provider: "anthropic", Model: "sonnet"}
			req.Keys.Chain = nil
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("is not refused because a provider cannot be resolved", func() {
			req.ToolSurface = true
			req.Resolve = func(string) (provider.Provider, error) { return nil, fmt.Errorf("no key") }
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})
	})

	Describe("the context window (D12)", func() {
		BeforeEach(func() { req.Identity = FailoverCandidate{Provider: "z.ai", Model: "glm-5.2"} })

		It("refuses a candidate with a smaller window", func() {
			req.Keys.Chain = []string{"z.ai/glm-5-turbo"}
			_, err := build()
			Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
		})

		It("names the candidate with the smaller window", func() {
			req.Keys.Chain = []string{"z.ai/glm-5-turbo"}
			_, err := build()
			Expect(err).To(MatchError(ContainSubstring("z.ai/glm-5-turbo")))
		})

		It("refuses a candidate with an unknown window while the head's is known", func() {
			req.Keys.Chain = []string{"z.ai/no-such-model"}
			_, err := build()
			Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
		})

		It("accepts a larger window", func() {
			req.Identity = FailoverCandidate{Provider: "z.ai", Model: "glm-4.7"}
			req.Keys.Chain = []string{"z.ai/glm-5.2"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("compares nothing when the head's window is unknown", func() {
			req.Identity = FailoverCandidate{Provider: "ollama", Model: "local"}
			req.Keys.Chain = []string{"z.ai/no-such-model"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("compares nothing when compaction.context_window is configured", func() {
			req.Compaction = CompactionConfig{ContextWindow: intp(1000)}
			req.Keys.Chain = []string{"z.ai/no-such-model"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})

		It("compares nothing when a profile window is set", func() {
			req.ProfileWindow = 1000
			req.Keys.Chain = []string{"z.ai/no-such-model"}
			Expect(mustBuild().Candidates[0]).To(Equal(req.Identity))
		})
	})

	DescribeTable("refuses an invalid key as config_invalid naming it",
		func(mutate func(*FailoverKeys), key string) {
			mutate(&req.Keys)
			_, err := build()
			Expect(err).To(MatchError(ContainSubstring(key)))
		},
		Entry("a relative state path", func(k *FailoverKeys) { k.StatePath = "health.json" }, "failover_state_path"),
		Entry("a chain entry with no slash", func(k *FailoverKeys) { k.Chain = []string{"zai"} }, "failover_chain"),
		Entry("a chain entry with an empty model", func(k *FailoverKeys) { k.Chain = []string{"zai/"} }, "failover_chain"),
		Entry("a chain entry with an empty provider", func(k *FailoverKeys) { k.Chain = []string{"/m"} }, "failover_chain"),
		Entry("negative retries", func(k *FailoverKeys) { k.Retries = intp(-1) }, "failover_retries"),
		Entry("a zero base delay", func(k *FailoverKeys) { k.BaseDelayMS = intp(0) }, "failover_base_delay_ms"),
		Entry("a maximum delay below the base", func(k *FailoverKeys) { k.MaxDelayMS = intp(1) }, "failover_max_delay_ms"),
		Entry("a zero cooldown", func(k *FailoverKeys) { k.CooldownSeconds = intp(0) }, "failover_cooldown_seconds"),
		Entry("a zero quota cooldown", func(k *FailoverKeys) { k.QuotaCooldownMinutes = intp(0) }, "failover_quota_cooldown_minutes"),
	)

	It("wraps the config-invalid error for a relative state path", func() {
		req.Keys.StatePath = "health.json"
		_, err := build()
		Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
	})

	It("refuses an invalid key under a pin too", func() {
		req.Pinned = true
		req.Keys.StatePath = "health.json"
		_, err := build()
		Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
	})
})

var _ = Describe("FailoverKeysSet", func() {
	It("is false for no key", func() {
		Expect(FailoverKeysSet(FailoverKeys{})).To(BeFalse())
	})

	It("is true for a configured zero", func() {
		Expect(FailoverKeysSet(FailoverKeys{Retries: intp(0)})).To(BeTrue())
	})

	It("is true for a chain", func() {
		Expect(FailoverKeysSet(FailoverKeys{Chain: []string{"a/b"}})).To(BeTrue())
	})

	It("is true for a state path", func() {
		Expect(FailoverKeysSet(FailoverKeys{StatePath: "/x"})).To(BeTrue())
	})
})
