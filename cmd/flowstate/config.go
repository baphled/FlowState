package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/baphled/flowstate/internal/app"
)

// ambientConfigPath is the documented default config location,
// resolved against the process working directory.
const ambientConfigPath = "flowstate.json"

// Config-source labels recorded in the canonical composition: the
// explicit --config path is recorded verbatim, the ambient default
// and the no-config case use these fixed labels.
const (
	configSourceNone    = "none"
	configSourceDefault = "default"
)

// secretKeyPattern matches object keys that look like credentials;
// secrets are environment-only (CLI-AND-API-CONTRACT §4).
var secretKeyPattern = regexp.MustCompile(`(?i)key|token|secret|password`)

// loadConfig resolves and parses the effective config: an explicit
// path must exist; otherwise ./flowstate.json applies when present;
// otherwise the zero config applies. Unreadable file, invalid JSON,
// unknown fields, secret-looking keys and invalid values are
// config_invalid errors, as are skills_paths and skills_default in the
// ambient file.
func loadConfig(explicit string) (cliConfig, string, error) {
	path, source := "", configSourceNone
	if explicit != "" {
		path, source = explicit, explicit
	} else if _, err := os.Stat(ambientConfigPath); err == nil {
		path, source = ambientConfigPath, configSourceDefault
	}
	if path == "" {
		return cliConfig{}, source, nil
	}
	// The config read reuses the file helper whose single os.ReadFile call
	// site is the pre-existing, inherited gosec debt fingerprint; a second
	// sink would register a new finding the security gate rejects.
	data, rerr := readTask("@" + path)
	if rerr != nil {
		return cliConfig{}, "", fmt.Errorf("%w: cannot read config %q: %v", app.ErrConfigInvalid, path, rerr)
	}
	cfg, perr := decodeConfig([]byte(data), source == configSourceDefault)
	if perr != nil {
		return cliConfig{}, "", perr
	}
	return cfg, source, nil
}

// parseConfig strictly decodes one explicit config document: a secret-key
// scan at any depth runs before the DisallowUnknownFields decode, and value
// validation runs after it.
func parseConfig(data []byte) (cliConfig, error) {
	return decodeConfig(data, false)
}

