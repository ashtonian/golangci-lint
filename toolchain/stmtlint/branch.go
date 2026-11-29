package stmtlint

import (
	"fmt"
	"go/ast"
	"go/token"
	"strings"

	"golang.org/x/tools/go/ast/inspector"
)

// header is the part of an if or switch header the init clause occupies.
type header struct {
	keyword string
	init    ast.Stmt
	// next is where the header continues after the init clause and its semicolon.
	next token.Pos
}

func headerOf(n ast.Node) header {
	var h header
	switch s := n.(type) {
	case *ast.IfStmt:
		h = header{keyword: "if", init: s.Init, next: s.Cond.Pos()}
	case *ast.SwitchStmt:
		next := s.Body.Lbrace
		if s.Tag != nil {
			next = s.Tag.Pos()
		}
		h = header{keyword: "switch", init: s.Init, next: next}
	case *ast.TypeSwitchStmt:
		h = header{keyword: "switch", init: s.Init, next: s.Assign.Pos()}
	}
	return h
}

// conditionOf returns what an if or switch branches on and what that part is called, or nil
// for a type switch, whose guard is a binding rather than a value.
func conditionOf(n ast.Node) (ast.Expr, string) {
	switch s := n.(type) {
	case *ast.IfStmt:
		return s.Cond, "condition"
	case *ast.SwitchStmt:
		return s.Tag, "tag"
	}
	return nil, ""
}

// planBranch plans an if or switch statement: its init clause (headerinit) and the calls
// and receives in its condition (condcall) move onto lines of their own in front of it, in
// the order they run. A condition with a call that runs only sometimes, under && or ||,
// moves whole, so the short-circuit still decides whether the call runs; so does one where a
// function call that stays, a predicate, runs before a call that would move.
func (fp *filePlanner) planBranch(cur inspector.Cursor) {
	stmt := cur.Node()
	h := headerOf(stmt)
	var initFinding *finding
	var all []*finding
	if h.init != nil && fp.rules.HeaderInit {
		message := fmt.Sprintf("init clause in %s header: assign on its own line before the %s", h.keyword, h.keyword)
		initFinding = fp.addFinding(ruleHeaderInit, h.init, message)
		all = append(all, initFinding)
	}
	var works []work
	cond, part := conditionOf(stmt)
	if cond != nil && fp.rules.CondCall {
		works = findWork(fp.info, cond)
	}
	workFindings := make([]*finding, 0, len(works))
	for _, w := range works {
		message := fmt.Sprintf("%s in %s %s: assign it to a variable on its own line before the %s", w.kind, h.keyword, part, h.keyword)
		f := fp.addFinding(ruleCondCall, w.expr, message)
		workFindings = append(workFindings, f)
	}
	all = append(all, workFindings...)
	if len(all) == 0 {
		return
	}
	s, declined := fp.siteOf(cur)
	if declined != "" {
		decline(all, declined)
		return
	}
	d := newDraft()
	var moves []string
	if h.init != nil {
		if initFinding == nil {
			decline(workFindings, declinedInitStays)
			return
		}
		reason := fp.draftInit(d, s, cur, h)
		if reason != "" {
			initFinding.declined = reason
			decline(workFindings, declinedInitFirst)
			return
		}
		moves = append(moves, "the init clause")
	}
	switch {
	case anyConditional(works), outOfOrder(works):
		reason := fp.draftCondition(d, s, cur, cond)
		if reason != "" {
			decline(workFindings, reason)
			break
		}
		moves = append(moves, "the "+part)
	default:
		moved := fp.draftWork(d, s, cur, cond, works, workFindings)
		switch {
		case moved == 1:
			moves = append(moves, "the condition's "+works[0].kind)
		case moved > 1:
			moves = append(moves, "the condition's calls")
		}
	}
	if len(moves) == 0 {
		return
	}
	message := "move " + strings.Join(moves, " and ") + " onto lines of their own before the " + h.keyword
	sp, declined := fp.commit(s, d, message)
	if declined != "" {
		decline(all, declined)
		return
	}
	attach(all, sp)
}
