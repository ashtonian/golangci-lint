// Package golangci registers the stmtlint analyzers as one golangci-lint module plugin,
// stmtlint. golangci-lint's custom build imports this package for its registration alone.
//
// Each diagnostic's text starts with the analyzer that reports it (headerinit, condcall,
// returnexpr, returnvar), and a rule is switched off with the plugin's settings:
//
//	linters:
//	  settings:
//	    custom:
//	      stmtlint:
//	        type: module
//	        settings:
//	          disable: [condcall]
package golangci

import (
	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/ashtonian/golangci-lint/toolchain/stmtlint"
)

// init is how golangci-lint's module plugin API finds a plugin: the custom build imports
// the package and reads the registry init filled.
func init() {
	register.Plugin("stmtlint", newPlugin)
}

// Settings is the plugin's settings block.
type Settings struct {
	// Disable names the rules to switch off, by analyzer name.
	Disable []string `json:"disable"`
}

type plugin struct {
	rules stmtlint.Rules
}

func newPlugin(conf any) (register.LinterPlugin, error) {
	settings, err := register.DecodeSettings[Settings](conf)
	if err != nil {
		return nil, err
	}
	rules := stmtlint.AllRules()
	for _, name := range settings.Disable {
		err = rules.Disable(name)
		if err != nil {
			return nil, err
		}
	}
	p := &plugin{rules: rules}
	return p, nil
}

func (p *plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	analyzers := stmtlint.Analyzers(p.rules)
	return analyzers, nil
}

func (p *plugin) GetLoadMode() string {
	return register.LoadModeTypesInfo
}
