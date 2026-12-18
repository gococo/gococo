package toolexec

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gococo/gococo/flow"
)

const (
	flowImportPath  = "github.com/gococo/gococo/flow"
	flowImportAlias = "__gococo_flow"
)

// ShouldInstrumentFlow reports whether pkgPath should receive dynamic execution flow AST hooks.
func ShouldInstrumentFlow(pkgPath string, cfg *ProxyConfig) bool {
	if !cfg.FlowEnabled {
		return false
	}
	// Never instrument gococo's own packages to avoid infinite recursion / import cycles.
	if pkgPath == "github.com/gococo/gococo" || strings.HasPrefix(pkgPath, "github.com/gococo/gococo/") {
		return false
	}
	// Never instrument runtime / internal / stdlib packages unless explicitly matched.
	if len(cfg.FlowPkgPrefixes) == 0 {
		return pkgPath == "main"
	}
	if pkgPath == "main" {
		return true
	}
	for _, prefix := range cfg.FlowPkgPrefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if pkgPath == prefix || strings.HasPrefix(pkgPath, prefix+"/") || strings.HasPrefix(pkgPath, prefix) {
			return true
		}
	}
	return false
}

// InstrumentFileForFlow rewrites a single Go source file to inject:
//   - Enter / defer Exit hooks into FuncDecl (excluding init / _) and FuncLit
//   - X-Test-ID extraction from *http.Request and context.Context (gRPC metadata / traceparent)
//   - CheckError wrappers around explicit non-nil error return expressions
//   - GoWrap around zero-arg `go fn()` / `go func(){...}()` statements
//
// When minFuncLines > 0, functions whose body spans fewer than minFuncLines lines are skipped
// to filter out noisy tiny getters/helpers (e.g. isAlpha, BeginTs).
// It returns the rewritten file path, package name, collected FuncMeta entries, and whether modified.
func InstrumentFileForFlow(origPath, pkgPath, outDir string, minFuncLines int) (string, string, []flow.FuncMeta, bool, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, origPath, nil, parser.ParseComments)
	if err != nil {
		return origPath, "", nil, false, err
	}

	pkgName := file.Name.Name
	// Skip CGO files (importing "C") to avoid breaking cgo glue code.
	if importsPackage(file, "C") != "" {
		return origPath, pkgName, nil, false, nil
	}
	netHTTPIdent := importsPackage(file, "net/http")
	ctxIdent := importsPackage(file, "context")

	var metas []flow.FuncMeta
	modified := false
	litCounter := 0

	// Pass 1: instrument FuncDecl and FuncLit bodies (Enter/Exit + CheckError + TestID).
	ast.Inspect(file, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			if fn.Body == nil || fn.Name == nil {
				return true
			}
			name := fn.Name.Name
			if name == "init" || name == "_" || hasUnsafeDirective(fn.Doc) {
				return true
			}
			if minFuncLines > 0 && bodyLineCount(fset, fn.Body) < minFuncLines {
				return true
			}
			recv := formatReceiver(fn.Recv)
			pos := fset.Position(fn.Pos())
			id := flow.HashFuncID(pkgPath, recv, name, pos.Line)
			metas = append(metas, flow.FuncMeta{
				ID:       id,
				Pkg:      pkgPath,
				Receiver: recv,
				Name:     name,
				File:     filepath.Base(origPath),
				Line:     pos.Line,
			})
			injectEnterExit(fn.Body, id)
			if netHTTPIdent != "" {
				if reqParam := findHTTPRequestParam(fn.Type, netHTTPIdent); reqParam != "" {
					injectTestIDProbe(fn.Body, reqParam)
				} else if ctxIdent != "" {
					if ctxParam := findContextParam(fn.Type, ctxIdent); ctxParam != "" {
						injectContextTestIDProbe(fn.Body, ctxParam)
					}
				}
			} else if ctxIdent != "" {
				if ctxParam := findContextParam(fn.Type, ctxIdent); ctxParam != "" {
					injectContextTestIDProbe(fn.Body, ctxParam)
				}
			}
			if returnsTrailingError(fn.Type) {
				injectErrorChecks(fn.Body, id, countResults(fn.Type))
			}
			modified = true

		case *ast.FuncLit:
			if fn.Body == nil {
				return true
			}
			if minFuncLines > 0 && bodyLineCount(fset, fn.Body) < minFuncLines {
				return true
			}
			litCounter++
			pos := fset.Position(fn.Pos())
			name := fmt.Sprintf("func$%d", litCounter)
			id := flow.HashFuncID(pkgPath, "", name, pos.Line)
			metas = append(metas, flow.FuncMeta{
				ID:   id,
				Pkg:  pkgPath,
				Name: name,
				File: filepath.Base(origPath),
				Line: pos.Line,
			})
			injectEnterExit(fn.Body, id)
			if netHTTPIdent != "" {
				if reqParam := findHTTPRequestParam(fn.Type, netHTTPIdent); reqParam != "" {
					injectTestIDProbe(fn.Body, reqParam)
				} else if ctxIdent != "" {
					if ctxParam := findContextParam(fn.Type, ctxIdent); ctxParam != "" {
						injectContextTestIDProbe(fn.Body, ctxParam)
					}
				}
			} else if ctxIdent != "" {
				if ctxParam := findContextParam(fn.Type, ctxIdent); ctxParam != "" {
					injectContextTestIDProbe(fn.Body, ctxParam)
				}
			}
			if returnsTrailingError(fn.Type) {
				injectErrorChecks(fn.Body, id, countResults(fn.Type))
			}
			modified = true
		}
		return true
	})

	// Pass 2: wrap zero-arg GoStmt calls with GoWrap so parentFuncID & TestID propagate
	// without double-instrumenting the synthetic wrapper closure.
	ast.Inspect(file, func(n ast.Node) bool {
		goStmt, ok := n.(*ast.GoStmt)
		if !ok || goStmt.Call == nil || len(goStmt.Call.Args) != 0 {
			return true
		}
		origCall := goStmt.Call
		wrappedLit := &ast.FuncLit{
			Type: &ast.FuncType{Params: &ast.FieldList{}},
			Body: &ast.BlockStmt{
				List: []ast.Stmt{
					&ast.ExprStmt{X: origCall},
				},
			},
		}
		goStmt.Call = &ast.CallExpr{
			Fun: &ast.CallExpr{
				Fun: &ast.SelectorExpr{
					X:   ast.NewIdent(flowImportAlias),
					Sel: ast.NewIdent("GoWrap"),
				},
				Args: []ast.Expr{wrappedLit},
			},
		}
		modified = true
		return false
	})

	if !modified {
		return origPath, pkgName, nil, false, nil
	}

	ensureFlowImport(file)

	var buf bytes.Buffer
	// Preserve original filename and line numbers for stack traces and coverage.
	fmt.Fprintf(&buf, "//line %s:1\n", origPath)
	if err := format.Node(&buf, fset, file); err != nil {
		return origPath, pkgName, nil, false, fmt.Errorf("failed to format instrumented file %s: %w", origPath, err)
	}

	outPath := filepath.Join(outDir, "inst_"+filepath.Base(origPath))
	if err := os.WriteFile(outPath, buf.Bytes(), 0644); err != nil {
		return origPath, pkgName, nil, false, err
	}
	return outPath, pkgName, metas, true, nil
}

