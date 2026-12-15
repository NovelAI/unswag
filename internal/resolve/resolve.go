// Package resolve loads Go packages lazily, by directory, and indexes their
// top-level declarations. It never type-checks a whole program: packages
// are parsed only when a type reference reaches them.
package resolve

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/novelai/slopapi/internal/modload"
)

// ErrNoGoFiles reports a directory whose Go files are all excluded by build
// constraints for the current GOOS and GOARCH.
var ErrNoGoFiles = errors.New("no buildable Go files")

// Package is a parsed package.
type Package struct {
	Path  string // import path
	Name  string
	Files []*File
	Types map[string]*TypeDecl
	// Methods maps a receiver type name to its method names. The value is
	// true when the receiver is a pointer.
	Methods map[string]map[string]bool

	consts     map[string][]Const // keyed by type name
	constsOnce sync.Once
}

// File is a parsed file with its import table.
type File struct {
	Name    string
	AST     *ast.File
	Pkg     *Package
	imports map[string]string // local name -> import path ("" name for unnamed)
	unnamed []string
}

// TypeDecl is a top-level type declaration.
type TypeDecl struct {
	Name string
	Spec *ast.TypeSpec
	Doc  *ast.CommentGroup
	File *File
}

// Pkg returns the declaring package.
func (t *TypeDecl) Pkg() *Package { return t.File.Pkg }

// Const is an enum-like constant of a named type.
type Const struct {
	Name  string
	Value any // string, int64, float64 or bool
}

// Resolver caches packages.
type Resolver struct {
	Fset   *token.FileSet
	Loader *modload.Loader
	Ctx    build.Context

	names nameIndex

	mu     sync.Mutex
	byDir  map[string]*pkgEntry
	byPath map[string]string // import path -> dir
}

type pkgEntry struct {
	once sync.Once
	pkg  *Package
	err  error
}

// New returns a resolver using the loader to locate packages.
func New(l *modload.Loader) *Resolver {
	// build.Default follows GOOS, GOARCH and CGO_ENABLED, like the build.
	ctx := build.Default
	return &Resolver{
		Fset:   token.NewFileSet(),
		Loader: l,
		Ctx:    ctx,
		byDir:  map[string]*pkgEntry{},
		byPath: map[string]string{},
	}
}

// Import loads the package with the given import path.
func (r *Resolver) Import(importPath string) (*Package, error) {
	r.mu.Lock()
	dir, ok := r.byPath[importPath]
	r.mu.Unlock()
	if !ok {
		var err error
		dir, err = r.Loader.Dir(importPath)
		if err != nil {
			return nil, err
		}
		r.mu.Lock()
		r.byPath[importPath] = dir
		r.mu.Unlock()
	}
	return r.loadDir(dir, importPath)
}

// LoadDir loads the package in dir (inside a workspace module).
func (r *Resolver) LoadDir(dir string) (*Package, error) {
	ip, err := r.Loader.ImportPath(dir)
	if err != nil {
		return nil, err
	}
	return r.loadDir(dir, ip)
}

func (r *Resolver) loadDir(dir, importPath string) (*Package, error) {
	r.mu.Lock()
	e, ok := r.byDir[dir]
	if !ok {
		e = &pkgEntry{}
		r.byDir[dir] = e
		r.byPath[importPath] = dir
	}
	r.mu.Unlock()
	e.once.Do(func() { e.pkg, e.err = r.parseDir(dir, importPath) })
	return e.pkg, e.err
}

// GoFiles lists the non-test Go files in dir that match the build context.
func (r *Resolver) GoFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") ||
			strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

// packageName returns the package clause of the first file in dir that
// matches the build context, reading only that clause.
func (r *Resolver) packageName(dir string) string {
	names, err := r.GoFiles(dir)
	if err != nil {
		return ""
	}
	for _, n := range names {
		if ok, err := r.Ctx.MatchFile(dir, n); err != nil || !ok {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, n), nil, parser.PackageClauseOnly)
		if err == nil {
			return af.Name.Name
		}
	}
	return ""
}

func (r *Resolver) parseDir(dir, importPath string) (*Package, error) {
	names, err := r.GoFiles(dir)
	if err != nil {
		return nil, err
	}
	pkg := &Package{
		Path:    importPath,
		Types:   map[string]*TypeDecl{},
		Methods: map[string]map[string]bool{},
	}
	files := make([]*File, len(names))
	errs := make([]error, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Go(func() {
			files[i], errs[i] = r.parseFile(filepath.Join(dir, n))
		})
	}
	wg.Wait()
	for i, f := range files {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if f == nil {
			continue // excluded by build constraints
		}
		if pkg.Name == "" {
			pkg.Name = f.AST.Name.Name
		} else if f.AST.Name.Name != pkg.Name {
			if f.AST.Name.Name == "main" || strings.HasSuffix(f.AST.Name.Name, "_test") {
				continue
			}
			return nil, fmt.Errorf("%s: found packages %s and %s", dir, pkg.Name, f.AST.Name.Name)
		}
		f.Pkg = pkg
		pkg.Files = append(pkg.Files, f)
		pkg.index(f)
	}
	if len(pkg.Files) == 0 {
		return nil, fmt.Errorf("%s: %w", dir, ErrNoGoFiles)
	}
	pkg.unaliasReceivers()
	return pkg, nil
}

