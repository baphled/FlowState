package app

// FailoverCandidate is one provider and model of a failover chain, written
// provider/model in configuration (ADR-014 D1).
type FailoverCandidate struct {
	Provider string
	Model    string
}

// FailoverKeys are the failover_* config keys as the config file carries them
// (ADR-014 D2). A nil number or an empty StatePath is an unset key, which takes
// its default; an unset key is not the same as zero.
type FailoverKeys struct {
	Chain                []string
	Retries              *int
	BaseDelayMS          *int
	MaxDelayMS           *int
	CooldownSeconds      *int
	QuotaCooldownMinutes *int
	StatePath            string
}

// FailoverSettings are the tuning values after defaults (ADR-014 D2). StatePath
// stays empty when unset: the default location is chosen where the state is
// opened, not here.
type FailoverSettings struct {
	Retries              int
	BaseDelayMS          int
	MaxDelayMS           int
	CooldownSeconds      int
	QuotaCooldownMinutes int
	StatePath            string
}

// FailoverChain is a validated chain: the session identity first, then the
// configured fallbacks with duplicates dropped. Pinned is true when the run
// named its provider or model explicitly and so has one candidate (D8).
type FailoverChain struct {
	Candidates []FailoverCandidate
	Pinned     bool
	Settings   FailoverSettings
}

// FailoverRequest is everything BuildFailoverChain decides from. It reads no
// environment and resolves no window or provider by itself: Resolve is the
// provider seam of the run, and the windows come from ResolveContextWindow with
// the profile window and compaction settings given here.
type FailoverRequest struct {
	// Identity is candidate 0: the session's own provider and model.
	Identity FailoverCandidate
	// Pinned is true when --provider or --model was given (D8).
	Pinned bool
	// ToolSurface is true when the run has a tool surface; Swarm is true for
	// any swarm run. Either makes the subscription route in a chain
	// config_invalid (D9).
	ToolSurface bool
	Swarm       bool
	Keys        FailoverKeys
	// Compaction and ProfileWindow decide the context windows (D12).
	Compaction    CompactionConfig
	ProfileWindow int
	// Resolve resolves a candidate's provider by name, for the D9 check.
	Resolve ProviderResolver
}
