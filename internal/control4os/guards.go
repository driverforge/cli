package control4os

import (
	"slices"

	"github.com/yuin/gopher-lua/ast"
)

// checkGuards returns methods guaranteed present when an expression evaluates
// to the requested truth value. Short-circuit or and and require opposite
// truth values before both their operands can narrow the enclosing scope.
func checkGuards(expr ast.Expr, truth bool, guards []string) []string {
	if method := c4Member(expr); method != "" && truth {
		return append(slices.Clone(guards), method)
	}
	switch node := expr.(type) {
	case *ast.UnaryNotOpExpr:
		return checkGuards(node.Expr, !truth, guards)
	case *ast.LogicalOpExpr:
		if (node.Operator == "and") == truth {
			return checkGuards(node.Rhs, truth, checkGuards(node.Lhs, truth, guards))
		}
	case *ast.RelationalOpExpr:
		if method := comparedMember(node, truth); method != "" {
			return append(slices.Clone(guards), method)
		}
	}
	return guards
}

func comparedMember(expr *ast.RelationalOpExpr, truth bool) string {
	if expr.Operator != "==" && expr.Operator != "~=" {
		return ""
	}
	eq := (expr.Operator == "==") == truth
	if method := comparison(expr.Lhs, expr.Rhs, eq); method != "" {
		return method
	}
	return comparison(expr.Rhs, expr.Lhs, eq)
}

func comparison(value, test ast.Expr, eq bool) string {
	if _, isNil := test.(*ast.NilExpr); isNil && !eq {
		return c4Member(value)
	}
	if text, ok := test.(*ast.StringExpr); eq && ok && text.Value == "function" {
		if call, ok := value.(*ast.FuncCallExpr); ok && isIdent(call.Func, "type") && len(call.Args) == 1 {
			return c4Member(call.Args[0])
		}
	}
	return ""
}
