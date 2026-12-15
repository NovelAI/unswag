package resolve

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// evalConsts type-checks only the const declarations of p, with every import
// replaced by an empty package, and groups constants by their named type.
// Errors are ignored: constants that depend on other packages simply do not
// evaluate, and everything else still does.
func evalConsts(fset *token.FileSet, p *Package) map[string][]Const {
	var files []*ast.File
	hasConst := false
	for _, f := range p.Files {
		nf := &ast.File{Name: f.AST.Name, Imports: f.AST.Imports, FileStart: f.AST.FileStart, FileEnd: f.AST.FileEnd, Package: f.AST.Package}
		for _, d := range f.AST.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			switch gd.Tok {
			case token.CONST:
				hasConst = true
				nf.Decls = append(nf.Decls, gd)
			case token.TYPE, token.IMPORT:
				nf.Decls = append(nf.Decls, gd)
			}
		}
		files = append(files, nf)
	}
	out := map[string][]Const{}
	if !hasConst {
		return out
	}
	conf := types.Config{
		Importer:         emptyImporter{},
		Error:            func(error) {},
		IgnoreFuncBodies: true,
		FakeImportC:      true,
	}
	info := &types.Info{Defs: map[*ast.Ident]types.Object{}}
	_, _ = conf.Check(p.Path, fset, files, info)
	type entry struct {
		c   Const
		pos token.Pos
	}
	byType := map[string][]entry{}
	for id, obj := range info.Defs {
		c, ok := obj.(*types.Const)
		if !ok || c.Parent() != c.Pkg().Scope() || id.Name == "_" {
			continue
		}
		named, ok := types.Unalias(c.Type()).(*types.Named) // const B Alias = ...
		if !ok || named.Obj().Pkg() != c.Pkg() {
			continue
		}
		v := constValue(c.Val())
		if v == nil {
			continue
		}
		tn := named.Obj().Name()
		byType[tn] = append(byType[tn], entry{Const{Name: id.Name, Value: v}, id.Pos()})
	}
	for tn, es := range byType {
		// Files are parsed concurrently, so token.Pos order is not source
		// order. Sort by (file name, offset).
		sortEntries(fset, es, func(e entry) token.Pos { return e.pos })
		cs := make([]Const, len(es))
		for i, e := range es {
			cs[i] = e.c
		}
		out[tn] = cs
	}
	return out
}

func sortEntries[E any](fset *token.FileSet, es []E, pos func(E) token.Pos) {
	type key struct {
		file   string
		offset int
	}
	keys := make(map[token.Pos]key, len(es))
	for _, e := range es {
		p := fset.Position(pos(e))
		keys[pos(e)] = key{p.Filename, p.Offset}
	}
	sort.SliceStable(es, func(i, j int) bool {
		a, b := keys[pos(es[i])], keys[pos(es[j])]
		if a.file != b.file {
			return a.file < b.file
		}
		return a.offset < b.offset
	})
}

func constValue(v constant.Value) any {
	switch v.Kind() {
	case constant.String:
		return constant.StringVal(v)
	case constant.Int:
		if i, ok := constant.Int64Val(v); ok {
			return i
		}
		if u, ok := constant.Uint64Val(v); ok {
			return u // above MaxInt64, from a uint64 type
		}
	case constant.Float:
		f, _ := constant.Float64Val(v)
		return f
	case constant.Bool:
		return constant.BoolVal(v)
	}
	return nil
}

type emptyImporter struct{}

func (emptyImporter) Import(path string) (*types.Package, error) {
	name := path[strings.LastIndexByte(path, '/')+1:]
	pkg := types.NewPackage(path, name)
	pkg.MarkComplete()
	return pkg, nil
}
