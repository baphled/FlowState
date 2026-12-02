package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/provider/anthropic"
)

// The failover defaults are Pi's numbers (ADR-014 D2).
const (
	defaultFailoverRetries         = 3
	defaultFailoverBaseDelayMS     = 2000
	defaultFailoverMaxDelayMS      = 60000
	defaultFailoverCooldownSeconds = 300
	defaultFailoverQuotaMinutes    = 60
)

// FailoverKeysSet reports whether any failover_* key is set. A configured zero
// counts: an unset key is not the same as zero.
func FailoverKeysSet(k FailoverKeys) bool {
	return len(k.Chain) > 0 || k.Retries != nil || k.BaseDelayMS != nil || k.MaxDelayMS != nil ||
		k.CooldownSeconds != nil || k.QuotaCooldownMinutes != nil || k.StatePath != ""
}

// IsSubscriptionRoute reports whether a resolved provider is the Anthropic
// subscription route, the user's own claude binary (ADR-008, ADR-014 D9).
func IsSubscriptionRoute(p provider.Provider) bool {
	_, ok := p.(*anthropic.Subscription)
	return ok
}

// ValidateFailoverKeys applies the rules every set key must meet, whichever run
// reads it: chain entries are provider/model, the numbers are in range and the
// state path is absolute (a relative path would depend on the working
// directory). Each failure is config_invalid naming its key.
func ValidateFailoverKeys(k FailoverKeys) error {
	for _, entry := range k.Chain {
		if _, ok := splitFailoverCandidate(entry); !ok {
			return fmt.Errorf("%w: failover_chain entry %q must be provider/model", ErrConfigInvalid, entry)
		}
	}
	if k.StatePath != "" && !filepath.IsAbs(k.StatePath) {
		return fmt.Errorf("%w: failover_state_path must be an absolute path, got %q", ErrConfigInvalid, k.StatePath)
	}
	settings := failoverSettings(k)
	for _, f := range []struct {
		key   string
		value int
		min   int
		set   bool
	}{
		{"failover_retries", settings.Retries, 0, k.Retries != nil},
		{"failover_base_delay_ms", settings.BaseDelayMS, 1, k.BaseDelayMS != nil},
		{"failover_cooldown_seconds", settings.CooldownSeconds, 1, k.CooldownSeconds != nil},
		{"failover_quota_cooldown_minutes", settings.QuotaCooldownMinutes, 1, k.QuotaCooldownMinutes != nil},
	} {
		if f.set && f.value < f.min {
			return fmt.Errorf("%w: %s must be at least %d, got %d", ErrConfigInvalid, f.key, f.min, f.value)
		}
	}
	if settings.MaxDelayMS < settings.BaseDelayMS {
		return fmt.Errorf("%w: failover_max_delay_ms (%d) must not be below failover_base_delay_ms (%d)",
			ErrConfigInvalid, settings.MaxDelayMS, settings.BaseDelayMS)
	}
	return nil
}

// BuildFailoverChain turns the session identity, the pin, the failover_* keys
// and the run's shape into a validated chain (ADR-014 D1, D8, D9, D12). It is
// pure: it runs nothing and reads no environment. Every failure wraps
// ErrConfigInvalid, so the exit code is today's config_invalid.
func BuildFailoverChain(req FailoverRequest) (FailoverChain, error) {
	if err := ValidateFailoverKeys(req.Keys); err != nil {
		return FailoverChain{}, err
	}
	chain := FailoverChain{Candidates: []FailoverCandidate{req.Identity}, Pinned: req.Pinned, Settings: failoverSettings(req.Keys)}
	if req.Pinned {
		return chain, nil
	}
	seen := map[string]bool{tableKey(req.Identity.Provider, req.Identity.Model): true}
	for _, entry := range req.Keys.Chain {
		c, _ := splitFailoverCandidate(entry)
		if key := tableKey(c.Provider, c.Model); !seen[key] {
			seen[key] = true
			chain.Candidates = append(chain.Candidates, c)
		}
	}
	if len(chain.Candidates) < 2 {
		return chain, nil
	}
	if err := checkFailoverRoutes(req, chain.Candidates); err != nil {
		return FailoverChain{}, err
	}
	if err := checkFailoverWindows(req, chain.Candidates); err != nil {
		return FailoverChain{}, err
	}
	return chain, nil
}

// splitFailoverCandidate splits provider/model at the first slash; both parts
// must be non-empty.
func splitFailoverCandidate(entry string) (FailoverCandidate, bool) {
	name, model, ok := strings.Cut(entry, "/")
	if !ok || name == "" || model == "" {
		return FailoverCandidate{}, false
	}
	return FailoverCandidate{Provider: name, Model: model}, true
}

// failoverSettings fills the unset keys with their defaults.
func failoverSettings(k FailoverKeys) FailoverSettings {
	or := func(v *int, d int) int {
		if v == nil {
			return d
		}
		return *v
	}
	return FailoverSettings{
		Retries:              or(k.Retries, defaultFailoverRetries),
		BaseDelayMS:          or(k.BaseDelayMS, defaultFailoverBaseDelayMS),
		MaxDelayMS:           or(k.MaxDelayMS, defaultFailoverMaxDelayMS),
		CooldownSeconds:      or(k.CooldownSeconds, defaultFailoverCooldownSeconds),
		QuotaCooldownMinutes: or(k.QuotaCooldownMinutes, defaultFailoverQuotaMinutes),
		StatePath:            k.StatePath,
	}
}

// checkFailoverRoutes refuses the subscription route in the chain of a run with
// a tool surface and in any swarm run (D9). A provider that does not resolve is
// not refused here: credentials are checked where the candidate is built.
func checkFailoverRoutes(req FailoverRequest, candidates []FailoverCandidate) error {
	if (!req.ToolSurface && !req.Swarm) || req.Resolve == nil {
		return nil
	}
	for _, c := range candidates {
		p, err := req.Resolve(c.Provider)
		if err == nil && IsSubscriptionRoute(p) {
			return fmt.Errorf("%w: failover_chain candidate %s/%s is the Anthropic subscription route, "+
				"which cannot run tools; use FLOWSTATE_ANTHROPIC_AUTH=api_key or remove it from the chain",
				ErrConfigInvalid, c.Provider, c.Model)
		}
	}
	return nil
}

// checkFailoverWindows refuses a candidate whose context window is smaller than
// the head's, or unknown while the head's is known (D12). When a profile or
// compaction.context_window is set, every candidate resolves to it and nothing
// is compared.
func checkFailoverWindows(req FailoverRequest, candidates []FailoverCandidate) error {
	head, source := ResolveContextWindow(candidates[0].Provider, candidates[0].Model, req.ProfileWindow, req.Compaction)
	if source == WindowSourceProfile || source == WindowSourceConfig || head == 0 {
		return nil
	}
	for _, c := range candidates[1:] {
		window, _ := ResolveContextWindow(c.Provider, c.Model, req.ProfileWindow, req.Compaction)
		if window < head {
			return fmt.Errorf("%w: failover_chain candidate %s/%s has context window %d, below the head's %d "+
				"(0 means unknown); compaction works from the head's window",
				ErrConfigInvalid, c.Provider, c.Model, window, head)
		}
	}
	return nil
}
