package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/FinleyGe/delta-mux/internal/completion"
	"github.com/FinleyGe/delta-mux/internal/config"
)

const completionSyncHint = "Update internal/completion/completion.go per .agents/skills/cli-completion-sync/SKILL.md."

// expectedCLIAliases maps command aliases accepted in run() to their canonical command name.
var expectedCLIAliases = map[string]string{
	"list":     "ls",
	"sessions": "session",
}

// expectedSessionAliases maps subcommand aliases accepted in cmdSession() to their canonical subcommand name.
var expectedSessionAliases = map[string]string{
	"ls": "list",
}

func parseMainAST(t *testing.T) *ast.File {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	if err != nil {
		t.Fatalf("parse main.go: %v", err)
	}
	return file
}

func findFuncDecl(t *testing.T, file *ast.File, name string) *ast.FuncDecl {
	t.Helper()
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == name {
			return fn
		}
	}
	t.Fatalf("function %s not found in main.go", name)
	return nil
}

func stringLitValue(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

func isArgsZero(expr ast.Expr) bool {
	idx, ok := expr.(*ast.IndexExpr)
	if !ok {
		return false
	}
	id, ok := idx.X.(*ast.Ident)
	if !ok || id.Name != "args" {
		return false
	}
	lit, ok := idx.Index.(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == "0"
}

func isIdentNamed(expr ast.Expr, name string) bool {
	id, ok := expr.(*ast.Ident)
	return ok && id.Name == name
}

func isSliceFrom(expr ast.Expr, n int) bool {
	sl, ok := expr.(*ast.SliceExpr)
	if !ok || sl.Low == nil {
		return false
	}
	lit, ok := sl.Low.(*ast.BasicLit)
	return ok && lit.Kind == token.INT && lit.Value == strconv.Itoa(n)
}

func funcMatchesArgsZeroLiteral(fn *ast.FuncDecl, literal string) bool {
	if fn == nil || fn.Body == nil {
		return false
	}
	matched := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if matched {
			return false
		}
		switch node := n.(type) {
		case *ast.BinaryExpr:
			if node.Op != token.EQL {
				return true
			}
			if isArgsZero(node.X) {
				if val, ok := stringLitValue(node.Y); ok && val == literal {
					matched = true
					return false
				}
			} else if isArgsZero(node.Y) {
				if val, ok := stringLitValue(node.X); ok && val == literal {
					matched = true
					return false
				}
			}
		case *ast.SwitchStmt:
			if !isArgsZero(node.Tag) {
				return true
			}
			for _, stmt := range node.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					if val, ok := stringLitValue(expr); ok && val == literal {
						matched = true
						return false
					}
				}
			}
		}
		return true
	})
	return matched
}

func extractRunCommands(t *testing.T, file *ast.File) (visible map[string]bool, aliases map[string]bool) {
	t.Helper()
	fn := findFuncDecl(t, file, "run")

	visible = make(map[string]bool)
	aliases = make(map[string]bool)
	foundSwitch := false

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok || !isArgsZero(sw.Tag) {
			return true
		}
		foundSwitch = true
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			for _, expr := range cc.List {
				cmd, ok := stringLitValue(expr)
				if !ok {
					continue
				}
				// Internal plumbing (__complete*) and flag aliases (-h, --help, -v, --version)
				// are intentionally omitted from visible root command completions.
				if strings.HasPrefix(cmd, "__") || strings.HasPrefix(cmd, "-") {
					continue
				}
				if _, isAlias := expectedCLIAliases[cmd]; isAlias {
					aliases[cmd] = true
					continue
				}
				visible[cmd] = true
			}
		}
		return false
	})

	if !foundSwitch {
		t.Fatal("could not find `switch args[0]` in run() in main.go")
	}
	return visible, aliases
}