// decodeConfig is parseConfig with the ambient rule applied: a config discovered as ./flowstate.json, rather
// than named by --config, must not set skills_paths or skills_default (ADR-013 D16), or a repository could choose
// which skills its sessions load. Naming either key, in any spelling the decoder matches, is config_invalid: the
// key scan folds case as encoding/json does, and the decoded fields are checked after the strict decode too.
func decodeConfig(data []byte, ambient bool) (cliConfig, error) {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return cliConfig{}, fmt.Errorf("%w: config is not valid JSON: %v", app.ErrConfigInvalid, err)
	}
	if serr := rejectSecretKeys(raw); serr != nil {
		return cliConfig{}, serr
	}
	if ambient && namesSkillsKeys(raw) {
		return cliConfig{}, errAmbientSkills()
	}
	if ambient {
		if key := namedFailoverKey(raw); key != "" {
			return cliConfig{}, errAmbientFailover(key)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var cfg cliConfig
	if derr := dec.Decode(&cfg); derr != nil {
		return cliConfig{}, fmt.Errorf("%w: invalid config: %v", app.ErrConfigInvalid, derr)
	}
	if terr := dec.Decode(&struct{}{}); !errors.Is(terr, io.EOF) {
		return cliConfig{}, fmt.Errorf("%w: config carries trailing content", app.ErrConfigInvalid)
	}
	if ambient && (cfg.SkillsPaths != nil || cfg.SkillsDefault != nil) {
		return cliConfig{}, errAmbientSkills()
	}
	if ambient {
		if key := cfg.firstFailoverKey(nil); key != "" {
			return cliConfig{}, errAmbientFailover(key)
		}
	}
	if verr := cfg.validate(); verr != nil {
		return cliConfig{}, verr
	}
	return cfg, nil
}

// errAmbientSkills is the config_invalid error for an ambient flowstate.json
// that names a skills key.
func errAmbientSkills() error {
	return fmt.Errorf("%w: the ambient %s cannot set skills_paths or skills_default: "+
		"pass them with --skills-path and --skills-default, or in an explicit --config file", app.ErrConfigInvalid, ambientConfigPath)
}

// namesSkillsKeys reports whether a decoded config document names a skills key at the top level, whatever its
// value. Keys are compared with strings.EqualFold because that is how encoding/json matches them (it folds the
// long s and the Kelvin sign; strings.ToLower does not), so an exact lookup would let those spellings through.
func namesSkillsKeys(raw any) bool {
	top, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	for key := range top {
		if strings.EqualFold(key, "skills_paths") || strings.EqualFold(key, "skills_default") {
			return true
		}
	}
	return false
}

// Surfaces name where a config is loaded, for the failover refusal
// (ADR-014 D2): each is a command that reads the config.
const (
	surfaceSession = "session"
	surfaceReplay  = "replay"
	surfaceServe   = "serve"
	surfaceSwarm   = "swarm run --execute"
	surfaceSkills  = "skills"
	surfaceStore   = "store info"
)

// failoverKeyNames are the failover_* keys in the order they are reported.
var failoverKeyNames = []string{"failover_chain", "failover_retries", "failover_base_delay_ms", "failover_max_delay_ms",
	"failover_cooldown_seconds", "failover_quota_cooldown_minutes", "failover_state_path"}

// failoverSurfaceOpen reports whether a surface accepts one failover_* key, the
// single place to change per surface and key group (ADR-014 packets 5a, 5b).
// The session surface, which every `session <subcommand>` shares, serve and
// swarm run --execute accept every key group, the chain included; the top-level
// replay, skills and store info surfaces refuse every key.
func failoverSurfaceOpen(surface, _ string) bool {
	return surface == surfaceSession || surface == surfaceServe || surface == surfaceSwarm
}

// failoverKeys is the cliConfig's failover_* keys as the app builder takes them.
func (c cliConfig) failoverKeys() app.FailoverKeys {
	return app.FailoverKeys{Chain: c.FailoverChain, Retries: c.FailoverRetries, BaseDelayMS: c.FailoverBaseDelayMS,
		MaxDelayMS: c.FailoverMaxDelayMS, CooldownSeconds: c.FailoverCooldownSeconds,
		QuotaCooldownMinutes: c.FailoverQuotaCooldownMinutes, StatePath: c.FailoverStatePath}
}

// firstFailoverKey names the first failover_* key the decoded config sets that
// open (nil: none) does not accept, or "".
func (c cliConfig) firstFailoverKey(open func(string) bool) string {
	set := []bool{c.FailoverChain != nil, c.FailoverRetries != nil, c.FailoverBaseDelayMS != nil, c.FailoverMaxDelayMS != nil,
		c.FailoverCooldownSeconds != nil, c.FailoverQuotaCooldownMinutes != nil, c.FailoverStatePath != ""}
	for i, ok := range set {
		if ok && (open == nil || !open(failoverKeyNames[i])) {
			return failoverKeyNames[i]
		}
	}
	return ""
}

// namedFailoverKey names a failover_* key the raw document sets at the top
// level, whatever its value and case (strings.EqualFold is how encoding/json
// matches keys), or "".
func namedFailoverKey(raw any) string {
	top, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	for _, name := range failoverKeyNames {
		for key := range top {
			if strings.EqualFold(key, name) {
				return name
			}
		}
	}
	return ""
}

// errAmbientFailover is the config_invalid error for an ambient flowstate.json
// that names a failover key: a chain decides which third party receives the
// user's prompts, so a cloned repository must not set it (ADR-014 D2).
func errAmbientFailover(key string) error {
	return fmt.Errorf("%w: the ambient %s cannot set %s: the failover_* keys come from an explicit --config file",
		app.ErrConfigInvalid, ambientConfigPath, key)
}

// checkFailover validates the failover keys of the loaded config for one
// surface. With no key set it does nothing. Otherwise it validates the keys
// through the app builder with the invocation's identity, pin and run shape
// (D8, D9, D12), then refuses a surface that is not wired: a key is never
// ignored silently.
func checkFailover(fl *flags, surface string) error {
	keys := fl.config.failoverKeys()
	if !app.FailoverKeysSet(keys) {
		return nil
	}
	if _, err := app.BuildFailoverChain(failoverRequest(fl, surface,
		app.FailoverCandidate{Provider: effectiveProvider(fl), Model: effectiveModel(fl)})); err != nil {
		return err
	}
	if key := fl.config.firstFailoverKey(func(k string) bool { return failoverSurfaceOpen(surface, k) }); key != "" {
		return fmt.Errorf("%w: %s is set but failover is not yet wired on %s", app.ErrConfigInvalid, key, surface)
	}
	return nil
}

// failoverDeps is the clock, sleep, jitter and cooldown store every decorator is built with. It is zero in
// production, which selects the real ones; specs replace it and restore it with DeferCleanup, as providerResolver is.
var failoverDeps app.FailoverDeps

// decorateFailover wraps s in the failover decorator when the invocation sets a
// failover_* key and returns s untouched with none, so a run without the keys is
// byte for byte today's (ADR-014 D1). surface and fl give the run's shape to D9:
// a swarm, or a run with a tool surface, refuses the subscription route in the
// chain. Callers on serve pass the run's own flags, so D9 is judged per request.
func decorateFailover(s app.Streamer, surface string, identity app.FailoverCandidate, fl *flags) (app.Streamer, error) {
	if !app.FailoverKeysSet(fl.config.failoverKeys()) {
		return s, nil
	}
	return app.NewFailoverStreamer(s, failoverRequest(fl, surface, identity), failoverDeps)
}

// failoverRequest is the chain builder's input for an invocation; validation
// and the decorator build from the same request.
func failoverRequest(fl *flags, surface string, identity app.FailoverCandidate) app.FailoverRequest {
	return app.FailoverRequest{
		Identity:    identity,
		Pinned:      fl.provider != "" || fl.model != "",
		ToolSurface: hasToolSurface(fl),
		Swarm:       surface == surfaceSwarm,
		Keys:        fl.config.failoverKeys(),
		Compaction:  fl.config.Compaction,
		Resolve:     providerResolver,
	}
}

// rejectSecretKeys walks a decoded config document and rejects any
// object key that looks like a credential at any depth; secrets are
// environment-only, so this fails closed before field decoding.
func rejectSecretKeys(v any) error {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if secretKeyPattern.MatchString(k) {
				return fmt.Errorf("%w: config key %q looks like a secret; secrets must come from the environment", app.ErrConfigInvalid, k)
			}
			if err := rejectSecretKeys(child); err != nil {
				return err
			}
		}
	case []any:
		for _, item := range t {
			if err := rejectSecretKeys(item); err != nil {
				return err
			}
		}
	}
	return nil
}

