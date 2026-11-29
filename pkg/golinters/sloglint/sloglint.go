package sloglint

import (
	"go/types"
	"strings"

	"go-simpler.org/sloglint"
	"golang.org/x/tools/go/analysis"

	"github.com/golangci/golangci-lint/v2/pkg/config"
	"github.com/golangci/golangci-lint/v2/pkg/goanalysis"
)

func New(settings *config.SloglintSettings) *goanalysis.Linter {
	var opts *sloglint.Options

	if settings != nil {
		opts = &sloglint.Options{
			NoGlobalLogger:           settings.NoGlobal,
			ContextOnly:              settings.Context,
			StaticMessage:            settings.StaticMsg,
			MessageStyle:             settings.MsgStyle,
			NoMixedArguments:         settings.NoMixedArgs,
			KeyValuePairsOnly:        settings.KVOnly,
			AttributesOnly:           settings.AttrOnly,
			ArgumentsOnSeparateLines: settings.ArgsOnSepLines,
			ConstantKeys:             settings.NoRawKeys,
			AllowedKeys:              settings.AllowedKeys,
			ForbiddenKeys:            settings.ForbiddenKeys,
			KeyNamingCase:            settings.KeyNamingCase,
		}

		for _, fn := range settings.CustomFuncs {
			opts.CustomFuncs = append(opts.CustomFuncs, sloglint.Func{
				FullName:     fn.Name,
				MessagePos:   fn.MsgPos,
				ArgumentsPos: fn.ArgsPos,
			})
		}
	}

	analyzer := sloglint.New(opts)
	run := analyzer.Run
	analyzer.Run = func(pass *analysis.Pass) (any, error) {
		checked := *pass
		checked.Report = func(diagnostic analysis.Diagnostic) {
			if !validContextFix(pass, &diagnostic) {
				diagnostic.SuggestedFixes = nil
			}

			pass.Report(diagnostic)
		}

		result, err := run(&checked)
		return result, err
	}

	linter := goanalysis.NewLinterFromAnalyzer(analyzer)
	linter.WithLoadMode(goanalysis.LoadModeTypesInfo)
	return linter
}

// sloglint selects a parameter by its declaration. A blank or shadowed
// parameter can make that identifier unusable at the log call.
func validContextFix(pass *analysis.Pass, diagnostic *analysis.Diagnostic) bool {
	method, contextDiagnostic := strings.CutSuffix(diagnostic.Message, " should be used instead")
	if !contextDiagnostic || !strings.HasSuffix(method, "Context") || len(diagnostic.SuggestedFixes) == 0 {
		return true
	}

	for _, fix := range diagnostic.SuggestedFixes {
		for _, edit := range fix.TextEdits {
			replacement := string(edit.NewText)
			arg, found := strings.CutPrefix(replacement, method+"(")
			if !found {
				continue
			}

			arg, found = strings.CutSuffix(arg, ", ")
			if !found {
				continue
			}

			name, request := strings.CutSuffix(arg, ".Context()")
			scope := pass.Pkg.Scope().Innermost(edit.Pos)
			if scope == nil {
				return false
			}

			_, obj := scope.LookupParent(name, edit.Pos)
			variable, ok := obj.(*types.Var)
			if !ok {
				return false
			}

			expected := "context.Context"
			if request {
				expected = "*net/http.Request"
			}

			typ := types.Unalias(variable.Type())
			if typ.String() != expected {
				return false
			}
		}
	}

	return true
}
