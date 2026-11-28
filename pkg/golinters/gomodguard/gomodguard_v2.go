package gomodguard

import (
	"path/filepath"
	"sync"

	"github.com/Masterminds/semver/v3"
	"github.com/ryancurrah/gomodguard/v2"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/analysis"

	"github.com/golangci/golangci-lint/v2/pkg/config"
	"github.com/golangci/golangci-lint/v2/pkg/goanalysis"
	"github.com/golangci/golangci-lint/v2/pkg/golinters/internal"
	"github.com/golangci/golangci-lint/v2/pkg/lint/linter"
	"github.com/golangci/golangci-lint/v2/pkg/result"
)

const linterNameV2 = "gomodguard_v2"

func NewV2(settings *config.GoModGuardv2Settings) *goanalysis.Linter {
	var issues []*goanalysis.Issue
	var mu sync.Mutex

	processorCfg := &gomodguard.Configuration{}
	if settings != nil {
		processorCfg.LocalReplaceDirectives = settings.LocalReplaceDirectives

		for _, allowed := range settings.Allowed {
			rule := gomodguard.AllowedModule{
				Module:    allowed.Module,
				MatchType: gomodguard.MatchType(allowed.MatchType),
				Version:   nil,
				Matcher:   nil,
			}

			if allowed.Version != "" {
				var err error

				rule.Version, err = semver.NewConstraint(allowed.Version)
				if err != nil {
					internal.LinterLogger.Fatalf("gomodguard: invalid constraint: %v", err)
				}
			}

			processorCfg.Allowed = append(processorCfg.Allowed, rule)
		}

		for _, blocked := range settings.Blocked {
			rule := gomodguard.BlockedModule{
				Module:          blocked.Module,
				MatchType:       gomodguard.MatchType(blocked.MatchType),
				Recommendations: blocked.Recommendations,
				Reason:          blocked.Reason,
			}

			if blocked.Version != "" {
				var err error

				rule.Version, err = semver.NewConstraint(blocked.Version)
				if err != nil {
					internal.LinterLogger.Fatalf("gomodguard: invalid constraint: %v", err)
				}
			}

			processorCfg.Blocked = append(processorCfg.Blocked, rule)
		}
	}

	analyzer := &analysis.Analyzer{
		Name: linterNameV2,
		Doc: "Allow and blocklist linter for direct Go module dependencies. " +
			"This is different from depguard where there are different block " +
			"types for example version constraints and module recommendations.",
		Run: goanalysis.DummyRun,
	}

	lnt := goanalysis.NewLinterFromAnalyzer(analyzer).
		WithModuleFile(false, func(file *modfile.File) error {
			issues = nil
			if err := processorCfg.InitMatchers(); err != nil {
				return err
			}
			for _, r := range file.Replace {
				if r.New.Version == "" && !filepath.IsAbs(r.New.Path) {
					r.New.Path = filepath.Join(filepath.Dir(file.Syntax.Name), r.New.Path)
				}
			}
			processor := &gomodguard.Processor{Config: processorCfg, Modfile: file}
			processor.SetBlockedModules()
			analyzer.Run = func(pass *analysis.Pass) (any, error) {
				gomodguardIssues := processor.ProcessFiles(internal.GetGoFileNames(pass))

				mu.Lock()
				defer mu.Unlock()

				for _, gomodguardIssue := range gomodguardIssues {
					issues = append(issues, goanalysis.NewIssue(&result.Issue{
						FromLinter: linterNameV2,
						Pos:        gomodguardIssue.Position,
						Text:       gomodguardIssue.Reason,
					}, pass))
				}

				return nil, nil
			}
			return nil
		}).
		WithIssuesReporter(func(*linter.Context) []*goanalysis.Issue {
			return issues
		}).
		WithLoadMode(goanalysis.LoadModeSyntax)

	// This option also inspects the target module of local replacements.
	if processorCfg.LocalReplaceDirectives {
		return lnt.WithoutIssuesCache()
	}
	return lnt
}