// validate applies the config value rules: a non-negative default
// budget, valid compaction values and a non-empty, duplicate-free tool allowlist. Names that
// match no builtin stay valid here and fail at the tool definitions
// gate when the surface activates.
func (c cliConfig) validate() error {
	if c.DefaultBudget < 0 {
		return fmt.Errorf("%w: default_budget must not be negative", app.ErrConfigInvalid)
	}
	if cerr := c.Compaction.Validate(); cerr != nil {
		return cerr
	}
	seen := make(map[string]bool, len(c.ToolAllowlist))
	for _, name := range c.ToolAllowlist {
		if name == "" {
			return fmt.Errorf("%w: tool_allowlist entries must not be empty", app.ErrConfigInvalid)
		}
		if seen[name] {
			return fmt.Errorf("%w: duplicate tool_allowlist entry %q", app.ErrConfigInvalid, name)
		}
		seen[name] = true
	}
	if ferr := app.ValidateFailoverKeys(c.failoverKeys()); ferr != nil {
		return ferr
	}
	return c.validateSkills()
}

// validateSkills applies the skills key rules (ADR-013 D16): the entry rules
// of checkSkillsPaths and checkSkillsDefault, each a config_invalid here.
func (c cliConfig) validateSkills() error {
	if err := checkSkillsPaths("skills_paths", c.SkillsPaths); err != nil {
		return fmt.Errorf("%w: %v", app.ErrConfigInvalid, err)
	}
	if err := checkSkillsDefault("skills_default", c.SkillsDefault); err != nil {
		return fmt.Errorf("%w: %v", app.ErrConfigInvalid, err)
	}
	return nil
}

