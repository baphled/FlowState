// Package lintconfig reads the repository's golangci-lint configuration so
// a spec can pin the defect linters and their exclusions (PLAN-QUALITY-001 LINT1a).
package lintconfig

import (
	"fmt"
	"io/fs"
	"slices"

	"gopkg.in/yaml.v3"
)

// Load reads the golangci-lint configuration named name under fsys, and only
// that name: a valid fs name cannot escape the filesystem. An unreadable or
// undecodable file returns a wrapped error; sections the types do not
// describe are ignored.
func Load(fsys fs.FS, name string) (Config, error) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return Config{}, fmt.Errorf("read lint config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode lint config: %w", err)
	}
	return cfg, nil
}

// RulesNaming returns, in file order, the exclusion rules that name at least
// one of linters; it returns none when linters is empty.
func (c Config) RulesNaming(linters ...string) []Rule {
	var named []Rule
	for _, rule := range c.Linters.Exclusions.Rules {
		if slices.ContainsFunc(rule.Linters, func(name string) bool { return slices.Contains(linters, name) }) {
			named = append(named, rule)
		}
	}
	return named
}
