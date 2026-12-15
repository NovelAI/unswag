// Package schema turns Go types into JSON Schema 2020-12 for OpenAPI 3.1.
package schema

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/novelai/unswag/internal/annot"
	"github.com/novelai/unswag/internal/modload"
	"github.com/novelai/unswag/internal/oas"
	"github.com/novelai/unswag/internal/resolve"
)

// Builder converts types and collects the named component schemas they
// reach. It is not safe for concurrent use.
type Builder struct {
	R *resolve.Resolver

	named   map[*resolve.TypeDecl]*named
	order   []*named
	fixups  map[*oas.Schema]*named
	pending map[*resolve.TypeDecl]*named // non-struct types being expanded
}

type named struct {
	decl     *resolve.TypeDecl
	schema   *oas.Schema
	override string // from @name
	name     string
}

// NewBuilder returns a builder that resolves packages with r.
func NewBuilder(r *resolve.Resolver) *Builder {
	return &Builder{R: r, named: map[*resolve.TypeDecl]*named{}, fixups: map[*oas.Schema]*named{}, pending: map[*resolve.TypeDecl]*named{}}
}

// Error is a schema error tied to a source position.
type Error = annot.Diag

func (b *Builder) errf(pos token.Pos, format string, args ...any) error {
	return Error{Pos: b.R.Fset.Position(pos), Msg: fmt.Sprintf(format, args...)}
}

// Primitive returns the schema for a swag primitive name or Go basic type,
// or nil.
func Primitive(name string) *oas.Schema {
	switch name {
	case "string":
		return &oas.Schema{Type: oas.Types{"string"}}
	case "bool", "boolean":
		return &oas.Schema{Type: oas.Types{"boolean"}}
	case "int", "integer":
		return &oas.Schema{Type: oas.Types{"integer"}}
	case "int8", "int16", "int32", "uint8", "uint16", "rune", "byte":
		return &oas.Schema{Type: oas.Types{"integer"}, Format: "int32"}
	case "int64", "uint32":
		// uint32 does not fit int32.
		return &oas.Schema{Type: oas.Types{"integer"}, Format: "int64"}
	case "uint", "uint64", "uintptr":
		return &oas.Schema{Type: oas.Types{"integer"}, Format: "uint64"}
	case "float32":
		return &oas.Schema{Type: oas.Types{"number"}, Format: "float"}
	case "float64", "number":
		return &oas.Schema{Type: oas.Types{"number"}}
	case "any":
		return &oas.Schema{}
	case "object":
		return &oas.Schema{Type: oas.Types{"object"}}
	case "file":
		return &oas.Schema{Type: oas.Types{"string"}, ContentMediaType: "application/octet-stream"}
	}
	return nil
}

// FromAnnotation builds the schema for a type written in an annotation, as
// seen from file f.
func (b *Builder) FromAnnotation(f *resolve.File, expr string, pos token.Position) (*oas.Schema, error) {
	if p := Primitive(expr); p != nil {
		return p, nil
	}
	e, err := parser.ParseExpr(expr)
	if err != nil {
		return nil, Error{Pos: pos, Msg: fmt.Sprintf("bad type %q", expr)}
	}
	s, err := b.expr(f, e, true)
	if err != nil {
		// Re-anchor errors at the annotation when they come from the
		// expression itself (which has no real position).
		if d, ok := err.(Error); ok && !d.Pos.IsValid() {
			d.Pos = pos
			return nil, d
		}
		return nil, err
	}
	return s, nil
}

// expr returns the schema of a type expression in file f. annotation is true
// when e came from an annotation string, where positions are meaningless and
// unresolved qualifiers may be looked up by package name.
func (b *Builder) expr(f *resolve.File, e ast.Expr, annotation bool) (*oas.Schema, error) {
	return b.exprIn(f, e, annotation, false)
}