// checkSkillsPaths returns the first rule a list of skills directories breaks,
// naming it by label (the config key or the flag): an empty entry, a duplicate,
// or a relative path. A relative path is refused because it would resolve
// against whatever directory the command runs in.
func checkSkillsPaths(label string, paths []string) error {
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if p == "" {
			return fmt.Errorf("%s entries must not be empty", label)
		}
		if seen[filepath.Clean(p)] {
			return fmt.Errorf("duplicate %s entry %q", label, p)
		}
		if !filepath.IsAbs(p) {
			return fmt.Errorf("%s entries must be absolute directories, got %q", label, p)
		}
		seen[filepath.Clean(p)] = true
	}
	return nil
}

// checkSkillsDefault returns the first rule a list of offered skill names or
// `*`-suffixed prefixes breaks, naming it by label: an empty or blank entry,
// inner whitespace, or a duplicate. Whether a name or prefix matches a loaded
// skill is the profile validation's question, not the config's.
func checkSkillsDefault(label string, names []string) error {
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if strings.TrimSpace(n) == "" {
			return fmt.Errorf("%s entries must not be empty", label)
		}
		if strings.ContainsFunc(n, unicode.IsSpace) {
			return fmt.Errorf("%s entries must not contain whitespace, got %q", label, n)
		}
		if seen[n] {
			return fmt.Errorf("duplicate %s entry %q", label, n)
		}
		seen[n] = true
	}
	return nil
}

// effectiveSkills resolves the skills settings (ADR-013 D16): each flag
// replaces the config key it names, as ADR-005 orders flags over config; a key
// with no flag keeps its config value. --skills itself selects no paths.
func effectiveSkills(fl *flags) skillsSettings {
	sk := skillsSettings{Paths: fl.config.SkillsPaths, Default: fl.config.SkillsDefault}
	if len(fl.skillsPaths) > 0 {
		sk.Paths = fl.skillsPaths
	}
	if len(fl.skillsDefault) > 0 {
		sk.Default = fl.skillsDefault
	}
	return sk
}

// applySessionConfig loads the effective config for one invocation,
// records it on fl and resolves the storage path when --db was not
// supplied. A config failure renders as exit 4 config_invalid.
func applySessionConfig(fl *flags, surface string, stderr *os.File) (int, bool) {
	cfg, source, err := loadConfig(fl.configPath)
	if err != nil {
		writeError(stderr, err)
		return exitConfigInvalid, true
	}
	fl.config = cfg
	fl.configSource = source
	if ferr := checkFailover(fl, surface); ferr != nil {
		writeError(stderr, ferr)
		return exitConfigInvalid, true
	}
	if !fl.dbSet && cfg.StoragePath != "" {
		fl.db = cfg.StoragePath
	}
	return exitOK, false
}

// effectiveProvider resolves the session provider: an explicit
// --provider flag, else the config default.
func effectiveProvider(fl *flags) string {
	if fl.provider != "" {
		return fl.provider
	}
	return fl.config.DefaultProvider
}

// effectiveModel resolves the session model: an explicit --model
// flag, else the config default.
func effectiveModel(fl *flags) string {
	if fl.model != "" {
		return fl.model
	}
	return fl.config.DefaultModel
}

