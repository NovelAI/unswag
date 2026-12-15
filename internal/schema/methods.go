package schema

import (
	"go/ast"
	"strings"

	"github.com/novelai/slopapi/internal/oas"
	"github.com/novelai/slopapi/internal/resolve"
)

// This file models the part of Go's method sets that encoding/json depends
// on: whether a value implements json.Marshaler or encoding.TextMarshaler,
// directly, through an alias, or through methods promoted from embedded
// fields. A defined type (type D T) does not inherit T's methods.

// knownMethods lists the marshalers of types slopapi does not parse, with
// true for a pointer receiver.
var knownMethods = map[string]map[string]bool{
	"time.Time":                             {"MarshalJSON": false, "MarshalText": false},
	"encoding/json.RawMessage":              {"MarshalJSON": false},
	"github.com/google/uuid.UUID":           {"MarshalText": false},
	"github.com/gofrs/uuid.UUID":            {"MarshalText": false}, // also /v5 and later: see canonPath
	"github.com/satori/go.uuid.UUID":        {"MarshalText": false},
	"github.com/shopspring/decimal.Decimal": {"MarshalJSON": false, "MarshalText": false},
	"math/big.Int":                          {"MarshalJSON": true, "MarshalText": true},
}

// canonPath maps versions of a known module to one path:
// github.com/gofrs/uuid/v5 is github.com/gofrs/uuid.
func canonPath(path string) string {
	if rest, ok := strings.CutPrefix(path, "github.com/gofrs/uuid/v"); ok && strings.Trim(rest, "0123456789") == "" {
		return "github.com/gofrs/uuid"
	}
	return path
}

// known reports whether path.name is a type whose schema slopapi knows
// without parsing its package.
func known(path, name string) bool {
	path = canonPath(path)
	_, ok := knownMethods[path+"."+name]
	return ok || wellKnown(path, name, false) != nil
}

// typeRef is a type expression resolved to a declaration or a known type.
type typeRef struct {
	decl  *resolve.TypeDecl
	known string // "path.Name" for a known type
	ptr   bool   // written as *T
	expr  ast.Expr
	file  *resolve.File
}

// resolveNamed resolves an identifier or qualified identifier, optionally
// behind one pointer, without loading the package of a known type. It
// returns a zero typeRef for basic types and other expressions.
func (b *Builder) resolveNamed(f *resolve.File, e ast.Expr) (typeRef, error) {
	ref := typeRef{expr: e, file: f}
	if s, ok := e.(*ast.StarExpr); ok {
		e, ref.ptr = s.X, true
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return b.resolveNamed(f, e.X)
	case *ast.Ident:
		ref.decl = f.Pkg.Types[e.Name]
	case *ast.SelectorExpr:
		x, ok := e.X.(*ast.Ident)
		if !ok {
			return ref, nil
		}
		if p := b.R.QualifierPath(f, x.Name); p != "" && known(p, e.Sel.Name) {
			ref.known = canonPath(p) + "." + e.Sel.Name
			return ref, nil
		}
		pkg, err := b.R.ResolveQualifier(f, x.Name)
		if err != nil {
			return ref, b.errf(e.Pos(), "%s.%s: %v", x.Name, e.Sel.Name, err)
		}
		if known(pkg.Path, e.Sel.Name) {
			ref.known = canonPath(pkg.Path) + "." + e.Sel.Name
			return ref, nil
		}
		ref.decl = pkg.Types[e.Sel.Name]
	}
	return ref, nil
}

// unalias follows aliases (type A = B) to the type they name.
func (b *Builder) unalias(r typeRef) (typeRef, error) {
	for range 16 {
		if r.decl == nil || !r.decl.Spec.Assign.IsValid() {
			return r, nil
		}
		next, err := b.resolveNamed(r.decl.File, r.decl.Spec.Type)
		if err != nil {
			return r, err
		}
		next.ptr = next.ptr || r.ptr
		r = next
	}
	return r, nil
}

// ownMethods returns the marshaler methods declared on the type, with true
// for a pointer receiver.
func ownMethods(r typeRef) map[string]bool {
	if r.known != "" {
		return knownMethods[r.known]
	}
	if r.decl == nil {
		return nil
	}
	return r.decl.Pkg().Methods[r.decl.Name]
}

// provider is the type whose marshaler encoding/json uses for a value.
type provider struct {
	kind string // "json" or "text"
	self bool   // declared on the type itself, not promoted
	ref  typeRef
	addr bool // the provider's value is addressable
}