func extractConfigSubcommands(t *testing.T, file *ast.File) map[string]bool {
	t.Helper()
	fn := findFuncDecl(t, file, "cmdConfig")
	subs := make(map[string]bool)

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BinaryExpr:
			if node.Op != token.EQL {
				return true
			}
			if isArgsZero(node.X) {
				if sub, ok := stringLitValue(node.Y); ok {
					subs[sub] = true
				}
			} else if isArgsZero(node.Y) {
				if sub, ok := stringLitValue(node.X); ok {
					subs[sub] = true
				}
			}
		case *ast.SwitchStmt:
			if !isArgsZero(node.Tag) {
				return true
			}
			for _, stmt := range node.Body.List {
				cc, ok := stmt.(*ast.CaseClause)
				if !ok {
					continue
				}
				for _, expr := range cc.List {
					if sub, ok := stringLitValue(expr); ok && !strings.HasPrefix(sub, "-") {
						subs[sub] = true
					}
				}
			}
		}
		return true
	})

	if len(subs) == 0 {
		t.Fatal("could not extract any config subcommands from cmdConfig() in main.go")
	}
	return subs
}

func extractSessionSubcommands(t *testing.T, file *ast.File) (visible map[string]bool, aliases map[string]bool) {
	t.Helper()
	fn := findFuncDecl(t, file, "cmdSession")

	visible = make(map[string]bool)
	aliases = make(map[string]bool)
	foundSwitch := false

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok || !isArgsZero(sw.Tag) {
			return true
		}
		foundSwitch = true
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			for _, expr := range cc.List {
				sub, ok := stringLitValue(expr)
				if !ok || strings.HasPrefix(sub, "-") {
					continue
				}
				if _, isAlias := expectedSessionAliases[sub]; isAlias {
					aliases[sub] = true
					continue
				}
				visible[sub] = true
			}
		}
		return false
	})

	if !foundSwitch || len(visible) == 0 {
		t.Fatal("could not extract session subcommands from cmdSession() in main.go")
	}
	return visible, aliases
}

type parsedFlagSet struct {
	cmdPath            string
	flags              map[string]bool
	flagsAfterFirstPos bool
}

func flagNameArgIndex(method string) (int, bool) {
	switch method {
	case "Bool", "String", "Int", "Int64", "Uint", "Uint64", "Float64", "Duration", "Func":
		return 0, true
	case "BoolVar", "StringVar", "IntVar", "Int64Var", "UintVar", "Uint64Var", "Float64Var", "DurationVar", "Var":
		return 1, true
	default:
		return -1, false
	}
}

func extractFlagSets(t *testing.T, file *ast.File) map[string]parsedFlagSet {
	t.Helper()
	result := make(map[string]parsedFlagSet)

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			blk, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}

			// Track FlagSets declared directly in this block so sibling blocks (e.g. in cmdConfig)
			// do not interfere with one another.
			localSets := make(map[string]*parsedFlagSet)
			for _, stmt := range blk.List {
				assign, ok := stmt.(*ast.AssignStmt)
				if !ok || len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
					continue
				}
				lhs, ok := assign.Lhs[0].(*ast.Ident)
				if !ok {
					continue
				}
				call, ok := assign.Rhs[0].(*ast.CallExpr)
				if !ok || len(call.Args) < 1 {
					continue
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "NewFlagSet" {
					continue
				}
				pkgIdent, ok := sel.X.(*ast.Ident)
				if !ok || pkgIdent.Name != "flag" {
					continue
				}
				cmdPath, ok := stringLitValue(call.Args[0])
				if !ok {
					t.Fatalf("flag.NewFlagSet in main.go must use a string literal command name")
				}
				localSets[lhs.Name] = &parsedFlagSet{
					cmdPath: cmdPath,
					flags:   make(map[string]bool),
				}
			}

			if len(localSets) == 0 {
				return true
			}

			ast.Inspect(blk, func(inner ast.Node) bool {
				call, ok := inner.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				recv, ok := sel.X.(*ast.Ident)
				if !ok {
					return true
				}
				pfs, ok := localSets[recv.Name]
				if !ok {
					return true
				}

				if idx, ok := flagNameArgIndex(sel.Sel.Name); ok && len(call.Args) > idx {
					name, ok := stringLitValue(call.Args[idx])
					if !ok {
						t.Fatalf("flag %s.%s for %q must use a string literal name", recv.Name, sel.Sel.Name, pfs.cmdPath)
					}
					pfs.flags[name] = true
					return true
				}

				if sel.Sel.Name == "Parse" && len(call.Args) == 1 {
					tokens := strings.Fields(pfs.cmdPath)
					if len(tokens) > 1 && funcMatchesArgsZeroLiteral(fn, tokens[len(tokens)-1]) {
						// Enclosing function dispatches on args[0] == subcommand (e.g. cmdConfig),
						// so args[1:] skips the subcommand itself; args[2:] skips subcommand + positional.
						if isSliceFrom(call.Args[0], 2) {
							pfs.flagsAfterFirstPos = true
						}
					} else if isSliceFrom(call.Args[0], 1) || isIdentNamed(call.Args[0], "rest") {
						// Dedicated handler (top-level or subcommand already sliced by parent dispatcher),
						// so args[1:] (or `rest` from resolveTargetArg) skips the first positional argument.
						pfs.flagsAfterFirstPos = true
					}
				}
				return true
			})

			for _, pfs := range localSets {
				if _, exists := result[pfs.cmdPath]; exists {
					t.Fatalf("duplicate flag.NewFlagSet(%q) in main.go", pfs.cmdPath)
				}
				result[pfs.cmdPath] = *pfs
			}
			return true
		})
	}

	return result
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func assertStringSetEqual(t *testing.T, label string, want, got map[string]bool) {
	t.Helper()
	var missing, extra []string
	for k := range want {
		if !got[k] {
			missing = append(missing, k)
		}
	}
	for k := range got {
		if !want[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("%s out of sync with completion: missing=%v extra=%v (want=%v got=%v). %s",
			label, missing, extra, sortedKeys(want), sortedKeys(got), completionSyncHint)
	}
}

func collectFlagCandidates(t *testing.T, label string, res completion.Result) map[string]bool {
	t.Helper()
	got := make(map[string]bool)
	for _, c := range res.Candidates {
		if !strings.HasPrefix(c.Value, "--") {
			continue
		}
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("%s flag candidate %q has empty description. %s", label, c.Value, completionSyncHint)
		}
		got[strings.TrimPrefix(c.Value, "--")] = true
	}
	return got
}