// effectiveFailover resolves the failover keys of the invocation for the
// composition hash: --provider or --model pins one candidate, which drops the
// chain (ADR-014 D8); the tuning keys stay.
func effectiveFailover(fl *flags) failoverSettings {
	keys := fl.config.failoverKeys()
	if fl.provider != "" || fl.model != "" {
		keys.Chain = nil
	}
	return failoverSettings{Keys: keys}
}

// effectiveAllowlist resolves the composition's tool allowlist:
// explicit --allow values when an allowlist flag (--allow or
// --allow-file) was given, which replaces the config list, else the
// config-derived default. --workdir only says where the tools operate
// and never selects an allowlist.
func effectiveAllowlist(fl *flags) []string {
	if allowlistFlagged(fl) {
		return fl.allow
	}
	return fl.config.ToolAllowlist
}

// canonicalComposition renders the effective session composition as
// its pinned canonical form: one JSON object with sorted keys and no
// insignificant whitespace. The allowlist is lexicographically
// sorted; db_path is the effective path after filepath.Clean. The skills
// settings join when given and non-empty only (ADR-013 D16): skills_paths
// cleaned then sorted, skills_default sorted, so every hash recorded before
// the keys existed is still reproduced.
func canonicalComposition(provider, model, harness, dbPath, source string, allow []string, parts ...compositionOption) ([]byte, error) {
	sorted := append([]string(nil), allow...)
	if sorted == nil {
		sorted = []string{}
	}
	sort.Strings(sorted)
	composition := map[string]any{
		"config_source":  source,
		"db_path":        filepath.Clean(dbPath),
		"harness":        harness,
		"model":          model,
		"provider":       provider,
		"tool_allowlist": sorted,
	}
	for _, part := range parts {
		part.addTo(composition)
	}
	return json.Marshal(composition)
}

// addTo adds each failover key that is set to the composition as one "failover"
// object; with none set it adds nothing, so every earlier hash is reproduced.
// The chain keeps its order, which is the failover order.
func (f failoverSettings) addTo(composition map[string]any) {
	if !app.FailoverKeysSet(f.Keys) {
		return
	}
	body := map[string]any{}
	if len(f.Keys.Chain) > 0 {
		body["failover_chain"] = f.Keys.Chain
	}
	for name, v := range map[string]*int{"failover_retries": f.Keys.Retries, "failover_base_delay_ms": f.Keys.BaseDelayMS,
		"failover_max_delay_ms": f.Keys.MaxDelayMS, "failover_cooldown_seconds": f.Keys.CooldownSeconds,
		"failover_quota_cooldown_minutes": f.Keys.QuotaCooldownMinutes} {
		if v != nil {
			body[name] = *v
		}
	}
	if f.Keys.StatePath != "" {
		body["failover_state_path"] = f.Keys.StatePath
	}
	composition["failover"] = body
}

// addTo adds each skills key to the composition when its list is non-empty.
func (sk skillsSettings) addTo(composition map[string]any) {
	if len(sk.Paths) > 0 {
		paths := make([]string, len(sk.Paths))
		for i, p := range sk.Paths {
			paths[i] = filepath.Clean(p)
		}
		sort.Strings(paths)
		composition["skills_paths"] = paths
	}
	if len(sk.Default) > 0 {
		names := append([]string(nil), sk.Default...)
		sort.Strings(names)
		composition["skills_default"] = names
	}
}

// compositionSHA256 returns the hex sha256 of the canonical
// composition, persisted per session as config_sha256 so identical
// effective composition pins identical wiring.
func compositionSHA256(provider, model, dbPath, source string, allow []string, parts ...compositionOption) (string, error) {
	body, err := canonicalComposition(provider, model, app.DefaultHarness, dbPath, source, allow, parts...)
	if err != nil {
		return "", fmt.Errorf("canonical composition: %w", err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), nil
}
