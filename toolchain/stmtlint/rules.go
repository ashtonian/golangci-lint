package stmtlint

import (
	"fmt"
	"reflect"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
)

// Rules selects the statement rules to enforce. The analyzers for the selected rules share
// one planner, which plans their fixes together: a rule that is off is neither reported nor
// rewritten as part of another rule's fix.
type Rules struct {
	HeaderInit bool
	CondCall   bool
	ReturnExpr bool
	ReturnVar  bool
}

// AllRules selects every rule.
func AllRules() Rules {
	rules := Rules{HeaderInit: true, CondCall: true, ReturnExpr: true, ReturnVar: true}
	return rules
}

// Disable turns off the rule the analyzer of the given name enforces.
func (r *Rules) Disable(name string) error {
	switch name {
	case headerInitName:
		r.HeaderInit = false
	case condCallName:
		r.CondCall = false
	case returnExprName:
		r.ReturnExpr = false
	case returnVarName:
		r.ReturnVar = false
	default:
		err := fmt.Errorf("disabling rule %q: no such rule; the rules are %s, %s, %s and %s",
			name, headerInitName, condCallName, returnExprName, returnVarName)
		return err
	}
	return nil
}

func (r Rules) enabled(which rule) bool {
	switch which {
	case ruleHeaderInit:
		return r.HeaderInit
	case ruleCondCall:
		return r.CondCall
	case ruleReturnExpr:
		return r.ReturnExpr
	case ruleReturnVar:
		return r.ReturnVar
	}
	return false
}

// Analyzers returns an analyzer for each selected rule. Run them together: each one reports
// its rule's findings from the plan they share.
func Analyzers(rules Rules) []*analysis.Analyzer {
	planner := newPlanner(rules)
	var analyzers []*analysis.Analyzer
	for which := range ruleCount {
		if !rules.enabled(which) {
			continue
		}
		reporter := newReporter(planner, which)
		analyzers = append(analyzers, reporter)
	}
	return analyzers
}

type rule int

const (
	ruleHeaderInit rule = iota
	ruleCondCall
	ruleReturnExpr
	ruleReturnVar
	ruleCount
)

const (
	headerInitName = "headerinit"
	condCallName   = "condcall"
	returnExprName = "returnexpr"
	returnVarName  = "returnvar"
	plannerName    = "stmtlintplan"

	docURL = "https://github.com/ashtonian/golangci-lint/tree/main/toolchain/stmtlint"

	headerInitDoc = "report init clauses in if and switch headers\n\n" +
		"Assign on its own line before the statement, so the header only branches: " +
		"`n, err := strconv.Atoi(s)`, then `if err != nil`. A for loop's init clause and a " +
		"type switch's binding (switch v := x.(type)) are exempt."
	condCallDoc = "report calls in if conditions and switch tags\n\n" +
		"A condition may call a predicate (a function returning bool), len, cap or a " +
		"conversion directly. Assign any other call's result, or a channel receive, to a " +
		"variable on its own line first: `elapsed := time.Since(start)`, then " +
		"`if elapsed > timeout`."
	returnExprDoc = "report returned operands that are not already named\n\n" +
		"Assign a constructed value, call result, conversion or computed value to a named " +
		"variable on its own line, then return the variable. A name, a field read, the " +
		"variable a name points to (*p), a basic literal, nil or an empty composite literal " +
		"(T{}) is returned directly."
	returnVarDoc = "report variables declared only to return an existing value\n\n" +
		"Return a name, a field read, the variable a name points to (*p), a constant, nil, a " +
		"literal or an empty composite literal (T{}) directly: `return nil, ErrNotFound`, " +
		"not `err := ErrNotFound`, then `return nil, err`."
	plannerDoc = "plan the stmtlint fixes together\n\n" +
		"Plans every selected rule's fixes for a package in one pass, so fixes that declare " +
		"or assign the same variable are combined into one fix instead of colliding."
)

func (which rule) name() string {
	switch which {
	case ruleHeaderInit:
		return headerInitName
	case ruleCondCall:
		return condCallName
	case ruleReturnExpr:
		return returnExprName
	case ruleReturnVar:
		return returnVarName
	}
	return ""
}

func (which rule) doc() string {
	switch which {
	case ruleHeaderInit:
		return headerInitDoc
	case ruleCondCall:
		return condCallDoc
	case ruleReturnExpr:
		return returnExprDoc
	case ruleReturnVar:
		return returnVarDoc
	}
	return ""
}

// newReporter is the analyzer for one rule: it reports the rule's findings from the plan.
func newReporter(planner *analysis.Analyzer, which rule) *analysis.Analyzer {
	run := func(pass *analysis.Pass) (any, error) {
		planned := pass.ResultOf[planner].(*plan)
		for _, diag := range planned.diagnostics[which] {
			pass.Report(diag)
		}
		return nil, nil
	}
	reporter := &analysis.Analyzer{
		Name:     which.name(),
		Doc:      which.doc(),
		URL:      docURL,
		Requires: []*analysis.Analyzer{planner},
		Run:      run,
	}
	return reporter
}

// newPlanner is the analyzer that finds every selected rule's findings and plans their
// fixes; its result is a *plan.
func newPlanner(rules Rules) *analysis.Analyzer {
	run := func(pass *analysis.Pass) (any, error) {
		planned := planPackage(pass, rules)
		return planned, nil
	}
	planner := &analysis.Analyzer{
		Name:       plannerName,
		Doc:        plannerDoc,
		URL:        docURL,
		Requires:   []*analysis.Analyzer{inspect.Analyzer},
		ResultType: reflect.TypeFor[*plan](),
		Run:        run,
	}
	return planner
}