// exprIn is expr with viaPtr reporting whether e is reached through a
// pointer, which decides whether pointer-receiver MarshalText applies.
func (b *Builder) exprIn(f *resolve.File, e ast.Expr, annotation, viaPtr bool) (*oas.Schema, error) {
	switch e := e.(type) {
	case *ast.Ident:
		// A package type may shadow a predeclared name (type byte string),
		// but in an annotation swag's own words (file, object, integer)
		// keep their meaning.
		decl := f.Pkg.Types[e.Name]
		if annotation && goBasic(e.Name) == nil {
			if p := Primitive(e.Name); p != nil {
				return p, nil
			}
		}
		if decl == nil {
			if p := goBasic(e.Name); p != nil {
				return p, nil
			}
		}
		if annotation && decl == nil {
			if p := Primitive(e.Name); p != nil {
				return p, nil
			}
		}
		if decl == nil {
			return nil, b.posErr(annotation, e.Pos(), "unknown type %s in package %s", e.Name, f.Pkg.Path)
		}
		return b.decl(decl, viaPtr)
	case *ast.SelectorExpr:
		x, ok := e.X.(*ast.Ident)
		if !ok {
			return nil, b.posErr(annotation, e.Pos(), "unsupported type expression")
		}
		// Known types need no package loading (time.Time would otherwise
		// mean parsing the time package from GOROOT).
		if p := b.R.QualifierPath(f, x.Name); p != "" {
			if s := wellKnown(p, e.Sel.Name, viaPtr); s != nil {
				return s, nil
			}
		}
		pkg, err := b.R.ResolveQualifier(f, x.Name)
		if err != nil && annotation {
			pkg, err = b.byName(f, x.Name, e.Sel.Name)
		}
		if err != nil {
			return nil, b.posErr(annotation, e.Pos(), "%s.%s: %v", x.Name, e.Sel.Name, err)
		}
		if s := wellKnown(pkg.Path, e.Sel.Name, viaPtr); s != nil {
			return s, nil
		}
		decl := pkg.Types[e.Sel.Name]
		if decl == nil {
			return nil, b.posErr(annotation, e.Pos(), "unknown type %s.%s (package %s)", x.Name, e.Sel.Name, pkg.Path)
		}
		return b.decl(decl, viaPtr)
	case *ast.StarExpr:
		return b.exprIn(f, e.X, annotation, true)
	case *ast.ParenExpr:
		return b.exprIn(f, e.X, annotation, viaPtr)
	case *ast.ArrayType:
		// encoding/json writes []byte as base64; a byte array [N]byte is a
		// JSON array of numbers.
		if e.Len == nil && b.isByteKind(f, e.Elt) {
			return &oas.Schema{Type: oas.Types{"string"}, ContentEncoding: "base64"}, nil
		}
		// Slice elements are addressable, so a pointer-receiver
		// MarshalText applies to them; array elements are not reached
		// that way here.
		items, err := b.exprIn(f, e.Elt, annotation, e.Len == nil || viaPtr)
		if err != nil {
			return nil, err
		}
		// encoding/json writes null for a nil element.
		if b.nilable(f, e.Elt, 0) {
			items = b.orNull(items)
		}
		return &oas.Schema{Type: oas.Types{"array"}, Items: items}, nil
	case *ast.MapType:
		v, err := b.expr(f, e.Value, annotation)
		if err != nil {
			return nil, err
		}
		if b.nilable(f, e.Value, 0) {
			v = b.orNull(v)
		}
		return &oas.Schema{Type: oas.Types{"object"}, AdditionalProperties: v}, nil
	case *ast.InterfaceType:
		return &oas.Schema{}, nil
	case *ast.StructType:
		return b.structSchema(f, e)
	case *ast.IndexExpr, *ast.IndexListExpr:
		return nil, b.posErr(annotation, e.Pos(), "generic type instantiations are not supported yet")
	}
	return nil, b.posErr(annotation, e.Pos(), "unsupported type %T", e)
}

func (b *Builder) posErr(annotation bool, pos token.Pos, format string, args ...any) error {
	if annotation {
		return Error{Msg: fmt.Sprintf(format, args...)}
	}
	return b.errf(pos, format, args...)
}

// byName finds a package by package name when the annotated file does not
// import it: first through the imports of the other files in the package,
// then among the main module's packages.
func (b *Builder) byName(f *resolve.File, qual, typ string) (*resolve.Package, error) {
	for _, of := range f.Pkg.Files {
		if of == f {
			continue
		}
		if p, err := b.R.ResolveQualifier(of, qual); err == nil {
			return p, nil
		}
	}
	pkgs, err := b.R.FindByName(qual)
	if err != nil {
		return nil, err
	}
	var hits []*resolve.Package
	for _, p := range pkgs {
		if p.Types[typ] != nil {
			hits = append(hits, p)
		}
	}
	switch len(hits) {
	case 0:
		return nil, fmt.Errorf("no package named %s declares %s", qual, typ)
	case 1:
		return hits[0], nil
	}
	var paths []string
	for _, h := range hits {
		paths = append(paths, h.Path)
	}
	return nil, fmt.Errorf("ambiguous: %s.%s is declared in %s; import the package in this file", qual, typ, strings.Join(paths, ", "))
}

func goBasic(name string) *oas.Schema {
	switch name {
	case "string", "bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8",
		"uint16", "uint32", "uint64", "uintptr", "float32", "float64", "rune", "byte", "any":
		return Primitive(name)
	case "error":
		// encoding/json writes null, or the concrete error value (usually
		// {}); never the message.
		return &oas.Schema{}
	}
	return nil
}