// marshaler returns the marshaler encoding/json uses for values of d, or
// nil. addressable reports whether the value can be addressed (reached
// through a pointer or as a slice element), which pointer-receiver methods
// need. MarshalJSON, own or promoted, wins over MarshalText.
func (b *Builder) marshaler(d *resolve.TypeDecl, addressable bool) (*provider, error) {
	if d.Spec.Assign.IsValid() { // an alias is the same type
		r, err := b.resolveNamed(d.File, d.Spec.Type)
		if err != nil || (r.decl == nil && r.known == "") {
			return nil, err
		}
		if r.decl != nil {
			return b.marshaler(r.decl, addressable || r.ptr)
		}
		for _, name := range []string{"MarshalJSON", "MarshalText"} {
			if ptrRecv, ok := knownMethods[r.known][name]; ok && (!ptrRecv || addressable) {
				return &provider{kind: kindOf(name), self: true, ref: r, addr: addressable}, nil
			}
		}
		return nil, nil
	}
	for _, name := range []string{"MarshalJSON", "MarshalText"} {
		p, err := b.method(d, name, addressable)
		if err != nil || p != nil {
			return p, err
		}
	}
	return nil, nil
}

func kindOf(method string) string {
	if method == "MarshalJSON" {
		return "json"
	}
	return "text"
}

// method returns the provider of method name for values of d. A method
// declared on d hides promoted ones even when its pointer receiver puts it
// out of the value's method set; then the value has no such method.
func (b *Builder) method(d *resolve.TypeDecl, name string, addressable bool) (*provider, error) {
	if ptrRecv, ok := d.Pkg().Methods[d.Name][name]; ok {
		if ptrRecv && !addressable {
			return nil, nil
		}
		return &provider{kind: kindOf(name), self: true, ref: typeRef{decl: d, file: d.File}, addr: addressable}, nil
	}
	st, sf := b.structLiteral(d)
	if st == nil {
		return nil, nil
	}
	return b.promoted(sf, st, name, addressable)
}

// structLiteral returns the struct type literal under d, following defined
// types and aliases, or nil. The embedded fields of that literal are where
// promoted methods come from, whatever the intermediate types declare.
func (b *Builder) structLiteral(d *resolve.TypeDecl) (*ast.StructType, *resolve.File) {
	for range 16 {
		if st, ok := d.Spec.Type.(*ast.StructType); ok {
			return st, d.File
		}
		r, err := b.resolveNamed(d.File, d.Spec.Type)
		if err != nil || r.decl == nil || r.ptr {
			return nil, nil
		}
		d = r.decl
	}
	return nil, nil
}

// promoted finds method name among the embedded fields of st, depth by
// depth as Go selects it: the shallowest depth where some embedded type
// declares it decides, deeper ones are hidden, and two declarations at that
// depth (also the same type reached by two paths) cancel out. The method
// counts only if its receiver fits the value's addressability.
func (b *Builder) promoted(f *resolve.File, st *ast.StructType, name string, addressable bool) (*provider, error) {
	type level struct {
		file *resolve.File
		st   *ast.StructType
		addr bool
	}
	cur := []level{{f, st, addressable}}
	for depth := 0; depth < 16 && len(cur) > 0 && len(cur) < 4096; depth++ {
		var found []*provider
		var next []level
		for _, l := range cur {
			for _, field := range l.st.Fields.List {
				if len(field.Names) > 0 {
					continue
				}
				r, err := b.resolveNamed(l.file, field.Type)
				if err != nil {
					return nil, err
				}
				if r, err = b.unalias(r); err != nil {
					return nil, err
				}
				addr := l.addr || r.ptr
				if ptrRecv, ok := ownMethods(r)[name]; ok {
					if ptrRecv && !addr {
						found = append(found, nil) // declared, but not in the method set
					} else {
						found = append(found, &provider{kind: kindOf(name), ref: r, addr: addr})
					}
					continue
				}
				if r.decl != nil {
					if est, ef := b.structLiteral(r.decl); est != nil {
						next = append(next, level{ef, est, addr})
					}
				}
			}
		}
		switch len(found) {
		case 0:
			cur = next
		case 1:
			return found[0], nil
		default:
			return nil, nil // ambiguous: neither is promoted
		}
	}
	return nil, nil
}

// providerSchema returns the schema of the value a promoted marshaler
// writes: the embedded type's own form.
func (b *Builder) providerSchema(p *provider) (*oas.Schema, error) {
	if p.kind == "text" {
		return &oas.Schema{Type: oas.Types{"string"}}, nil
	}
	e := p.ref.expr
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	return b.exprIn(p.ref.file, e, false, p.addr)
}