// WriteFlowMetaFile generates a synthetic Go file in pkgName that registers all collected
// FuncMeta entries into the flow runtime during package init().
func WriteFlowMetaFile(pkgName string, metas []flow.FuncMeta, outDir string) (string, error) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "// Code generated by gococo-toolexec. DO NOT EDIT.\n")
	fmt.Fprintf(&buf, "package %s\n\n", pkgName)
	fmt.Fprintf(&buf, "import %s %q\n\n", flowImportAlias, flowImportPath)
	fmt.Fprintf(&buf, "func init() {\n")
	fmt.Fprintf(&buf, "\t%s.RegisterFuncs([]%s.FuncMeta{\n", flowImportAlias, flowImportAlias)
	for _, m := range metas {
		fmt.Fprintf(&buf, "\t\t{ID: %d, Pkg: %q, Receiver: %q, Name: %q, File: %q, Line: %d},\n",
			m.ID, m.Pkg, m.Receiver, m.Name, m.File, m.Line)
	}
	fmt.Fprintf(&buf, "\t})\n")
	fmt.Fprintf(&buf, "}\n")

	outPath := filepath.Join(outDir, "__gococo_flow_meta.go")
	if err := os.WriteFile(outPath, buf.Bytes(), 0644); err != nil {
		return "", err
	}
	return outPath, nil
}

func injectEnterExit(body *ast.BlockStmt, funcID uint32) {
	idLit := &ast.BasicLit{Kind: token.INT, Value: strconv.FormatUint(uint64(funcID), 10)}
	tsIdent := ast.NewIdent("__gococo_ts")

	enterStmt := &ast.AssignStmt{
		Lhs: []ast.Expr{tsIdent},
		Tok: token.DEFINE,
		Rhs: []ast.Expr{
			&ast.CallExpr{
				Fun: &ast.SelectorExpr{
					X:   ast.NewIdent(flowImportAlias),
					Sel: ast.NewIdent("Enter"),
				},
				Args: []ast.Expr{idLit},
			},
		},
	}

	exitStmt := &ast.DeferStmt{
		Call: &ast.CallExpr{
			Fun: &ast.SelectorExpr{
				X:   ast.NewIdent(flowImportAlias),
				Sel: ast.NewIdent("Exit"),
			},
			Args: []ast.Expr{
				&ast.BasicLit{Kind: token.INT, Value: strconv.FormatUint(uint64(funcID), 10)},
				ast.NewIdent("__gococo_ts"),
			},
		},
	}

	stmts := make([]ast.Stmt, 0, len(body.List)+2)
	stmts = append(stmts, enterStmt, exitStmt)
	stmts = append(stmts, body.List...)
	body.List = stmts
}