// wellKnown returns schemas for types whose JSON form is fixed by a
// marshaler in a package unswag does not parse. viaPtr reports whether the
// type is reached through a pointer.
func wellKnown(pkg, name string, viaPtr bool) *oas.Schema {
	str := func(format string) *oas.Schema { return &oas.Schema{Type: oas.Types{"string"}, Format: format} }
	switch canonPath(pkg) + "." + name {
	case "time.Time":
		return str("date-time")
	case "time.Duration":
		return &oas.Schema{Type: oas.Types{"integer"}, Format: "int64"}
	case "encoding/json.RawMessage":
		return &oas.Schema{}
	case "encoding/json.Number":
		return &oas.Schema{Type: oas.Types{"number"}}
	case "github.com/google/uuid.UUID", "github.com/gofrs/uuid.UUID", "github.com/satori/go.uuid.UUID":
		return str("uuid")
	case "math/big.Int":
		// MarshalJSON has a pointer receiver: a big.Int value encodes
		// its unexported fields, that is {}.
		if !viaPtr {
			return &oas.Schema{Type: oas.Types{"object"}}
		}
		return &oas.Schema{Type: oas.Types{"integer"}}
	case "github.com/shopspring/decimal.Decimal":
		return str("decimal")
	}
	return nil
}

// decl returns the schema for a named type: a $ref for structs, enums and
// recursive types, the underlying schema otherwise. viaPtr reports whether
// the type is reached through a pointer.
func (b *Builder) decl(d *resolve.TypeDecl, viaPtr bool) (*oas.Schema, error) {
	if d.Spec.Assign.IsValid() { // an alias is its target, methods included
		return b.exprIn(d.File, d.Spec.Type, false, viaPtr)
	}
	// The marshaler encoding/json uses decides the form: MarshalText makes
	// a string; a promoted MarshalJSON makes the embedded type's form; the
	// type's own MarshalJSON is documented by its fields, as swag does.
	// This runs before the component cache, because a pointer-receiver
	// method applies only when the value is addressable.
	p, err := b.marshaler(d, viaPtr)
	if err != nil {
		return nil, err
	}
	if err := b.checkTypeKeys(d); err != nil {
		return nil, err
	}
	_, isStruct := d.Spec.Type.(*ast.StructType)
	switch {
	case p != nil && p.kind == "text":
		// A standard-library type's doc describes Go (net.IP has nine
		// lines of it), not the API.
		desc := docText(d.Doc)
		if modload.IsStd(d.Pkg().Path) {
			desc = ""
		}
		return &oas.Schema{Type: oas.Types{"string"}, Description: desc}, nil
	case p != nil && !p.self:
		return b.providerSchema(p)
	case p != nil && !isStruct:
		// A scalar or slice type with its own MarshalJSON (a string-coded
		// enum, say) writes JSON that cannot be read from its definition.
		return &oas.Schema{Description: docText(d.Doc)}, nil
	}
	if n, ok := b.named[d]; ok {
		return b.ref(n), nil
	}
	if d.Spec.TypeParams != nil {
		return nil, b.errf(d.Spec.Pos(), "generic type %s is not supported yet", d.Name)
	}
	pkg := d.Pkg()
	if s := wellKnown(pkg.Path, d.Name, viaPtr); s != nil {
		return s, nil
	}
	switch t := d.Spec.Type.(type) {
	case *ast.StructType:
		n := &named{decl: d, schema: &oas.Schema{}, override: nameOverride(d)}
		b.named[d] = n
		b.order = append(b.order, n)
		s, err := b.structSchema(d.File, t)
		if err != nil {
			return nil, err
		}
		s.Description = docText(d.Doc)
		*n.schema = *s
		return b.ref(n), nil
	default:
		// A type that refers to itself (type Tree map[string]Tree) becomes
		// a component, so the reference can be a $ref instead of an
		// infinite expansion.
		if n, inProgress := b.pending[d]; inProgress {
			if n == nil {
				n = &named{decl: d, override: nameOverride(d)}
				b.pending[d] = n
			}
			return b.ref(n), nil
		}
		b.pending[d] = nil
		// A defined type does not inherit methods, so the underlying type
		// is expanded by structure.
		under, err := b.underlying(d.File, t, viaPtr)
		n := b.pending[d]
		delete(b.pending, d)
		if err != nil {
			return nil, err
		}
		consts := b.R.Consts(pkg, d.Name)
		if n == nil && len(consts) == 0 {
			return under, nil
		}
		if n == nil {
			n = &named{decl: d, override: nameOverride(d)}
		}
		// When the underlying type is itself a component, this component
		// is that $ref plus its own keywords, which OpenAPI 3.1 allows.
		n.schema = under
		b.named[d] = n
		b.order = append(b.order, n)
		under.Description = docText(d.Doc)
		for _, c := range consts {
			under.Enum = append(under.Enum, c.Value)
			under.EnumVarNames = append(under.EnumVarNames, c.Name)
		}
		return b.ref(n), nil
	}
}

func (b *Builder) ref(n *named) *oas.Schema {
	s := &oas.Schema{}
	b.fixups[s] = n
	return s
}

func nameOverride(d *resolve.TypeDecl) string {
	for _, cg := range []*ast.CommentGroup{d.Doc, d.Spec.Comment} {
		if cg == nil {
			continue
		}
		for _, c := range cg.List {
			if k, body, ok := annot.SplitLine(c.Text); ok && k == "name" {
				return body
			}
			// swag also accepts `//@name X` without a space.
			if rest, ok := strings.CutPrefix(c.Text, "//@name"); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
				return strings.TrimSpace(rest)
			}
		}
	}
	return ""
}

