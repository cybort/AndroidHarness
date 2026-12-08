//go:build wazero

package main

import (
	"errors"
	"mvdan.cc/sh/v3/syntax"
	"reflect"
	"strings"
)

// Parse only a bounded literal POSIX subset. No evaluation, expansion, dynamic
// command name, env assignment, here-doc, redirection or background work.
// This is a deterministic approval filter, never the sandbox boundary.
func shellLiteral(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		switch v := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(v.Value, "\\*?[]{}~$`\x00") {
				return "", false
			}
			b.WriteString(v.Value)
		case *syntax.SglQuoted:
			if v.Dollar || strings.ContainsRune(v.Value, 0) {
				return "", false
			}
			b.WriteString(v.Value)
		case *syntax.DblQuoted:
			if v.Dollar {
				return "", false
			}
			for _, p := range v.Parts {
				l, ok := p.(*syntax.Lit)
				if !ok || strings.ContainsAny(l.Value, "\\$`\x00") {
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}
func judgeShell(script string, allow [][]string) error {
	if len(script) == 0 || len(script) > 8192 || len(allow) == 0 {
		return errors.New("shell requires explicit finite argv allowlist and <=8 KiB literal script")
	}
	f, e := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(script), "")
	if e != nil {
		return errors.New("shell syntax not supported")
	}
	n, calls := 0, 0
	var why string
	syntax.Walk(f, func(node syntax.Node) bool {
		if why != "" {
			return false
		}
		if node == nil {
			return true
		}
		n++
		if n > 512 {
			why = "AST node limit"
			return false
		}
		switch x := node.(type) {
		case *syntax.File, *syntax.Comment, *syntax.Word, *syntax.Lit, *syntax.SglQuoted, *syntax.DblQuoted:
		case *syntax.Stmt:
			if x.Background || x.Coprocess || x.Negated || len(x.Redirs) > 0 {
				why = "background/negation/redirection unsupported"
			}
		case *syntax.BinaryCmd:
			if x.Op != syntax.AndStmt && x.Op != syntax.OrStmt && x.Op != syntax.Pipe {
				why = "unsupported compound operator"
			}
		case *syntax.CallExpr:
			calls++
			if calls > 32 || len(x.Assigns) > 0 || len(x.Args) == 0 || len(x.Args) > 64 {
				why = "command/assignment limit"
				break
			}
			args := []string{}
			for _, w := range x.Args {
				v, ok := shellLiteral(w)
				if !ok {
					why = "dynamic shell word"
					break
				}
				args = append(args, v)
			}
			if why != "" {
				break
			}
			switch args[0] {
			case "eval", "source", ".", "exec", "builtin", "command", "trap", "enable", "alias", "hash", "set", "unset", "export", "read", "cd", "ulimit", "umask", "fc":
				why = "dynamic shell builtin unsupported"
				return false
			}
			match := false
			for _, rule := range allow {
				if reflect.DeepEqual(args, rule) {
					match = true
					break
				}
			}
			if !match {
				why = "literal argv not allowlisted"
			}
		default:
			why = "unsupported AST node"
		}
		return why == ""
	})
	if why != "" {
		return errors.New(why)
	}
	if calls == 0 {
		return errors.New("empty shell script")
	}
	return nil
}
