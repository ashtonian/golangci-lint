// Command precompile type-checks release rules at build time and emits their Go IR.
package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"

	_ "github.com/quasilyte/go-ruleguard/dsl"
	"github.com/quasilyte/go-ruleguard/ruleguard/irconv"
	"github.com/quasilyte/go-ruleguard/ruleguard/irprint"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: precompile rules.go compiled.go")
		os.Exit(2)
	}
	err := compile(os.Args[1], os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func compile(sourcePath, outputPath string) error {
	source, err := os.ReadFile(sourcePath)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, sourcePath, source, parser.ParseComments)
	if err != nil {
		return err
	}
	imp := importer.ForCompiler(fset, "source", nil)
	conf := types.Config{Importer: imp}
	info := &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{},
		Uses:  map[*ast.Ident]types.Object{},
		Defs:  map[*ast.Ident]types.Object{},
	}
	pkg, err := conf.Check("gorules", fset, []*ast.File{file}, info)
	if err != nil {
		return err
	}
	conv := &irconv.Context{Pkg: pkg, Types: info, Fset: fset, Src: source}
	rules, err := irconv.ConvertFile(conv, file)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString(`// Code generated from the release rule file. DO NOT EDIT.
package gocritic

import (
    "github.com/go-critic/go-critic/checkers"
    "github.com/go-critic/go-critic/linter"
    "github.com/quasilyte/go-ruleguard/ruleguard/ir"
)

func buildRuleguard(ctx *linter.Context, info *linter.CheckerInfo) (*linter.Checker, error) {
    compiled := &`)
	irprint.File(&buf, rules)
	key := sha256.Sum256(source)
	fmt.Fprintf(&buf, "\nfiles := checkers.CompiledRuleguardFiles{%#v: compiled}\n", key)
	buf.WriteString("checker, err := files.NewChecker(ctx, info)\nreturn checker, err\n}\n")
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return err
	}
	const generatedFileMode = 0o600
	err = os.WriteFile(outputPath, formatted, generatedFileMode)
	return err
}