// docText returns a type's description. If the comment has @Description
// lines (swag's form), only those are used; otherwise it is the comment text
// without annotation lines.
func docText(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	var plain, desc []string
	hasDesc := false
	for _, c := range cg.List {
		if k, body, ok := annot.SplitLine(c.Text); ok {
			if k == "Description" {
				hasDesc = true
				desc = append(desc, body)
			}
			continue
		}
		if strings.HasPrefix(c.Text, "//@") {
			continue // an annotation written without a space, such as //@name
		}
		plain = append(plain, c.Text)
	}
	if hasDesc {
		return strings.TrimSpace(strings.Join(desc, "\n"))
	}
	text := (&ast.CommentGroup{List: commentsOf(plain)}).Text()
	return strings.TrimSpace(text)
}

func commentsOf(texts []string) []*ast.Comment {
	out := make([]*ast.Comment, len(texts))
	for i, t := range texts {
		out[i] = &ast.Comment{Text: t}
	}
	return out
}

func (b *Builder) structSchema(f *resolve.File, st *ast.StructType) (*oas.Schema, error) {
	s := &oas.Schema{Type: oas.Types{"object"}, Properties: &oas.Properties{}}
	var fields []candidate
	if err := b.collectFields(f, st, &fields); err != nil {
		return nil, err
	}
	for _, c := range dominantFields(fields) {
		if err := b.addProperty(c, s); err != nil {
			return nil, err
		}
	}
	if s.Properties.Len() == 0 {
		s.Properties = nil
	}
	return s, nil
}

// candidate is a field that encoding/json may encode, before name conflicts
// between embedded structs are resolved.
type candidate struct {
	name   string
	tagged bool  // the name comes from a json tag
	index  []int // field index path through embedded structs
	viaPtr bool  // promoted through an embedded pointer, which may be nil
	file   *resolve.File
	field  *ast.Field
	tag    reflect.StructTag
	opts   string
}

// collectFields lists the fields encoding/json considers, following its
// rules: unexported fields are skipped, except that the exported fields of
// an embedded struct (exported or not) are promoted; an unexported embedded
// non-struct is skipped; an embedded struct with a json name is a field.
// It walks level by level as encoding/json's typeFields does: an embedded type is
// explored once, at the shallowest level it appears, and a type reached more
// than once at a level contributes each of its own fields twice, so that
// dominantFields drops them as ambiguous. Fields of the types under it are
// not duplicated, as in encoding/json.
func (b *Builder) collectFields(f *resolve.File, st *ast.StructType, out *[]candidate) error {
	type level struct {
		file   *resolve.File
		st     *ast.StructType
		key    any
		index  []int
		viaPtr bool // reached through an embedded pointer
	}
	current := []level{{f, st, st, nil, false}}
	count := map[any]int{st: 1}
	visited := map[any]bool{}
	for len(current) > 0 {
		var next []level
		nextCount := map[any]int{}
		for _, l := range current {
			if visited[l.key] {
				continue // an embedded cycle, or a type seen at an earlier level
			}
			visited[l.key] = true
			if len(l.index) > 16 {
				return b.errf(l.st.Pos(), "embedded structs nested too deeply")
			}
			add := func(c candidate) {
				*out = append(*out, c)
				if count[l.key] > 1 {
					*out = append(*out, c)
				}
			}
			i := 0
			for _, field := range l.st.Fields.List {
				tag := reflect.StructTag("")
				if field.Tag != nil {
					if t, err := strconv.Unquote(field.Tag.Value); err == nil {
						tag = reflect.StructTag(t)
					}
				}
				jsonTag := tag.Get("json")
				jsonName, opts := parseJSONTag(jsonTag)
				names := field.Names
				if len(names) == 0 {
					names = []*ast.Ident{nil} // embedded
				}
				for _, n := range names {
					idx := append(slices.Clone(l.index), i)
					i++
					// Only the exact tag "-" skips a field; "-," names it "-".
					if jsonTag == "-" || tag.Get("swaggerignore") == "true" {
						continue
					}
					// Go 1.27's encoding/json ends a tag name at a quote or a
					// backslash, so the written name is not the wire name.
					if strings.ContainsAny(jsonName, "'\"\\") {
						return b.errf(field.Pos(), "json tag name %q: encoding/json cuts it at the quote or backslash; use letters, digits and punctuation other than quotes", jsonName)
					}
					c := candidate{name: jsonName, tagged: jsonName != "", index: idx, file: l.file, field: field, tag: tag, opts: opts, viaPtr: l.viaPtr}
					// json:",embed" flattens a struct field as if it were
					// embedded.
					if n != nil && jsonName == "" && hasOpt(opts, "embed") {
						if !n.IsExported() {
							continue
						}
						n = nil
						if _, _, _, isStruct, err := b.embeddedStruct(l.file, field.Type); err != nil {
							return err
						} else if !isStruct {
							return b.errf(field.Pos(), "json:\",embed\" on a field that is not a struct is not supported")
						}
					}
					if n != nil {
						if !n.IsExported() {
							continue
						}
						if c.name == "" {
							c.name = n.Name
						}
						add(c)
						continue
					}
					et := field.Type
					if s, ok := et.(*ast.StarExpr); ok {
						et = s.X
					}
					switch et.(type) {
					case *ast.IndexExpr, *ast.IndexListExpr:
						return b.errf(field.Pos(), "embedded generic type instantiations are not supported yet")
					}
					ef, est, key, isStruct, err := b.embeddedStruct(l.file, field.Type)
					if err != nil {
						return err
					}
					tn := typeName(field.Type)
					if !isStruct && !ast.IsExported(tn) {
						continue
					}
					if isStruct && jsonName == "" {
						if est != nil {
							nextCount[key]++
							if nextCount[key] == 1 {
								// encoding/json skips the fields of a nil
								// embedded pointer.
								_, star := field.Type.(*ast.StarExpr)
								next = append(next, level{ef, est, key, idx, l.viaPtr || star})
							}
						}
						continue
					}
					if c.name == "" {
						c.name = tn
					}
					add(c)
				}
			}
		}
		current, count = next, nextCount
	}
	return nil
}