func (r *Resolver) parseFile(filename string) (*File, error) {
	// GOOS/GOARCH file name suffixes and //go:build lines, checked before
	// parsing: a file for another platform need not even parse.
	ok, err := r.Ctx.MatchFile(filepath.Dir(filename), filepath.Base(filename))
	if err != nil {
		return nil, fmt.Errorf("%s: %v", filepath.Dir(filename), err) // a malformed //go:build line
	}
	if !ok {
		return nil, nil
	}
	src, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	af, err := parser.ParseFile(r.Fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	f := &File{Name: filename, AST: af, imports: map[string]string{}}
	for _, is := range af.Imports {
		p, _ := strconv.Unquote(is.Path.Value)
		// A blank or dot import declares no qualifier; like an unnamed
		// import it may still be the package a qualifier names.
		if is.Name != nil && is.Name.Name != "_" && is.Name.Name != "." {
			f.imports[is.Name.Name] = p
		} else {
			f.unnamed = append(f.unnamed, p)
		}
	}
	return f, nil
}

func (p *Package) index(f *File) {
	for _, d := range f.AST.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, s := range d.Specs {
				ts := s.(*ast.TypeSpec)
				doc := ts.Doc
				if doc == nil && len(d.Specs) == 1 {
					doc = d.Doc
				}
				p.Types[ts.Name.Name] = &TypeDecl{Name: ts.Name.Name, Spec: ts, Doc: doc, File: f}
			}
		case *ast.FuncDecl:
			if d.Recv == nil || len(d.Recv.List) == 0 {
				continue
			}
			t := d.Recv.List[0].Type
			ptr := false
			if s, ok := t.(*ast.StarExpr); ok {
				t, ptr = s.X, true
			}
			if ix, ok := t.(*ast.IndexExpr); ok {
				t = ix.X
			}
			if id, ok := t.(*ast.Ident); ok {
				if p.Methods[id.Name] == nil {
					p.Methods[id.Name] = map[string]bool{}
				}
				p.Methods[id.Name][d.Name.Name] = ptr
			}
		}
	}
}

// unaliasReceivers files methods declared on an alias receiver
// (type A = T; func (A) M()) under the type they belong to, T. A method
// receiver must be a local type, so the alias names one in this package.
func (p *Package) unaliasReceivers() {
	for name, ms := range p.Methods {
		target := name
		for range 16 {
			d := p.Types[target]
			if d == nil || !d.Spec.Assign.IsValid() {
				break
			}
			id, ok := d.Spec.Type.(*ast.Ident)
			if !ok {
				break
			}
			target = id.Name
		}
		if target == name {
			continue
		}
		if p.Methods[target] == nil {
			p.Methods[target] = map[string]bool{}
		}
		for m, ptr := range ms {
			p.Methods[target][m] = ptr
		}
		delete(p.Methods, name)
	}
}

// ResolveQualifier returns the package that the identifier qual refers to
// in file f, as in qual.Name.
func (r *Resolver) ResolveQualifier(f *File, qual string) (*Package, error) {
	if p, ok := f.imports[qual]; ok {
		return r.Import(p)
	}
	// Unnamed imports: try paths whose last element matches first, then
	// read only the package clauses of the others and load the match.
	var rest []string
	var lastErr error
	for _, p := range f.unnamed {
		if guessName(p) == qual {
			pkg, err := r.Import(p)
			if err == nil && pkg.Name == qual {
				return pkg, nil
			}
			if err != nil {
				lastErr = err
			}
			continue
		}
		rest = append(rest, p)
	}
	for _, p := range rest {
		dir, err := r.Loader.Dir(p)
		if err == nil && r.packageName(dir) == qual {
			return r.Import(p)
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no import for %q", qual)
}

// QualifierPath returns the import path that qual names in f without loading
// anything: an explicit import name, or an unnamed import whose last path
// element is qual. It returns "" when neither applies.
func (r *Resolver) QualifierPath(f *File, qual string) string {
	if p, ok := f.imports[qual]; ok {
		return p
	}
	for _, p := range f.unnamed {
		if guessName(p) == qual {
			return p
		}
	}
	return ""
}

func guessName(importPath string) string {
	base := path.Base(importPath)
	if strings.HasPrefix(base, "v") && len(base) > 1 && strings.Trim(base[1:], "0123456789") == "" {
		base = path.Base(path.Dir(importPath))
	}
	base = strings.TrimPrefix(base, "go-")
	if i := strings.IndexAny(base, ".-"); i >= 0 {
		base = base[:i]
	}
	return base
}

// Consts returns the constants declared with the named type, in source order.
func (r *Resolver) Consts(p *Package, typeName string) []Const {
	p.constsOnce.Do(func() { p.consts = evalConsts(r.Fset, p) })
	return p.consts[typeName]
}
