// Package lualint statically analyses driver Lua without running it: which
// globals each file reads and defines, which driver properties it names, and
// which names it mentions at all.
package lualint

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/driverforge/cli/internal/initdriver"
	"github.com/yuin/gopher-lua/ast"
	"github.com/yuin/gopher-lua/parse"
)

// Ref is a name used on a line. Ignored is set when the line carries an inline
// ignore comment for the check that reads it.
type Ref struct {
	Name    string
	Line    int
	Ignored bool
	// Guarded marks a read that only tests the value: `if X then`, `X or
	// default`, `not X`, `X == nil` or `type(X)`. Reading an optional global
	// that way is deliberate.
	Guarded bool
}

// File is what one Lua source file reads, writes and mentions.
type File struct {
	// GlobalReads are reads of names that no enclosing local declares.
	GlobalReads []Ref
	// GlobalWrites are names the file assigns or defines as globals.
	GlobalWrites map[string]bool
	// PropertyRefs are literal property names read from Properties or passed
	// to the C4 property calls.
	PropertyRefs []Ref
	// Mentions holds every string literal, field name and global the file
	// defines, so a driver.xml name can be matched to code that handles it.
	Mentions map[string]bool
	// ProxySends are C4:SendToProxy calls that name their notification with a
	// string literal.
	ProxySends []ProxySend
}

// ProxySend is a C4:SendToProxy call with a literal notification name.
type ProxySend struct {
	Name    string
	Line    int
	Ignored bool
	// Params are the literal keys of a table constructor passed as the
	// parameters. ParamsKnown is false when the parameters aren't a table
	// constructor, or it has a computed or positional entry.
	Params      []string
	ParamsKnown bool
}

const (
	// IgnoreGlobals on a line skips the undefined-global check there; names
	// after it narrow the skip to those globals.
	IgnoreGlobals = "driverforge:ignore-globals"
	// IgnoreXML on a line skips the driver.xml check there.
	IgnoreXML = "driverforge:ignore-xml"
	// IgnoreProxy on a line skips the proxy rule checks there.
	IgnoreProxy = "driverforge:ignore-proxy"
)

var propertyCalls = map[string]bool{"UpdateProperty": true, "UpdatePropertyList": true, "SetPropertyAttribs": true}

// Analyze parses Lua source and walks it with lexical scopes.
func Analyze(source []byte, filename string) (File, error) {
	chunk, err := parse.Parse(bytes.NewReader(source), filename)
	if err != nil {
		return File{}, fmt.Errorf("lualint: parsing Lua: %w", err)
	}
	w := walker{
		comments: initdriver.InlineCommentLines(source),
		file:     File{GlobalWrites: map[string]bool{}, Mentions: map[string]bool{}},
	}
	w.block(chunk)
	return w.file, nil
}

type walker struct {
	comments map[int]string
	scopes   []map[string]bool
	file     File
}

func (w *walker) push(names ...string) {
	scope := make(map[string]bool, len(names))
	for _, name := range names {
		scope[name] = true
	}
	w.scopes = append(w.scopes, scope)
}

func (w *walker) pop() { w.scopes = w.scopes[:len(w.scopes)-1] }

func (w *walker) declare(name string) { w.scopes[len(w.scopes)-1][name] = true }

func (w *walker) local(name string) bool {
	for i := len(w.scopes) - 1; i >= 0; i-- {
		if w.scopes[i][name] {
			return true
		}
	}
	return false
}

func (w *walker) block(stmts []ast.Stmt) {
	w.push()
	w.statements(stmts)
	w.pop()
}

func (w *walker) statements(stmts []ast.Stmt) {
	for _, stmt := range stmts {
		w.statement(stmt)
	}
}