// dominantFields applies encoding/json's conflict rule to each name: the
// shallowest field wins; at equal depth a tagged field wins over untagged
// ones; otherwise the name is dropped. The result is in field order.
func dominantFields(fields []candidate) []candidate {
	byName := map[string][]candidate{}
	for _, c := range fields {
		byName[c.name] = append(byName[c.name], c)
	}
	var out []candidate
	for _, cs := range byName {
		sort.SliceStable(cs, func(i, j int) bool {
			if len(cs[i].index) != len(cs[j].index) {
				return len(cs[i].index) < len(cs[j].index)
			}
			return cs[i].tagged && !cs[j].tagged
		})
		if len(cs) > 1 && len(cs[0].index) == len(cs[1].index) && cs[0].tagged == cs[1].tagged {
			continue
		}
		out = append(out, cs[0])
	}
	sort.Slice(out, func(i, j int) bool { return slices.Compare(out[i].index, out[j].index) < 0 })
	return out
}

// embeddedStruct reports whether an embedded field's type is a struct whose
// fields encoding/json promotes, and returns it. Marshalers do not matter
// here: when exactly one is promoted, decl already used it for the whole
// type. A known struct such as time.Time has only unexported fields, so it
// is a struct with nothing to promote (a nil literal).
func (b *Builder) embeddedStruct(f *resolve.File, t ast.Expr) (*resolve.File, *ast.StructType, any, bool, error) {
	r, err := b.resolveNamed(f, t)
	if err != nil {
		return nil, nil, nil, false, err
	}
	switch r.known {
	case "":
	case "time.Time", "github.com/shopspring/decimal.Decimal", "math/big.Int":
		return nil, nil, nil, true, nil
	default:
		return nil, nil, nil, false, nil
	}
	if r.decl == nil || r.decl.Spec.TypeParams != nil {
		return nil, nil, nil, false, nil
	}
	// The key identifies the Go type, as reflect.Type does for
	// encoding/json: an alias is its target, a defined type is itself.
	if u, err := b.unalias(r); err == nil && u.decl != nil {
		r = u
	}
	st, sf := b.structLiteral(r.decl)
	return sf, st, r.decl, st != nil, nil
}

func typeName(t ast.Expr) string {
	switch t := t.(type) {
	case *ast.StarExpr:
		return typeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.SelectorExpr:
		return t.Sel.Name
	}
	return ""
}

func parseJSONTag(tag string) (name, opts string) {
	name, opts, _ = strings.Cut(tag, ",")
	return name, opts
}

func hasOpt(opts, opt string) bool {
	for o := range strings.SplitSeq(opts, ",") {
		if o == opt {
			return true
		}
	}
	return false
}