func appendTokens(base []string, extra ...string) []string {
	out := make([]string, 0, len(base)+len(extra))
	out = append(out, base...)
	out = append(out, extra...)
	return out
}

func TestCLICompletionRootCommandsParity(t *testing.T) {
	file := parseMainAST(t)
	cliCommands, foundAliases := extractRunCommands(t, file)

	ctx := completion.Context{Config: config.DefaultConfig()}
	res := completion.Complete([]string{""}, ctx)

	compCommands := make(map[string]bool, len(res.Candidates))
	for _, c := range res.Candidates {
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("root command %q has empty completion description. %s", c.Value, completionSyncHint)
		}
		compCommands[c.Value] = true
	}

	assertStringSetEqual(t, "root commands", cliCommands, compCommands)

	// Verify every expected alias exists in run() and completes identically to its canonical command.
	for alias, canonical := range expectedCLIAliases {
		if !foundAliases[alias] {
			t.Errorf("expected alias %q -> %q not found in run() switch in main.go", alias, canonical)
			continue
		}
		for _, probe := range []string{"", "--"} {
			aliasRes := completion.Complete([]string{alias, probe}, ctx)
			canonRes := completion.Complete([]string{canonical, probe}, ctx)
			if !reflect.DeepEqual(aliasRes, canonRes) {
				t.Errorf("alias %q completion for %q (%+v) differs from canonical %q (%+v). %s",
					alias, probe, aliasRes, canonical, canonRes, completionSyncHint)
			}
		}
	}
}

func TestCLICompletionSessionSubcommandsParity(t *testing.T) {
	file := parseMainAST(t)
	cliSubs, foundAliases := extractSessionSubcommands(t, file)

	ctx := completion.Context{Config: config.DefaultConfig()}
	res := completion.Complete([]string{"session", ""}, ctx)

	compSubs := make(map[string]bool, len(res.Candidates))
	for _, c := range res.Candidates {
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("session subcommand %q has empty completion description. %s", c.Value, completionSyncHint)
		}
		compSubs[c.Value] = true
	}

	assertStringSetEqual(t, "session subcommands", cliSubs, compSubs)

	for alias, canonical := range expectedSessionAliases {
		if !foundAliases[alias] {
			t.Errorf("expected session alias %q -> %q not found in cmdSession() switch in main.go", alias, canonical)
			continue
		}
		probes := [][]string{
			{""},
			{"wt_dummy", "--"},
		}
		for _, probe := range probes {
			aliasRes := completion.Complete(appendTokens([]string{"session", alias}, probe...), ctx)
			canonRes := completion.Complete(appendTokens([]string{"session", canonical}, probe...), ctx)
			if !reflect.DeepEqual(aliasRes, canonRes) {
				t.Errorf("session alias %q completion for %v (%+v) differs from canonical %q (%+v). %s",
					alias, probe, aliasRes, canonical, canonRes, completionSyncHint)
			}
		}
	}
}

