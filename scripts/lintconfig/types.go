package lintconfig

// Config is the part of the golangci-lint configuration the tripwire reads.
type Config struct {
	Linters Linters `yaml:"linters"`
}

// Linters lists the enabled linters and the exclusion rules.
type Linters struct {
	Enable     []string   `yaml:"enable"`
	Exclusions Exclusions `yaml:"exclusions"`
}

// Exclusions holds the exclusion rules in file order.
type Exclusions struct {
	Rules []Rule `yaml:"rules"`
}

// Rule is one exclusion: the file pattern it applies to, the linters it
// names and an optional source or message pattern that narrows it.
type Rule struct {
	Path    string   `yaml:"path"`
	Linters []string `yaml:"linters"`
	Source  string   `yaml:"source"`
	Text    string   `yaml:"text"`
}