// injectErrorChecks wraps the trailing error expression in direct ReturnStmts belonging to
// this function (without descending into nested FuncLits, which have their own signatures).
func injectErrorChecks(body *ast.BlockStmt, funcID uint32, numResults int) {
	var walk func(node ast.Node)
	walk = func(node ast.Node) {
		if node == nil {
			return
		}
		ast.Inspect(node, func(n ast.Node) bool {
			if n == nil {
				return false
			}
			// Do not cross into nested function literals.
			if _, isLit := n.(*ast.FuncLit); isLit {
				return false
			}
			ret, ok := n.(*ast.ReturnStmt)
			if !ok {
				return true
			}
			if len(ret.Results) != numResults || numResults == 0 {
				return true
			}
			lastIdx := len(ret.Results) - 1
			if ident, isIdent := ret.Results[lastIdx].(*ast.Ident); isIdent && ident.Name == "nil" {
				return true
			}
			ret.Results[lastIdx] = &ast.CallExpr{
				Fun: &ast.SelectorExpr{
					X:   ast.NewIdent(flowImportAlias),
					Sel: ast.NewIdent("CheckError"),
				},
				Args: []ast.Expr{
					&ast.BasicLit{Kind: token.INT, Value: strconv.FormatUint(uint64(funcID), 10)},
					ret.Results[lastIdx],
				},
			}
			return true
		})
	}
	walk(body)
}

// importsPackage returns the local identifier used by file to import targetPath
// (e.g. "http" for "net/http", or the explicit alias), or "" if not imported.
func importsPackage(file *ast.File, targetPath string) string {
	quoted := strconv.Quote(targetPath)
	for _, imp := range file.Imports {
		if imp.Path == nil || imp.Path.Value != quoted {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				return ""
			}
			return imp.Name.Name
		}
		parts := strings.Split(targetPath, "/")
		return parts[len(parts)-1]
	}
	return ""
}

// hasUnsafeDirective reports whether a function has compiler directives like //go:nosplit
// that are incompatible with injected Enter/defer Exit calls.
func hasUnsafeDirective(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for _, c := range doc.List {
		t := strings.TrimSpace(c.Text)
		if strings.HasPrefix(t, "//go:nosplit") ||
			strings.HasPrefix(t, "//go:noescape") ||
			strings.HasPrefix(t, "//go:linkname") ||
			strings.HasPrefix(t, "//go:cgo_") {
			return true
		}
	}
	return false
}

// findHTTPRequestParam returns the parameter name if ft has a named parameter of type *<netHTTPIdent>.Request.
func findHTTPRequestParam(ft *ast.FuncType, netHTTPIdent string) string {
	if ft == nil || ft.Params == nil || netHTTPIdent == "" {
		return ""
	}
	for _, field := range ft.Params.List {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		if pkgIdent, ok := sel.X.(*ast.Ident); ok && pkgIdent.Name == netHTTPIdent && sel.Sel.Name == "Request" {
			if len(field.Names) > 0 && field.Names[0].Name != "" && field.Names[0].Name != "_" {
				return field.Names[0].Name
			}
		}
	}
	return ""
}