func (b *Builder) addProperty(c candidate, s *oas.Schema) error {
	field, tag, f := c.field, c.tag, c.file
	var prop *oas.Schema
	var err error
	if st := tag.Get("swaggertype"); st != "" {
		prop, err = swaggerType(st)
		if err != nil {
			return b.errf(field.Pos(), "%v", err)
		}
	} else {
		prop, err = b.expr(f, field.Type, false)
		if err != nil {
			return err
		}
		// encoding/json applies ",string" to bool, number and string
		// kinds only.
		if hasOpt(c.opts, "string") && b.basicKind(f, field.Type) {
			prop = &oas.Schema{Type: oas.Types{"string"}}
		}
	}
	omit := hasOpt(c.opts, "omitempty") || hasOpt(c.opts, "omitzero")
	// encoding/json writes null for a nil pointer, slice or map.
	// With omitempty a nil pointer is left out, but a pointer to a nil
	// slice, map or pointer is written as null.
	nullable := !omit && b.nilable(f, field.Type, 0)
	if star, ok := field.Type.(*ast.StarExpr); ok && omit {
		nullable = b.nilable(f, star.X, 0)
	}
	base := prop
	desc := strings.TrimSpace(field.Doc.Text())
	if desc == "" {
		desc = strings.TrimSpace(field.Comment.Text())
	}
	extra := &oas.Schema{Description: desc}
	typ, itemTyp := b.JSONType(base), ""
	if typ == "array" && base.Items != nil {
		itemTyp = b.JSONType(base.Items)
	}
	if err := applyTags(extra, tag, typ, itemTyp); err != nil {
		return b.errf(field.Pos(), "%v", err)
	}
	// An enum on an array field constrains its elements.
	var itemEnum []any
	if typ == "array" && base.Items != nil && !b.isRef(base) {
		itemEnum, extra.Enum = extra.Enum, nil
	}
	if b.isRef(base) && !nullable && !emptyExtras(extra) {
		// $ref with sibling keywords is valid in OpenAPI 3.1, but the
		// placeholder is copied so the shared one stays bare.
		prop = b.ref(b.fixups[base])
	} else if !b.isRef(base) {
		prop = clone(prop)
	}
	if len(itemEnum) > 0 {
		items := prop.Items
		if b.isRef(items) {
			items = b.ref(b.fixups[items])
		} else {
			items = clone(items)
		}
		items.Enum = itemEnum
		prop.Items = items
	}
	if nullable {
		prop = b.orNull(prop)
	}
	mergeExtras(prop, extra)
	if nullable && len(prop.Enum) > 0 {
		prop.Enum = append(prop.Enum, nil) // the null that encoding/json writes
	}
	s.Properties.Set(c.name, prop)
	if !omit && !c.viaPtr {
		s.Present = append(s.Present, c.name)
	}
	if isRequired(tag) {
		s.Required = append(s.Required, c.name)
	}
	return nil
}

// orNull returns s extended to allow null: anyOf [s, null] for a component
// reference, the "null" type added otherwise. A schema without a type
// already allows null.
func (b *Builder) orNull(s *oas.Schema) *oas.Schema {
	if b.isRef(s) || s.Ref != "" {
		return &oas.Schema{AnyOf: []*oas.Schema{s, {Type: oas.Types{"null"}}}}
	}
	if len(s.Type) == 0 || slices.Contains(s.Type, "null") {
		return s
	}
	c := clone(s)
	c.Type = append(c.Type, "null")
	return c
}

// nilable reports whether a Go type has a nil value: a pointer, slice or
// map, or a named type whose underlying type is one.
func (b *Builder) nilable(f *resolve.File, e ast.Expr, depth int) bool {
	if depth > 16 {
		return false
	}
	switch e := e.(type) {
	case *ast.StarExpr, *ast.MapType:
		return true
	case *ast.ArrayType:
		return e.Len == nil
	case *ast.ParenExpr:
		return b.nilable(f, e.X, depth+1)
	case *ast.Ident:
		if d := f.Pkg.Types[e.Name]; d != nil {
			// Only the field's own type decides by its marshaler; types
			// under a defined type contribute no methods.
			return (depth > 0 || !hasMarshaler(d)) && b.nilable(d.File, d.Spec.Type, depth+1)
		}
	case *ast.SelectorExpr:
		r, err := b.resolveNamed(f, e)
		if err != nil || r.decl == nil {
			return false // unknown, or a known type with a fixed form
		}
		return (depth > 0 || !hasMarshaler(r.decl)) && b.nilable(r.decl.File, r.decl.Spec.Type, depth+1)
	}
	return false
}

// hasMarshaler reports whether a type's values encode through its own
// MarshalJSON or MarshalText, which then decides whether nil means null
// (net.IP, a slice, encodes nil as "").
func hasMarshaler(d *resolve.TypeDecl) bool {
	m := d.Pkg().Methods[d.Name]
	for _, name := range []string{"MarshalJSON", "MarshalText"} {
		if ptrRecv, ok := m[name]; ok && !ptrRecv {
			return true
		}
	}
	return false
}

func (b *Builder) isRef(s *oas.Schema) bool { return b.fixups[s] != nil }

// JSONType returns the JSON type of a schema the builder produced, looking
// through component references that are not resolved yet.
func (b *Builder) JSONType(s *oas.Schema) string {
	return b.Deref(s).Type.NonNull()
}

// Deref follows component references to the schema they name. A recursive
// type still being built yields an empty schema.
func (b *Builder) Deref(s *oas.Schema) *oas.Schema {
	for range 16 {
		n := b.fixups[s]
		if n == nil {
			break
		}
		if n.schema == nil {
			return &oas.Schema{}
		}
		s = n.schema
	}
	return s
}

