package main

import "github.com/baphled/flowstate/internal/app"

// cliError is a failure carrying one of the closed error codes; it
// renders as a single JSON object on stderr.
type cliError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// flags holds the parsed global flags for one invocation.
type flags struct {
	db     string
	dbSet  bool // --db was supplied explicitly
	json   bool
	status string
	// session new
	provider   string
	model      string
	task       string
	parent     string
	reserve    int64
	reserveSet bool
	follow     bool
	// session message
	msgFrom      string
	msgBody      string
	manifestPath string
	// config file (CLI-AND-API-CONTRACT §4)
	configPath   string
	config       cliConfig
	configSource string
	// session tool
	tool      string
	toolArg   string
	allow     []string
	allowFile string
	workdir   string
	agents    string        // --agents scope: user, project or both; empty offers no delegation
	hooks     app.HookScope // --hooks scope as parsed; empty means not given, see hooksScope
	hooksSet  bool          // --hooks was supplied explicitly
	// skills settings (ADR-013 D16)
	skills        app.SkillsScope // --skills scope as parsed; empty means not given, see skillsScope
	skillsSet     bool            // --skills was supplied explicitly
	skillsPaths   []string        // --skills-path, repeatable, absolute
	skillsDefault []string        // --skills-default, repeatable; a value may be a comma-separated list
	// session unlock
	force bool // --force: delete the lease row instead of reporting it
	// session compact
	instructions string // --instructions: a focus line for the summary
	// session run
	budget    int64
	budgetSet bool // --budget was supplied explicitly
	maxTokens int64
	maxTurns  int64 // --max-turns tool-loop turn limit; 0 means the default
}

// cliConfig holds one parsed flowstate.json: session defaults that
// explicit flags strictly override. Secrets are never config-sourced;
// the loader rejects secret-looking keys at any depth.
type cliConfig struct {
	DefaultProvider string   `json:"default_provider"`
	DefaultModel    string   `json:"default_model"`
	DefaultBudget   int64    `json:"default_budget"`
	StoragePath     string   `json:"storage_path"`
	ToolAllowlist   []string `json:"tool_allowlist"`
	// Compaction is the optional compaction object (ADR-010, D7).
	Compaction app.CompactionConfig `json:"compaction"`
	// SkillsPaths and SkillsDefault are the skills settings (ADR-013 D16):
	// absolute directories, and the root session's offered skill names or
	// `*`-suffixed prefixes. An ambient flowstate.json may not set them; an
	// explicit --config file may.
	SkillsPaths   []string `json:"skills_paths"`
	SkillsDefault []string `json:"skills_default"`
	// The failover_* keys are the provider failover settings (ADR-014 D2):
	// explicit --config only, never the ambient file. The numbers are pointers
	// so an unset key is not zero.
	FailoverChain                []string `json:"failover_chain"`
	FailoverRetries              *int     `json:"failover_retries"`
	FailoverBaseDelayMS          *int     `json:"failover_base_delay_ms"`
	FailoverMaxDelayMS           *int     `json:"failover_max_delay_ms"`
	FailoverCooldownSeconds      *int     `json:"failover_cooldown_seconds"`
	FailoverQuotaCooldownMinutes *int     `json:"failover_quota_cooldown_minutes"`
	FailoverStatePath            string   `json:"failover_state_path"`
}

// compositionOption is one optional part of the canonical composition: it adds
// its keys to the composition only when it has something set, so a hash
// recorded before the part existed is still reproduced.
type compositionOption interface {
	addTo(composition map[string]any)
}

// failoverSettings is the effective failover keys of one invocation as a
// composition part: a pin (--provider or --model) drops the chain but keeps the
// tuning keys (ADR-014 D8).
type failoverSettings struct {
	Keys app.FailoverKeys
}

// skillsSettings is the effective skills settings of one invocation: the
// --skills-path and --skills-default flags, else the config keys. Both join the
// composition hash only when non-empty.
type skillsSettings struct {
	Paths   []string
	Default []string
}

// usageSentinel satisfies errors.Is against app.ErrUsage while
// formatting a usage message.
type usageSentinel struct{}

// sigintCancelledKey marks a context cancelled by SIGINT, SIGTERM or SIGHUP; its
// presence routes session cancel to the exit-130 contract path.
type sigintCancelledKey struct{}

// unlockResult is the JSON object `session unlock` prints (schema session-unlock).
type unlockResult struct {
	Session        string            `json:"session"`
	Item           string            `json:"item"`
	Outcome        string            `json:"outcome"`
	Holder         *app.UnlockHolder `json:"holder"`
	MachineMatches bool              `json:"machine_matches"`
	LegacyRow      bool              `json:"legacy_row"`
	EventAppended  bool              `json:"event_appended"`
	Message        string            `json:"message"`
}
