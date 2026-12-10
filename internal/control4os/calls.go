package control4os

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/initdriver"
	"github.com/yuin/gopher-lua/ast"
	"github.com/yuin/gopher-lua/parse"
)

// Call is a direct statically named DriverWorks host API call.
type Call struct {
	Name    string
	Line    int
	Guarded bool
	Ignored bool
}

// Calls parses Lua without executing it and finds direct calls to C4 methods.
func Calls(source []byte, filename string) ([]Call, error) {
	chunk, err := parse.Parse(bytes.NewReader(source), filename)
	if err != nil {
		return nil, fmt.Errorf("control4 os: parsing Lua: %w", err)
	}
	scan := callScanner{comments: initdriver.InlineCommentLines(source)}
	scan.block(chunk, nil)
	return scan.calls, nil
}

type callScanner struct {
	comments map[int]string
	calls    []Call
}

func (s *callScanner) block(stmts []ast.Stmt, guards []string) {
	for _, stmt := range stmts {
		s.statement(stmt, guards)
	}
}

func (s *callScanner) statement(stmt ast.Stmt, guards []string) {
	switch node := stmt.(type) {
	case *ast.AssignStmt:
		s.expressions(node.Lhs, guards)
		s.expressions(node.Rhs, guards)
	case *ast.LocalAssignStmt:
		s.expressions(node.Exprs, guards)
	case *ast.FuncCallStmt:
		s.expression(node.Expr, guards)
	case *ast.ReturnStmt:
		s.expressions(node.Exprs, guards)
	case *ast.DoBlockStmt:
		s.block(node.Stmts, guards)
	case *ast.WhileStmt:
		s.expression(node.Condition, guards)
		s.block(node.Stmts, checkGuards(node.Condition, true, guards))
	case *ast.RepeatStmt:
		s.block(node.Stmts, guards)
		s.expression(node.Condition, guards)
	case *ast.IfStmt:
		s.expression(node.Condition, guards)
		s.block(node.Then, checkGuards(node.Condition, true, guards))
		s.block(node.Else, checkGuards(node.Condition, false, guards))
	case *ast.NumberForStmt:
		s.expressions([]ast.Expr{node.Init, node.Limit, node.Step}, guards)
		s.block(node.Stmts, guards)
	case *ast.GenericForStmt:
		s.expressions(node.Exprs, guards)
		s.block(node.Stmts, guards)
	case *ast.FuncDefStmt:
		s.expression(node.Name.Receiver, guards)
		s.expression(node.Name.Func, guards)
		s.block(node.Func.Stmts, guards)
	}
}

func (s *callScanner) expressions(exprs []ast.Expr, guards []string) {
	for _, expr := range exprs {
		s.expression(expr, guards)
	}
}

func (s *callScanner) expression(expr ast.Expr, guards []string) {
	switch node := expr.(type) {
	case *ast.FuncCallExpr:
		s.record(node, guards)
		s.expression(node.Receiver, guards)
		s.expression(node.Func, guards)
		s.expressions(node.Args, guards)
	case *ast.AttrGetExpr:
		s.expressions([]ast.Expr{node.Object, node.Key}, guards)
	case *ast.TableExpr:
		for _, field := range node.Fields {
			s.expressions([]ast.Expr{field.Key, field.Value}, guards)
		}
	case *ast.FunctionExpr:
		s.block(node.Stmts, guards)
	case *ast.LogicalOpExpr:
		s.expression(node.Lhs, guards)
		s.expression(node.Rhs, checkGuards(node.Lhs, node.Operator == "and", guards))
	case *ast.RelationalOpExpr:
		s.expressions([]ast.Expr{node.Lhs, node.Rhs}, guards)
	case *ast.StringConcatOpExpr:
		s.expressions([]ast.Expr{node.Lhs, node.Rhs}, guards)
	case *ast.ArithmeticOpExpr:
		s.expressions([]ast.Expr{node.Lhs, node.Rhs}, guards)
	case *ast.UnaryMinusOpExpr:
		s.expression(node.Expr, guards)
	case *ast.UnaryNotOpExpr:
		s.expression(node.Expr, guards)
	case *ast.UnaryLenOpExpr:
		s.expression(node.Expr, guards)
	}
}

func (s *callScanner) record(call *ast.FuncCallExpr, guards []string) {
	method := c4Member(call.Func)
	if isIdent(call.Receiver, "C4") {
		method = call.Method
	}
	if method == "" {
		return
	}
	name := "C4:" + method
	comment := strings.Fields(s.comments[call.Line()])
	ignored := false
	if len(comment) > 0 && comment[0] == "driverforge:ignore-os" {
		ignored = len(comment) == 1 || !strings.HasPrefix(comment[1], "C4:") || comment[1] == name
	}
	s.calls = append(s.calls, Call{Name: name, Line: call.Line(), Guarded: slices.Contains(guards, method), Ignored: ignored})
}

func isIdent(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.IdentExpr)
	return ok && id.Value == name
}

func c4Member(expr ast.Expr) string {
	get, ok := expr.(*ast.AttrGetExpr)
	if !ok || !isIdent(get.Object, "C4") {
		return ""
	}
	name, ok := get.Key.(*ast.StringExpr)
	if !ok {
		return ""
	}
	return name.Value
}