func clone(s *oas.Schema) *oas.Schema {
	c := *s
	c.Type = append(oas.Types(nil), s.Type...)
	return &c
}

func emptyExtras(e *oas.Schema) bool {
	return e.Description == "" && e.Format == "" && len(e.Enum) == 0 && e.Default == nil &&
		len(e.Examples) == 0 && e.Minimum == nil && e.Maximum == nil && e.MinLength == nil &&
		e.MaxLength == nil && e.MinItems == nil && e.MaxItems == nil
}

func mergeExtras(dst, e *oas.Schema) {
	if e.Description != "" {
		dst.Description = e.Description
	}
	if e.Format != "" {
		dst.Format = e.Format
	}
	if len(e.Enum) > 0 {
		dst.Enum = e.Enum
	}
	if e.Default != nil {
		dst.Default = e.Default
	}
	if len(e.Examples) > 0 {
		dst.Examples = e.Examples
	}
	for _, p := range []struct{ d, s **float64 }{{&dst.Minimum, &e.Minimum}, {&dst.Maximum, &e.Maximum}} {
		if *p.s != nil {
			*p.d = *p.s
		}
	}
	for _, p := range []struct{ d, s **int }{{&dst.MinLength, &e.MinLength}, {&dst.MaxLength, &e.MaxLength}, {&dst.MinItems, &e.MinItems}, {&dst.MaxItems, &e.MaxItems}} {
		if *p.s != nil {
			*p.d = *p.s
		}
	}
}

func isRequired(tag reflect.StructTag) bool {
	for _, k := range []string{"validate", "binding"} {
		for part := range strings.SplitSeq(tag.Get(k), ",") {
			if part == "dive" {
				break
			}
			if part == "required" {
				return true
			}
		}
	}
	return false
}

func swaggerType(st string) (*oas.Schema, error) {
	parts := strings.Split(st, ",")
	switch parts[0] {
	case "array":
		if len(parts) < 2 {
			return nil, fmt.Errorf("swaggertype %q: array needs an element type", st)
		}
		items, err := swaggerType(strings.Join(parts[1:], ","))
		if err != nil {
			return nil, err
		}
		return &oas.Schema{Type: oas.Types{"array"}, Items: items}, nil
	case "primitive":
		if len(parts) != 2 {
			return nil, fmt.Errorf("swaggertype %q: want primitive,<type>", st)
		}
		return swaggerType(parts[1])
	}
	if len(parts) != 1 {
		return nil, fmt.Errorf("bad swaggertype %q", st)
	}
	if p := Primitive(parts[0]); p != nil {
		return p, nil
	}
	return nil, fmt.Errorf("unknown swaggertype %q", st)
}

// applyTags reads example, default, enums, format, minimum, maximum and
// validate into e. typ is the field's JSON type and itemTyp, for arrays, the
// elements' type; values are parsed as those types.
func applyTags(e *oas.Schema, tag reflect.StructTag, typ, itemTyp string) error {
	if v, ok := tag.Lookup("example"); ok {
		x, err := ParseValue(v, typ, itemTyp)
		if err != nil {
			return fmt.Errorf("example: %v", err)
		}
		e.Examples = []any{x}
	}
	if v, ok := tag.Lookup("default"); ok {
		x, err := ParseValue(v, typ, itemTyp)
		if err != nil {
			return fmt.Errorf("default: %v", err)
		}
		e.Default = x
	}
	if v, ok := tag.Lookup("enums"); ok {
		for p := range strings.SplitSeq(v, ",") {
			x, err := ParseValue(strings.TrimSpace(p), scalar(typ, itemTyp), "")
			if err != nil {
				return fmt.Errorf("enums: %v", err)
			}
			e.Enum = append(e.Enum, x)
		}
	}
	if v := tag.Get("format"); v != "" {
		e.Format = v
	}
	for _, k := range []string{"minimum", "maximum"} {
		if v := tag.Get(k); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
			if k == "minimum" {
				e.Minimum = &f
			} else {
				e.Maximum = &f
			}
		}
	}
	// gin's binding tag takes the same rules as validate.
	if err := applyValidate(e, tag.Get("validate"), typ, itemTyp); err != nil {
		return err
	}
	return applyValidate(e, tag.Get("binding"), typ, itemTyp)
}