func (w *walker) statement(stmt ast.Stmt) {
	switch node := stmt.(type) {
	case *ast.AssignStmt:
		w.expressions(node.Rhs)
		for _, lhs := range node.Lhs {
			w.assign(lhs)
		}
	case *ast.LocalAssignStmt:
		// gopher-lua parses `local function f` as an assignment, so a function
		// value's own name is in scope inside it: the common recursive case.
		for i, expr := range node.Exprs {
			if _, ok := expr.(*ast.FunctionExpr); ok && i < len(node.Names) {
				w.declare(node.Names[i])
			}
			w.expression(expr)
		}
		for _, name := range node.Names {
			w.declare(name)
		}
	case *ast.FuncCallStmt:
		w.expression(node.Expr)
	case *ast.DoBlockStmt:
		w.block(node.Stmts)
	case *ast.WhileStmt:
		w.test(node.Condition)
		w.block(node.Stmts)
	case *ast.RepeatStmt:
		// The condition can see the body's locals.
		w.push()
		w.statements(node.Stmts)
		w.test(node.Condition)
		w.pop()
	case *ast.IfStmt:
		w.test(node.Condition)
		w.block(node.Then)
		w.block(node.Else)
	case *ast.NumberForStmt:
		w.expressions([]ast.Expr{node.Init, node.Limit, node.Step})
		w.push(node.Name)
		w.statements(node.Stmts)
		w.pop()
	case *ast.GenericForStmt:
		w.expressions(node.Exprs)
		w.push(node.Names...)
		w.statements(node.Stmts)
		w.pop()
	case *ast.FuncDefStmt:
		w.funcDef(node)
	case *ast.ReturnStmt:
		w.expressions(node.Exprs)
	}
}

func (w *walker) funcDef(node *ast.FuncDefStmt) {
	params := node.Func.ParList.Names
	if node.Name.Method != "" {
		w.expression(node.Name.Receiver)
		w.file.Mentions[node.Name.Method] = true
		params = append([]string{"self"}, params...)
	} else {
		w.assign(node.Name.Func)
	}
	w.function(params, node.Func.Stmts)
}

func (w *walker) function(params []string, stmts []ast.Stmt) {
	w.push(params...)
	w.statements(stmts)
	w.pop()
}

// assign records an assignment target: a global when it names no local, or a
// field write, which reads its object.
func (w *walker) assign(target ast.Expr) {
	if id, ok := target.(*ast.IdentExpr); ok {
		if !w.local(id.Value) {
			w.file.GlobalWrites[id.Value] = true
			w.file.Mentions[id.Value] = true
		}
		return
	}
	if name, ok := w.globalTableKey(target); ok {
		w.file.GlobalWrites[name] = true
		w.file.Mentions[name] = true
	}
	w.expression(target)
}

// globalTableKey reports `_G.name` and `_G["name"]`.
func (w *walker) globalTableKey(expr ast.Expr) (string, bool) {
	get, ok := expr.(*ast.AttrGetExpr)
	if !ok || !w.isGlobal(get.Object, "_G") {
		return "", false
	}
	key, ok := get.Key.(*ast.StringExpr)
	if !ok {
		return "", false
	}
	return key.Value, true
}

func (w *walker) isGlobal(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.IdentExpr)
	return ok && id.Value == name && !w.local(name)
}

func (w *walker) expressions(exprs []ast.Expr) {
	for _, expr := range exprs {
		w.expression(expr)
	}
}

func (w *walker) expression(expr ast.Expr) { w.expr(expr, false) }

// test walks an expression whose value is only tested for truth.
func (w *walker) test(expr ast.Expr) { w.expr(expr, true) }