func TestCLICompletionConfigSubcommandsParity(t *testing.T) {
	file := parseMainAST(t)
	cliSubs := extractConfigSubcommands(t, file)

	ctx := completion.Context{Config: config.DefaultConfig()}
	res := completion.Complete([]string{"config", ""}, ctx)

	compSubs := make(map[string]bool, len(res.Candidates))
	for _, c := range res.Candidates {
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("config subcommand %q has empty completion description. %s", c.Value, completionSyncHint)
		}
		compSubs[c.Value] = true
	}

	assertStringSetEqual(t, "config subcommands", cliSubs, compSubs)
}

func TestCLICompletionShellsParity(t *testing.T) {
	ctx := completion.Context{Config: config.DefaultConfig()}
	res := completion.Complete([]string{"completion", ""}, ctx)

	got := make([]string, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		if strings.TrimSpace(c.Description) == "" {
			t.Errorf("completion shell %q has empty description. %s", c.Value, completionSyncHint)
		}
		got = append(got, c.Value)
	}
	want := completion.SupportedShells()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("completion shell candidates = %v, want %v. %s", got, want, completionSyncHint)
	}
}

func TestCLICompletionFlagsParity(t *testing.T) {
	file := parseMainAST(t)
	cliFlagSets := extractFlagSets(t, file)
	cliRootCommands, _ := extractRunCommands(t, file)
	cliConfigSubs := extractConfigSubcommands(t, file)
	cliSessionSubs, _ := extractSessionSubcommands(t, file)

	ctx := completion.Context{Config: config.DefaultConfig()}

	// 1. Every FlagSet declared in main.go must match completion flags and positional ordering.
	for cmdPath, pfs := range cliFlagSets {
		tokens := strings.Fields(cmdPath)
		label := fmt.Sprintf("command %q", cmdPath)

		var queryArgs []string
		if pfs.flagsAfterFirstPos {
			beforePos := collectFlagCandidates(t, label+" (before positional)", completion.Complete(appendTokens(tokens, "--"), ctx))
			if len(beforePos) > 0 {
				t.Errorf("%s parses flags via args[1:] (after first positional), but completion suggested flags before positional: %v. Set flagsAfterFirstPos: true. %s",
					label, sortedKeys(beforePos), completionSyncHint)
			}
			queryArgs = appendTokens(tokens, "wt_dummy", "--")
		} else {
			queryArgs = appendTokens(tokens, "--")
		}

		gotFlags := collectFlagCandidates(t, label, completion.Complete(queryArgs, ctx))
		assertStringSetEqual(t, label+" flags", pfs.flags, gotFlags)
	}

	// 2. Commands without a FlagSet in main.go must not expose stale flags in completion.
	checkNoFlags := func(cmdPath string) {
		if _, hasFlagSet := cliFlagSets[cmdPath]; hasFlagSet {
			return
		}
		tokens := strings.Fields(cmdPath)
		label := fmt.Sprintf("command %q (no FlagSet)", cmdPath)
		before := collectFlagCandidates(t, label, completion.Complete(appendTokens(tokens, "--"), ctx))
		after := collectFlagCandidates(t, label, completion.Complete(appendTokens(tokens, "wt_dummy", "--"), ctx))
		if len(before) > 0 || len(after) > 0 {
			t.Errorf("%s has no flags in main.go, but completion suggested before=%v after=%v. %s",
				label, sortedKeys(before), sortedKeys(after), completionSyncHint)
		}
	}

	for cmd := range cliRootCommands {
		checkNoFlags(cmd)
	}
	for sub := range cliConfigSubs {
		checkNoFlags("config " + sub)
	}
	for sub := range cliSessionSubs {
		checkNoFlags("session " + sub)
	}
}