func applyValidate(e *oas.Schema, v, typ, itemTyp string) error {
	for part := range strings.SplitSeq(v, ",") {
		if part == "dive" {
			return nil
		}
		k, val, _ := strings.Cut(part, "=")
		switch k {
		case "min", "gte", "max", "lte", "len":
			n, err := strconv.ParseFloat(val, 64)
			if err != nil {
				continue // cross-field or unsupported form
			}
			lo := k == "min" || k == "gte" || k == "len"
			hi := k == "max" || k == "lte" || k == "len"
			switch typ {
			case "string", "array":
				if n < 0 {
					return fmt.Errorf("%s=%s: a length cannot be negative", k, val)
				}
			}
			switch typ {
			case "string":
				i := int(n)
				if lo {
					e.MinLength = &i
				}
				if hi {
					e.MaxLength = &i
				}
			case "array":
				i := int(n)
				if lo {
					e.MinItems = &i
				}
				if hi {
					e.MaxItems = &i
				}
			case "integer", "number":
				if k == "len" {
					continue
				}
				if lo {
					e.Minimum = &n
				}
				if hi {
					e.Maximum = &n
				}
			}
		case "oneof":
			if len(e.Enum) > 0 {
				continue
			}
			for _, w := range oneofValues(val) {
				x, err := ParseValue(w, scalar(typ, itemTyp), "")
				if err != nil {
					return fmt.Errorf("validate oneof: %v", err)
				}
				e.Enum = append(e.Enum, x)
			}
		case "email":
			e.Format = "email"
		case "url", "uri":
			e.Format = "uri"
		case "uuid", "uuid4":
			e.Format = "uuid"
		}
	}
	return nil
}

// oneofValues splits a validator oneof list: values are separated by
// spaces, and a single-quoted value may contain spaces ('a b' c).
func oneofValues(s string) []string {
	var out []string
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		if s[0] == '\'' {
			if end := strings.IndexByte(s[1:], '\''); end >= 0 {
				out = append(out, s[1:1+end])
				s = s[2+end:]
				continue
			}
		}
		w, rest, _ := strings.Cut(s, " ")
		out = append(out, w)
		s = rest
	}
	return out
}

// checkTypeKeys reports annotation keys in a type's comments that differ
// only in case from @name and @Description, which unswag reads exactly.
func (b *Builder) checkTypeKeys(d *resolve.TypeDecl) error {
	for _, cg := range []*ast.CommentGroup{d.Doc, d.Spec.Comment} {
		if cg == nil {
			continue
		}
		for _, c := range cg.List {
			k, _, ok := annot.SplitLine(c.Text)
			if !ok {
				continue
			}
			for _, want := range []string{"name", "Description"} {
				if strings.EqualFold(k, want) && k != want {
					return b.errf(c.Pos()+token.Pos(strings.Index(c.Text, "@")), "@%s in a type comment: use @%s", k, want)
				}
			}
		}
	}
	return nil
}

// scalar returns the type enum values are parsed as: the element type for
// arrays.
func scalar(typ, itemTyp string) string {
	if typ == "array" {
		return itemTyp
	}
	return typ
}

// ParseValue converts tag or attribute text to a value of JSON type typ. An
// array is a comma-separated list whose elements are parsed as itemTyp.
func ParseValue(v, typ, itemTyp string) (any, error) {
	switch typ {
	case "integer":
		i, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			if u, uerr := strconv.ParseUint(v, 10, 64); uerr == nil {
				return u, nil // a uint64 above MaxInt64
			}
		}
		return i, err
	case "number":
		return strconv.ParseFloat(v, 64)
	case "boolean":
		return strconv.ParseBool(v)
	case "array":
		var out []any
		for p := range strings.SplitSeq(v, ",") {
			x, err := ParseValue(strings.TrimSpace(p), itemTyp, "")
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	}
	return v, nil
}

// componentName is the pattern OpenAPI 3.1 requires of component keys.
var componentName = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// Components assigns component names and returns the schemas by name.
// Names are `<package name>.<Type>`, `@name` overrides, and colliding names
// fall back to the import path with '/' and '.' replaced by '_', as swag does.
func (b *Builder) Components() (map[string]*oas.Schema, error) {
	byName := map[string][]*named{}
	for _, n := range b.order {
		name := n.override
		if name == "" {
			name = n.decl.Pkg().Name + "." + n.decl.Name
		}
		byName[name] = append(byName[name], n)
	}
	out := map[string]*oas.Schema{}
	keys := oas.SortedKeys(byName)
	for _, k := range keys {
		ns := byName[k]
		if len(ns) == 1 {
			ns[0].name = k
			continue
		}
		for _, n := range ns {
			if n.override != "" {
				return nil, b.errf(n.decl.Spec.Pos(), "@name %s is used by more than one type", n.override)
			}
			n.name = strings.NewReplacer("/", "_", ".", "_", "-", "_").Replace(n.decl.Pkg().Path) + "." + n.decl.Name
		}
	}
	for _, n := range b.order {
		if !componentName.MatchString(n.name) {
			what := "type name"
			if n.override != "" {
				what = "@name"
			}
			return nil, b.errf(n.decl.Spec.Pos(), "schema name %q (from the %s) may only contain letters, digits, '.', '-' and '_'; set one with @name", n.name, what)
		}
		if _, dup := out[n.name]; dup {
			return nil, b.errf(n.decl.Spec.Pos(), "schema name %s is not unique", n.name)
		}
		out[n.name] = n.schema
	}
	for s, n := range b.fixups {
		s.Ref = "#/components/schemas/" + n.name
	}
	return out, nil
}