// injectTestIDProbe prepends X-Test-ID extraction before Enter() so the handler itself,
// its downstream synchronous calls, and its spawned goroutines are all bound to X-Test-ID.
func injectTestIDProbe(body *ast.BlockStmt, reqParam string) {
	probe := &ast.IfStmt{
		Cond: &ast.BinaryExpr{
			X:  ast.NewIdent(reqParam),
			Op: token.NEQ,
			Y:  ast.NewIdent("nil"),
		},
		Body: &ast.BlockStmt{
			List: []ast.Stmt{
				&ast.IfStmt{
					Init: &ast.AssignStmt{
						Lhs: []ast.Expr{ast.NewIdent("__gococo_tid")},
						Tok: token.DEFINE,
						Rhs: []ast.Expr{
							&ast.CallExpr{
								Fun: &ast.SelectorExpr{
									X: &ast.SelectorExpr{
										X:   ast.NewIdent(reqParam),
										Sel: ast.NewIdent("Header"),
									},
									Sel: ast.NewIdent("Get"),
								},
								Args: []ast.Expr{
									&ast.BasicLit{Kind: token.STRING, Value: strconv.Quote("X-Test-ID")},
								},
							},
						},
					},
					Cond: &ast.BinaryExpr{
						X:  ast.NewIdent("__gococo_tid"),
						Op: token.NEQ,
						Y:  &ast.BasicLit{Kind: token.STRING, Value: `""`},
					},
					Body: &ast.BlockStmt{
						List: []ast.Stmt{
							&ast.DeferStmt{
								Call: &ast.CallExpr{
									Fun: &ast.CallExpr{
										Fun: &ast.SelectorExpr{
											X:   ast.NewIdent(flowImportAlias),
											Sel: ast.NewIdent("SetTestID"),
										},
										Args: []ast.Expr{ast.NewIdent("__gococo_tid")},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	stmts := make([]ast.Stmt, 0, len(body.List)+1)
	stmts = append(stmts, probe)
	stmts = append(stmts, body.List...)
	body.List = stmts
}

// bodyLineCount returns the inclusive number of lines spanned by a function body block.
func bodyLineCount(fset *token.FileSet, body *ast.BlockStmt) int {
	if body == nil {
		return 0
	}
	start := fset.Position(body.Lbrace).Line
	end := fset.Position(body.Rbrace).Line
	if end < start {
		return 0
	}
	return end - start + 1
}

// findContextParam returns the parameter name if ft has a named parameter of type <ctxIdent>.Context.
func findContextParam(ft *ast.FuncType, ctxIdent string) string {
	if ft == nil || ft.Params == nil || ctxIdent == "" {
		return ""
	}
	for _, field := range ft.Params.List {
		sel, ok := field.Type.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		if pkgIdent, ok := sel.X.(*ast.Ident); ok && pkgIdent.Name == ctxIdent && sel.Sel.Name == "Context" {
			if len(field.Names) > 0 && field.Names[0].Name != "" && field.Names[0].Name != "_" {
				return field.Names[0].Name
			}
		}
	}
	return ""
}

// injectContextTestIDProbe prepends gRPC/context TestID extraction before Enter().
func injectContextTestIDProbe(body *ast.BlockStmt, ctxParam string) {
	probe := &ast.IfStmt{
		Init: &ast.AssignStmt{
			Lhs: []ast.Expr{ast.NewIdent("__gococo_restore")},
			Tok: token.DEFINE,
			Rhs: []ast.Expr{
				&ast.CallExpr{
					Fun: &ast.SelectorExpr{
						X:   ast.NewIdent(flowImportAlias),
						Sel: ast.NewIdent("BindTestIDFromContext"),
					},
					Args: []ast.Expr{ast.NewIdent(ctxParam)},
				},
			},
		},
		Cond: &ast.BinaryExpr{
			X:  ast.NewIdent("__gococo_restore"),
			Op: token.NEQ,
			Y:  ast.NewIdent("nil"),
		},
		Body: &ast.BlockStmt{
			List: []ast.Stmt{
				&ast.DeferStmt{
					Call: &ast.CallExpr{
						Fun: ast.NewIdent("__gococo_restore"),
					},
				},
			},
		},
	}

	stmts := make([]ast.Stmt, 0, len(body.List)+1)
	stmts = append(stmts, probe)
	stmts = append(stmts, body.List...)
	body.List = stmts
}

func returnsTrailingError(ft *ast.FuncType) bool {
	if ft == nil || ft.Results == nil || len(ft.Results.List) == 0 {
		return false
	}
	lastField := ft.Results.List[len(ft.Results.List)-1]
	ident, ok := lastField.Type.(*ast.Ident)
	return ok && ident.Name == "error"
}

func countResults(ft *ast.FuncType) int {
	if ft == nil || ft.Results == nil {
		return 0
	}
	total := 0
	for _, field := range ft.Results.List {
		if len(field.Names) == 0 {
			total++
		} else {
			total += len(field.Names)
		}
	}
	return total
}

func formatReceiver(recv *ast.FieldList) string {
	if recv == nil || len(recv.List) == 0 {
		return ""
	}
	expr := recv.List[0].Type
	prefix := ""
	if star, ok := expr.(*ast.StarExpr); ok {
		prefix = "*"
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.Ident:
		return prefix + t.Name
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return prefix + id.Name
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return prefix + id.Name
		}
	}
	return ""
}

func ensureFlowImport(file *ast.File) {
	for _, imp := range file.Imports {
		if imp.Path != nil && imp.Path.Value == strconv.Quote(flowImportPath) &&
			imp.Name != nil && imp.Name.Name == flowImportAlias {
			return
		}
	}

	spec := &ast.ImportSpec{
		Name: ast.NewIdent(flowImportAlias),
		Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(flowImportPath)},
	}
	decl := &ast.GenDecl{
		Tok:   token.IMPORT,
		Specs: []ast.Spec{spec},
	}
	file.Decls = append([]ast.Decl{decl}, file.Decls...)
}