func (w *walker) expr(expr ast.Expr, test bool) {
	switch node := expr.(type) {
	case nil:
	case *ast.IdentExpr:
		if !w.local(node.Value) {
			ref := w.ref(node.Value, node.Line(), IgnoreGlobals)
			ref.Guarded = test
			w.file.GlobalReads = append(w.file.GlobalReads, ref)
		}
	case *ast.StringExpr:
		w.file.Mentions[node.Value] = true
	case *ast.AttrGetExpr:
		if key, ok := node.Key.(*ast.StringExpr); ok && w.isGlobal(node.Object, "Properties") {
			w.file.PropertyRefs = append(w.file.PropertyRefs, w.ref(key.Value, node.Line(), IgnoreXML))
		}
		w.expressions([]ast.Expr{node.Object, node.Key})
	case *ast.TableExpr:
		for _, field := range node.Fields {
			w.expressions([]ast.Expr{field.Key, field.Value})
		}
	case *ast.FuncCallExpr:
		w.call(node)
	case *ast.FunctionExpr:
		w.function(node.ParList.Names, node.Stmts)
	case *ast.LogicalOpExpr:
		// The left operand of and/or is always tested; the right one is the
		// result, so it's a test only when the whole expression is.
		w.test(node.Lhs)
		w.expr(node.Rhs, test)
	case *ast.RelationalOpExpr:
		_, lhsNil := node.Lhs.(*ast.NilExpr)
		_, rhsNil := node.Rhs.(*ast.NilExpr)
		nilCheck := node.Operator == "==" || node.Operator == "~="
		w.expr(node.Lhs, nilCheck && rhsNil)
		w.expr(node.Rhs, nilCheck && lhsNil)
	case *ast.StringConcatOpExpr:
		w.expressions([]ast.Expr{node.Lhs, node.Rhs})
	case *ast.ArithmeticOpExpr:
		w.expressions([]ast.Expr{node.Lhs, node.Rhs})
	case *ast.UnaryMinusOpExpr:
		w.expression(node.Expr)
	case *ast.UnaryNotOpExpr:
		w.test(node.Expr)
	case *ast.UnaryLenOpExpr:
		w.expression(node.Expr)
	}
}

func (w *walker) call(node *ast.FuncCallExpr) {
	if propertyCalls[node.Method] && w.isGlobal(node.Receiver, "C4") && len(node.Args) > 0 {
		if name, ok := node.Args[0].(*ast.StringExpr); ok {
			w.file.PropertyRefs = append(w.file.PropertyRefs, w.ref(name.Value, node.Line(), IgnoreXML))
		}
	}
	if node.Method == "SendToProxy" && w.isGlobal(node.Receiver, "C4") && len(node.Args) > 1 {
		if name, ok := node.Args[1].(*ast.StringExpr); ok {
			send := ProxySend{Name: name.Value, Line: node.Line(), Ignored: w.ref(name.Value, node.Line(), IgnoreProxy).Ignored}
			if len(node.Args) > 2 {
				send.Params, send.ParamsKnown = tableKeys(node.Args[2])
			} else {
				send.ParamsKnown = true
			}
			w.file.ProxySends = append(w.file.ProxySends, send)
		}
	}
	// rawset(_G, "name", value) defines a global.
	if w.isGlobal(node.Func, "rawset") && len(node.Args) > 1 && w.isGlobal(node.Args[0], "_G") {
		if name, ok := node.Args[1].(*ast.StringExpr); ok {
			w.file.GlobalWrites[name.Value] = true
		}
	}
	w.expressions([]ast.Expr{node.Func, node.Receiver})
	if w.isGlobal(node.Func, "type") && len(node.Args) == 1 {
		w.test(node.Args[0])
		return
	}
	w.expressions(node.Args)
}

func (w *walker) ref(name string, line int, directive string) Ref {
	fields := strings.Fields(w.comments[line])
	ignored := len(fields) > 0 && fields[0] == directive
	// Property names can contain spaces, so only global ignores are narrowed.
	if ignored && directive == IgnoreGlobals && len(fields) > 1 {
		ignored = false
		for _, only := range fields[1:] {
			if strings.TrimSuffix(only, ",") == name {
				ignored = true
			}
		}
	}
	return Ref{Name: name, Line: line, Ignored: ignored}
}

// tableKeys returns the string keys of a table constructor, and whether they
// are all of its entries.
func tableKeys(expr ast.Expr) ([]string, bool) {
	table, ok := expr.(*ast.TableExpr)
	if !ok {
		return nil, false
	}
	keys := []string{}
	for _, field := range table.Fields {
		key, ok := field.Key.(*ast.StringExpr)
		if !ok {
			return keys, false
		}
		keys = append(keys, key.Value)
	}
	return keys, true
}