// knownStructure is the encoding/json form of a known type's underlying
// type, for a defined type over it (type MyTime time.Time), which does not
// inherit its methods.
func knownStructure(known string) *oas.Schema {
	switch known {
	case "time.Time", "github.com/shopspring/decimal.Decimal", "math/big.Int":
		return &oas.Schema{Type: oas.Types{"object"}} // unexported fields only
	case "time.Duration":
		return &oas.Schema{Type: oas.Types{"integer"}, Format: "int64"}
	case "encoding/json.RawMessage":
		return &oas.Schema{Type: oas.Types{"string"}, ContentEncoding: "base64"}
	case "encoding/json.Number":
		return &oas.Schema{Type: oas.Types{"string"}}
	case "github.com/google/uuid.UUID", "github.com/gofrs/uuid.UUID", "github.com/satori/go.uuid.UUID":
		n := 16
		return &oas.Schema{Type: oas.Types{"array"}, Items: Primitive("uint8"), MinItems: &n, MaxItems: &n}
	}
	return &oas.Schema{}
}

// underlying returns the schema of the underlying type of a defined type
// whose type expression is e. When e names another type, that type's
// methods do not carry over, so its structure is used, not its marshaler.
func (b *Builder) underlying(f *resolve.File, e ast.Expr, addressable bool) (*oas.Schema, error) {
	switch e.(type) {
	case *ast.Ident, *ast.SelectorExpr:
	default:
		return b.exprIn(f, e, false, addressable)
	}
	r, err := b.resolveNamed(f, e)
	if err != nil {
		return nil, err
	}
	switch {
	case r.known != "":
		return knownStructure(r.known), nil
	case r.decl == nil:
		return b.exprIn(f, e, false, addressable) // a basic type
	case r.decl.Spec.TypeParams != nil:
		return nil, b.errf(e.Pos(), "generic type %s is not supported yet", r.decl.Name)
	}
	if st, ok := r.decl.Spec.Type.(*ast.StructType); ok {
		return b.structSchema(r.decl.File, st)
	}
	return b.underlying(r.decl.File, r.decl.Spec.Type, addressable)
}

// isByteKind reports whether e is a type of kind uint8 without its own
// marshaler: encoding/json writes a slice of such elements as base64.
func (b *Builder) isByteKind(f *resolve.File, e ast.Expr) bool {
	first := true
	for range 16 {
		// A predeclared name, unless the package declares its own.
		if id, ok := e.(*ast.Ident); ok && f.Pkg.Types[id.Name] == nil {
			return id.Name == "byte" || id.Name == "uint8"
		}
		r, err := b.resolveNamed(f, e)
		if err != nil || r.decl == nil || r.ptr {
			return false
		}
		// Only the element type's own methods count (encoding/json checks
		// *T); the types under it contribute none. An alias is its target,
		// so the check waits for the first type that is not an alias.
		if first && !r.decl.Spec.Assign.IsValid() {
			first = false
			m := ownMethods(r)
			if _, ok := m["MarshalJSON"]; ok {
				return false
			}
			if _, ok := m["MarshalText"]; ok {
				return false
			}
		}
		f, e = r.decl.File, r.decl.Spec.Type
	}
	return false
}

// basicKind reports whether e (or *e) is of bool, number or string kind,
// the kinds encoding/json's ",string" option applies to.
func (b *Builder) basicKind(f *resolve.File, e ast.Expr) bool {
	viaPtr := false
	if s, ok := e.(*ast.StarExpr); ok {
		e, viaPtr = s.X, true
	}
	for i := range 16 {
		if id, ok := e.(*ast.Ident); ok && f.Pkg.Types[id.Name] == nil {
			switch id.Name {
			case "bool", "string", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16",
				"uint32", "uint64", "uintptr", "float32", "float64", "byte", "rune":
				return true
			}
		}
		r, err := b.resolveNamed(f, e)
		if err != nil || r.decl == nil || r.ptr {
			return r.known == "time.Duration" || r.known == "encoding/json.Number"
		}
		// The field type's marshaler, when it applies, wins over ",string".
		if i == 0 {
			if p, err := b.marshaler(r.decl, viaPtr); err != nil || p != nil {
				return false
			}
		}
		f, e = r.decl.File, r.decl.Spec.Type
	}
	return false
}
