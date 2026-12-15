// Package gen builds an OpenAPI 3.1 document from annotated Go packages.
package gen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/novelai/unswag/internal/annot"
	"github.com/novelai/unswag/internal/modload"
	"github.com/novelai/unswag/internal/oas"
	"github.com/novelai/unswag/internal/resolve"
	"github.com/novelai/unswag/internal/schema"
)

// Config controls generation.
type Config struct {
	Dir         string   // module directory to scan
	Dirs        []string // more directories to scan, inside the same module or workspace
	ExcludeTags []string // drop operations carrying any of these tags
	// Timing, if set, is called with the duration of each phase.
	Timing func(phase string, d time.Duration)
}

// Result is a generated document plus run statistics.
type Result struct {
	Doc        *oas.Document
	Operations int // operations in the document
	GoCommands int // runs of the go command (see modload.Loader)
}

type opEntry struct {
	op   *annot.Operation
	file *resolve.File
}

// markers are substrings that make a file worth parsing. Files are searched
// in lower case, so a misspelt @ROUTER or @Title still reaches the parser,
// which reports it.
var markers = [][]byte{[]byte("@router"), []byte("@title"), []byte("@success"), []byte("@failure"), []byte("@response")}

// Generate scans cfg.Dir and builds the document.
func Generate(cfg Config) (*Result, error) {
	timing := cfg.Timing
	if timing == nil {
		timing = func(string, time.Duration) {}
	}
	t0 := time.Now()
	dir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, err
	}
	loader, err := modload.New(dir)
	if err != nil {
		return nil, err
	}
	res := resolve.New(loader)
	dirs, err := resolve.PackageDirs(dir)
	if err != nil {
		return nil, err
	}
	for _, extra := range cfg.Dirs {
		abs, err := filepath.Abs(extra)
		if err != nil {
			return nil, err
		}
		more, err := resolve.PackageDirs(abs)
		if err != nil {
			return nil, err
		}
		for _, d := range more {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	hits, err := scan(res, dirs)
	if err != nil {
		return nil, err
	}
	timing("scan", time.Since(t0))

	t0 = time.Now()
	pkgs := make([]*resolve.Package, len(hits))
	errs := make([]error, len(hits))
	var wg sync.WaitGroup
	for i, d := range hits {
		wg.Go(func() { pkgs[i], errs[i] = res.LoadDir(d) })
	}
	wg.Wait()
	for i, err := range errs {
		if errors.Is(err, resolve.ErrNoGoFiles) {
			// Every file is for another GOOS/GOARCH; the package does not
			// exist on this platform.
			pkgs[i] = nil
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	pkgs = slices.DeleteFunc(pkgs, func(p *resolve.Package) bool { return p == nil })
	timing("parse", time.Since(t0))

	t0 = time.Now()
	var diags annot.Diags
	var ops []opEntry
	var general *annot.General
	generalFile := ""
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			fops, fd := fileOperations(res.Fset, f)
			ops = append(ops, fops...)
			diags = append(diags, fd...)
			g, gd, found := fileGeneral(res.Fset, f)
			diags = append(diags, gd...)
			if !found {
				continue
			}
			if general != nil {
				diags = append(diags, annot.Diag{Pos: g.Pos, Msg: "second general info block (@title); the first is in " + generalFile})
				continue
			}
			general, generalFile = g, f.Name
		}
	}
	if general == nil {
		diags = append(diags, annot.Diag{Pos: token.Position{Filename: dir}, Msg: "no general info block found (a comment with @title)"})
		return nil, sortDiags(diags)
	}
	// Keep going after annotation errors so one run reports every problem.

	ops = slices.DeleteFunc(ops, func(e opEntry) bool {
		for _, t := range e.op.Tags {
			if slices.Contains(cfg.ExcludeTags, t) {
				return true
			}
		}
		return false
	})
	sort.SliceStable(ops, func(i, j int) bool {
		a, b := ops[i].op, ops[j].op
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return slices.Index(oas.Methods, a.Method) < slices.Index(oas.Methods, b.Method)
	})

	doc := &oas.Document{OpenAPI: oas.Version, Paths: oas.Paths{}}
	diags = append(diags, annot.CheckGeneral(general)...)
	diags = append(diags, buildInfo(doc, general)...)
	b := schema.NewBuilder(res)
	ids := map[string]*annot.Operation{}
	for _, e := range ops {
		o, d := buildOperation(b, e, general)
		diags = append(diags, d...)
		if o == nil {
			continue
		}
		if prev, dup := ids[o.OperationID]; dup {
			diags = append(diags, annot.Diag{Pos: e.op.Pos, Msg: fmt.Sprintf("operationId %s is also used at %s:%d; add @ID to one of them", o.OperationID, filepath.Join(filepath.Base(filepath.Dir(prev.Pos.Filename)), filepath.Base(prev.Pos.Filename)), prev.Pos.Line)})
			continue
		}
		ids[o.OperationID] = e.op
		item := doc.Paths[e.op.Path]
		if item == nil {
			item = &oas.PathItem{}
			doc.Paths[e.op.Path] = item
		}
		slot := item.Op(e.op.Method)
		if *slot != nil {
			diags = append(diags, annot.Diag{Pos: e.op.Pos, Msg: fmt.Sprintf("%s %s is documented twice", strings.ToUpper(e.op.Method), e.op.Path)})
			continue
		}
		*slot = o
	}
	comps, err := b.Components()
	if err != nil {
		diags = append(diags, asDiag(err))
	}
	if len(diags) > 0 {
		return nil, sortDiags(diags)
	}
	if len(comps) > 0 {
		if doc.Components == nil {
			doc.Components = &oas.Components{}
		}
		doc.Components.Schemas = comps
	}
	requirePresent(doc)
	timing("build", time.Since(t0))
	n := 0
	for _, item := range doc.Paths {
		for _, m := range oas.Methods {
			if *item.Op(m) != nil {
				n++
			}
		}
	}
	return &Result{Doc: doc, Operations: n, GoCommands: loader.GoCommands}, nil
}

// requirePresent marks as required the properties encoding/json always
// writes (schema.Present), in the schemas that only responses use. A schema
// a request can reach keeps the validate and binding rule, since the server
// accepts those properties missing.
func requirePresent(doc *oas.Document) {
	var comps map[string]*oas.Schema
	if doc.Components != nil {
		comps = doc.Components.Schemas
	}
	walk := func(s *oas.Schema, seen map[*oas.Schema]bool, visit func(*oas.Schema)) {
		var rec func(*oas.Schema)
		rec = func(s *oas.Schema) {
			if s == nil || seen[s] {
				return
			}
			seen[s] = true
			visit(s)
			if n := s.RefName(); n != "" {
				rec(comps[n])
			}
			if s.Properties != nil {
				for _, k := range s.Properties.Keys {
					rec(s.Properties.Map[k])
				}
			}
			rec(s.Items)
			rec(s.AdditionalProperties)
			for _, a := range s.AnyOf {
				rec(a)
			}
		}
		rec(s)
	}
	request := map[*oas.Schema]bool{}
	for _, item := range doc.Paths {
		for _, m := range oas.Methods {
			op := *item.Op(m)
			if op == nil {
				continue
			}
			for _, p := range op.Parameters {
				walk(p.Schema, request, func(*oas.Schema) {})
			}
			if op.RequestBody != nil {
				for _, mt := range op.RequestBody.Content {
					walk(mt.Schema, request, func(*oas.Schema) {})
				}
			}
		}
	}
	mark := func(s *oas.Schema) {
		if request[s] || len(s.Present) == 0 || s.Properties == nil {
			return
		}
		var req []string
		for _, k := range s.Properties.Keys {
			if slices.Contains(s.Required, k) || slices.Contains(s.Present, k) {
				req = append(req, k)
			}
		}
		s.Required = req
	}
	done := map[*oas.Schema]bool{}
	for _, item := range doc.Paths {
		for _, m := range oas.Methods {
			if op := *item.Op(m); op != nil {
				for _, code := range oas.SortedKeys(op.Responses) {
					for _, mt := range op.Responses[code].Content {
						walk(mt.Schema, done, mark)
					}
				}
			}
		}
	}
}

// scan reads every Go file under dirs and returns the directories whose files
// contain an annotation marker.
func scan(res *resolve.Resolver, dirs []string) ([]string, error) {
	hit := make([]bool, len(dirs))
	errs := make([]error, len(dirs))
	sem := make(chan struct{}, 32)
	var wg sync.WaitGroup
	for i, d := range dirs {
		sem <- struct{}{} // at most 32 goroutines at a time
		wg.Go(func() {
			defer func() { <-sem }()
			names, err := res.GoFiles(d)
			if err != nil {
				errs[i] = err
				return
			}
			for _, n := range names {
				src, err := os.ReadFile(filepath.Join(d, n))
				if err != nil {
					errs[i] = err
					return
				}
				lower := bytes.ToLower(src)
				for _, m := range markers {
					if bytes.Contains(lower, m) {
						hit[i] = true
						return
					}
				}
			}
		})
	}
	wg.Wait()
	var out []string
	for i, d := range dirs {
		if errs[i] != nil {
			return nil, errs[i]
		}
		if hit[i] {
			out = append(out, d)
		}
	}
	return out, nil
}

func asDiag(err error) annot.Diag {
	if d, ok := err.(annot.Diag); ok {
		return d
	}
	return annot.Diag{Msg: err.Error()}
}

func sortDiags(ds annot.Diags) annot.Diags {
	sort.SliceStable(ds, func(i, j int) bool {
		a, b := ds[i].Pos, ds[j].Pos
		if a.Filename != b.Filename {
			return a.Filename < b.Filename
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Column < b.Column
	})
	return ds
}

// fileOperations returns the operations documented on f's functions, and an
// error for each operation block that is not a function's doc comment.
func fileOperations(fset *token.FileSet, f *resolve.File) ([]opEntry, annot.Diags) {
	var ops []opEntry
	var diags annot.Diags
	docs := map[*ast.CommentGroup]bool{}
	for _, d := range f.AST.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Doc == nil {
			continue
		}
		docs[fd.Doc] = true
		for _, l := range annot.NoSpaceLines(fset, fd.Doc) {
			diags = append(diags, annot.Diag{Pos: l.Pos, Msg: fmt.Sprintf("//@%s: write // @%s with a space after // (unswag migrate swag adds it)", l.Key, l.Key)})
		}
		lines := annot.Lines(fset, fd.Doc)
		if annot.Classify(lines) != annot.KindOperation {
			// Response keys without @Router: a misspelt or missing
			// @Router would otherwise drop the operation silently.
			if i := slices.IndexFunc(lines, func(l annot.Line) bool { return annot.IsResponseKey(l.Key) }); i >= 0 {
				diags = append(diags, annot.Diag{Pos: lines[i].Pos, Msg: fmt.Sprintf("@%s without @Router: %s is not documented", lines[i].Key, fd.Name.Name)})
			}
			continue
		}
		op, ds := annot.ParseOperation(fd.Name.Name, fset.Position(fd.Pos()), lines)
		diags = append(diags, ds...)
		if len(ds) == 0 {
			ops = append(ops, opEntry{op, f})
		}
	}
	for _, cg := range f.AST.Comments {
		if docs[cg] {
			continue
		}
		lines := annot.Lines(fset, cg)
		if annot.Classify(lines) == annot.KindOperation {
			diags = append(diags, annot.Diag{Pos: lines[0].Pos, Msg: "operation block is not the doc comment of a function (remove the blank line between it and the func?)"})
		}
	}
	return ops, diags
}

// fileGeneral collects the general info block of f; see annot.GeneralGroups.
func fileGeneral(fset *token.FileSet, f *resolve.File) (*annot.General, annot.Diags, bool) {
	groups, found := annot.GeneralGroups(f.AST)
	if !found {
		return nil, nil, false
	}
	g := &annot.General{}
	var diags annot.Diags
	for _, cg := range groups {
		lines := annot.Lines(fset, cg)
		if g.Pos.Filename == "" {
			g.Pos = lines[0].Pos
		}
		diags = append(diags, annot.ParseGeneral(g, lines)...)
	}
	return g, diags, true
}

func buildInfo(doc *oas.Document, g *annot.General) annot.Diags {
	var diags annot.Diags
	if g.Title == "" || g.Version == "" {
		diags = append(diags, annot.Diag{Pos: g.Pos, Msg: "general info needs @title and @version"})
	}
	doc.Info = oas.Info{
		Title:          g.Title,
		Description:    g.Description,
		TermsOfService: g.TermsOfService,
		Version:        g.Version,
	}
	if g.ContactName != "" || g.ContactURL != "" || g.ContactEmail != "" {
		doc.Info.Contact = &oas.Contact{Name: g.ContactName, URL: g.ContactURL, Email: g.ContactEmail}
	}
	if g.LicenseName != "" {
		doc.Info.License = &oas.License{Name: g.LicenseName, URL: g.LicenseURL}
	}
	if g.ExternalDocs.URL != "" {
		doc.ExternalDocs = &oas.ExternalDocs{Description: g.ExternalDocs.Description, URL: g.ExternalDocs.URL}
	}
	switch {
	case g.Host != "":
		schemes := g.Schemes
		if len(schemes) == 0 {
			schemes = []string{"https"}
		}
		for _, s := range schemes {
			doc.Servers = append(doc.Servers, oas.Server{URL: s + "://" + g.Host + g.BasePath})
		}
	case g.BasePath != "":
		doc.Servers = []oas.Server{{URL: g.BasePath}}
	}
	for _, t := range g.Tags {
		tag := oas.Tag{Name: t.Name, Description: t.Description}
		if t.Docs.URL != "" {
			tag.ExternalDocs = &oas.ExternalDocs{Description: t.Docs.Description, URL: t.Docs.URL}
		}
		doc.Tags = append(doc.Tags, tag)
	}
	for i, req := range g.GlobalSecurity {
		for _, name := range oas.SortedKeys(req) {
			if !slices.ContainsFunc(g.Security, func(s annot.SecurityScheme) bool { return s.Name == name }) {
				diags = append(diags, annot.Diag{Pos: g.GlobalSecurityPos[i], Msg: fmt.Sprintf("@security %s: no @securityDefinitions with that name", name)})
			}
		}
		doc.Security = append(doc.Security, req)
	}
	tags := map[string]bool{}
	for _, t := range g.Tags {
		if tags[t.Name] {
			diags = append(diags, annot.Diag{Pos: g.Pos, Msg: fmt.Sprintf("@tag.name %s is declared twice", t.Name)})
		}
		tags[t.Name] = true
	}
	if len(g.Security) > 0 {
		doc.Components = &oas.Components{SecuritySchemes: map[string]*oas.SecurityScheme{}}
		for _, s := range g.Security {
			if _, dup := doc.Components.SecuritySchemes[s.Name]; dup {
				diags = append(diags, annot.Diag{Pos: s.Pos, Msg: fmt.Sprintf("security scheme %s is defined twice", s.Name)})
			}
			if !schemeName.MatchString(s.Name) {
				diags = append(diags, annot.Diag{Pos: s.Pos, Msg: fmt.Sprintf("security scheme name %q may only contain letters, digits, '.', '-' and '_'", s.Name)})
			}
			ss := &oas.SecurityScheme{Description: s.Description}
			switch s.Kind {
			case "apikey":
				ss.Type, ss.Name, ss.In = "apiKey", s.ParamName, s.In
			case "basic":
				ss.Type, ss.Scheme = "http", "basic"
			case "bearer":
				ss.Type, ss.Scheme = "http", "bearer"
			}
			doc.Components.SecuritySchemes[s.Name] = ss
		}
	}
	return diags
}

var (
	pathParam  = regexp.MustCompile(`\{([^}]+)\}`)
	schemeName = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

func buildOperation(b *schema.Builder, e opEntry, g *annot.General) (*oas.Operation, annot.Diags) {
	op := e.op
	var diags annot.Diags
	bad := func(pos token.Position, format string, args ...any) {
		diags = append(diags, annot.Diag{Pos: pos, Msg: fmt.Sprintf(format, args...)})
	}
	o := &oas.Operation{
		Tags:        op.Tags,
		Summary:     op.Summary,
		Description: op.Description,
		OperationID: op.ID,
		Deprecated:  op.Deprecated,
		Responses:   map[string]*oas.Response{},
	}
	if o.OperationID == "" {
		o.OperationID, o.DefaultID = op.Func, true
	}
	accept := op.Accept
	if len(accept) == 0 {
		accept = []string{"application/json"}
	}
	produce := op.Produce
	if len(produce) == 0 {
		produce = []string{"application/json"}
	}

	declared := map[string]bool{}
	for _, m := range pathParam.FindAllStringSubmatch(op.Path, -1) {
		declared[m[1]] = true
	}
	var form *oas.Schema
	formMime := ""
	formEnc := map[string]*oas.Encoding{}
	seen := map[string]token.Position{}
	for _, p := range op.Params {
		key := p.In + " " + p.Name
		if p.In == "formData" || p.In == "body" {
			key = "body " + p.Name
		}
		if prev, dup := seen[key]; dup {
			bad(p.Pos, "parameter %s (%s) is documented twice (also at line %d)", p.Name, p.In, prev.Line)
			continue
		}
		seen[key] = p.Pos
		s, err := b.FromAnnotation(e.file, p.Type, p.Pos)
		if err != nil {
			diags = append(diags, asDiag(err))
			continue
		}
		if err := applyParamAttrs(b, s, p); err != nil {
			bad(p.Pos, "@Param %s: %v", p.Name, err)
			continue
		}
		if _, ok := p.Attrs["collectionFormat"]; ok && ((p.In != "query" && p.In != "formData") || b.JSONType(s) != "array") {
			bad(p.Pos, "@Param %s: collectionFormat applies to query and formData arrays only", p.Name)
			continue
		}
		switch p.In {
		case "body":
			if o.RequestBody != nil {
				bad(p.Pos, "more than one body parameter")
				continue
			}
			// Only JSON and forms carry objects; a body under another
			// media type (text/plain, application/octet-stream) is text or
			// bytes, which is what the client can send.
			if t := b.JSONType(s); t != "string" && !slices.ContainsFunc(accept, isJSONMedia) && slices.ContainsFunc(accept, func(m string) bool {
				return !isJSONMedia(m) && m != "application/x-www-form-urlencoded" && m != "multipart/form-data"
			}) {
				bad(p.Pos, "@Param %s: a %s body is sent as text or bytes, so its type must be string or file (or @Accept json)", p.Name, strings.Join(accept, ", "))
				continue
			}
			// A form body is a struct whose fields are what formData
			// parameters may be.
			// The client sends JSON when the body offers it.
			if slices.ContainsFunc(accept, isFormMedia) && !slices.ContainsFunc(accept, isJSONMedia) && !formStruct(b, s) {
				bad(p.Pos, "@Param %s: a form body must be a struct whose fields are scalars, files, or arrays of them", p.Name)
				continue
			}
			o.RequestBody = &oas.RequestBody{Description: p.Desc, Required: p.Required, Content: map[string]*oas.MediaType{}, Name: p.Name}
			for _, m := range accept {
				o.RequestBody.Content[m] = &oas.MediaType{Schema: s}
			}
		case "formData":
			if !simpleParam(b, s, false) {
				bad(p.Pos, "@Param %s: a formData field must be a scalar, a file, or an array of them", p.Name)
				continue
			}
			if form == nil {
				form = &oas.Schema{Type: oas.Types{"object"}, Properties: &oas.Properties{}}
				formMime = "application/x-www-form-urlencoded"
				if slices.Contains(accept, "multipart/form-data") {
					formMime = "multipart/form-data"
				}
			}
			if p.Type == "file" || p.Type == "[]file" {
				formMime = "multipart/form-data"
			}
			if p.Desc != "" {
				s.Description = p.Desc
			}
			form.Properties.Set(p.Name, s)
			if p.Attrs["collectionFormat"] == "csv" {
				f := false
				formEnc[p.Name] = &oas.Encoding{Style: "form", Explode: &f}
			}
			if p.Required {
				form.Required = append(form.Required, p.Name)
			}
		default:
			if !simpleParam(b, s, p.In == "query") {
				bad(p.Pos, "@Param %s: a %s parameter must be a scalar, an array of scalars, or (in query) a map of scalars; list a struct's fields as separate parameters", p.Name, p.In)
				continue
			}
			if p.In == "path" {
				if !declared[p.Name] {
					bad(p.Pos, "path parameter %s is not in the route %s", p.Name, op.Path)
					continue
				}
				delete(declared, p.Name)
			}
			param := &oas.Parameter{Name: p.Name, In: p.In, Description: p.Desc, Required: p.Required, Schema: s}
			if cf, ok := p.Attrs["collectionFormat"]; ok {
				if cf == "csv" {
					f := false
					param.Explode = &f
				}
			}
			o.Parameters = append(o.Parameters, param)
		}
	}
	if form != nil {
		if o.RequestBody != nil {
			bad(op.Pos, "an operation cannot have both a body parameter and formData parameters")
		} else {
			mt := &oas.MediaType{Schema: form}
			if len(formEnc) > 0 {
				mt.Encoding = formEnc
			}
			o.RequestBody = &oas.RequestBody{Required: len(form.Required) > 0, Content: map[string]*oas.MediaType{formMime: mt}}
		}
	}
	for _, name := range oas.SortedKeys(declared) {
		bad(op.Pos, "route %s has {%s} but no `@Param %s path ...`", op.Path, name, name)
	}

	byCode := map[string][]annot.Response{}
	var codes []string
	for _, r := range op.Responses {
		if byCode[r.Code] == nil {
			codes = append(codes, r.Code)
		}
		byCode[r.Code] = append(byCode[r.Code], r)
	}
	for _, code := range codes {
		resp, d := buildResponse(b, e.file, code, byCode[code], produce)
		diags = append(diags, d...)
		if resp != nil {
			o.Responses[code] = resp
		}
	}
	if len(o.Responses) == 0 {
		bad(op.Pos, "operation %s has no @Success, @Failure or @Response", o.OperationID)
	}
	for _, h := range op.Headers {
		s := schema.Primitive(h.Kind)
		if s == nil {
			bad(h.Pos, "@Header: unknown kind {%s}", h.Kind)
			continue
		}
		hdr := &oas.Header{Description: h.Desc, Schema: s}
		for code, resp := range o.Responses {
			if h.Code != "all" && h.Code != code {
				continue
			}
			if resp.Headers == nil {
				resp.Headers = map[string]*oas.Header{}
			}
			resp.Headers[h.Name] = hdr
		}
		if h.Code != "all" && o.Responses[h.Code] == nil {
			bad(h.Pos, "@Header for undocumented response %s", h.Code)
		}
	}
	if op.NoSecurity {
		if len(op.Security) > 0 {
			bad(op.Pos, "an empty @Security (no credentials) together with other @Security lines")
		}
		o.Security = []map[string][]string{}
	}
	for _, req := range op.Security {
		for _, name := range oas.SortedKeys(req) {
			if !slices.ContainsFunc(g.Security, func(s annot.SecurityScheme) bool { return s.Name == name }) {
				bad(op.Pos, "@Security %s: no @securityDefinitions with that name", name)
			}
		}
		o.Security = append(o.Security, req)
	}
	if len(diags) > 0 {
		return nil, diags
	}
	return o, nil
}

// buildResponse merges the lines documenting one status code. Several lines
// for one code are allowed when they describe different media types: a
// {file} line takes the non-JSON @Produce types, the others take the JSON
// and text types.
func buildResponse(b *schema.Builder, f *resolve.File, code string, lines []annot.Response, produce []string) (*oas.Response, annot.Diags) {
	var diags annot.Diags
	resp := &oas.Response{}
	if code == "default" {
		resp.Failure = !slices.ContainsFunc(lines, func(r annot.Response) bool { return !r.Failure })
	}
	var descs []string
	for _, r := range lines {
		if r.Desc != "" {
			descs = append(descs, r.Desc)
		}
	}
	resp.Description = strings.Join(descs, "\n")
	if resp.Description == "" {
		if n, err := strconv.Atoi(code); err == nil {
			resp.Description = http.StatusText(n)
		} else {
			resp.Description = "Default response"
		}
	}
	owner := map[string]token.Position{}
	for _, r := range lines {
		var s *oas.Schema
		if r.Kind != "" && (code == "204" || code == "205" || code == "304") {
			diags = append(diags, annot.Diag{Pos: r.Pos, Msg: fmt.Sprintf("response %s has no body; drop the {%s} type (unswag migrate swag does)", code, r.Kind)})
			continue
		}
		switch r.Kind {
		case "":
			if len(lines) > 1 {
				diags = append(diags, annot.Diag{Pos: r.Pos, Msg: fmt.Sprintf("response %s is documented twice", code)})
			}
			continue
		case "object":
			var err error
			s, err = b.FromAnnotation(f, r.Type, r.Pos)
			if err != nil {
				diags = append(diags, asDiag(err))
				continue
			}
		case "array":
			items, err := b.FromAnnotation(f, r.Type, r.Pos)
			if err != nil {
				diags = append(diags, asDiag(err))
				continue
			}
			s = &oas.Schema{Type: oas.Types{"array"}, Items: items}
		default:
			s = schema.Primitive(r.Kind)
		}
		var mimes []string
		for _, m := range produce {
			if fits(r.Kind, m, r.Failure) {
				mimes = append(mimes, m)
			}
		}
		if len(mimes) == 0 && r.Kind != "file" {
			// A JSON error body on a binary endpoint (`@Produce png` with
			// `@Failure 404 {object} Error`) is application/json.
			mimes = []string{"application/json"}
		}
		if len(mimes) == 0 {
			diags = append(diags, annot.Diag{Pos: r.Pos, Msg: fmt.Sprintf("response %s: {file} needs a binary @Produce type (have %s)", code, strings.Join(produce, ", "))})
			continue
		}
		if resp.Content == nil {
			resp.Content = map[string]*oas.MediaType{}
		}
		for _, m := range mimes {
			if prev, dup := owner[m]; dup {
				diags = append(diags, annot.Diag{Pos: r.Pos, Msg: fmt.Sprintf("response %s %s is documented twice (also at line %d)", code, m, prev.Line)})
				continue
			}
			owner[m] = r.Pos
			resp.Content[m] = &oas.MediaType{Schema: s}
		}
	}
	return resp, diags
}

func isFormMedia(m string) bool {
	return m == "application/x-www-form-urlencoded" || m == "multipart/form-data"
}

func formStruct(b *schema.Builder, s *oas.Schema) bool {
	d := b.Deref(s)
	if d.Type.NonNull() != "object" || d.Properties.Len() == 0 || d.AdditionalProperties != nil {
		return false
	}
	for _, k := range d.Properties.Keys {
		if !simpleParam(b, d.Properties.Map[k], false) {
			return false
		}
	}
	return true
}

func isJSONMedia(m string) bool { return m == "application/json" || strings.HasSuffix(m, "+json") }

// textual reports whether a media type carries JSON, XML or text rather
// than opaque bytes.
func textual(m string) bool {
	return m == "application/json" || strings.HasSuffix(m, "+json") || strings.HasPrefix(m, "text/") ||
		m == "application/xml" || strings.HasSuffix(m, "+xml") ||
		m == "application/x-ndjson" || m == "application/x-json-stream"
}

// fits reports whether a response of the given kind can use media type m:
// {file} takes binary types, {string} any type, and the other kinds the
// JSON, XML and text types. {object} and {array} are not plain text or
// HTML, and an error object is not an event stream either: only a success
// streams objects.
func fits(kind, m string, failure bool) bool {
	switch kind {
	case "file":
		return !textual(m)
	case "string":
		return true
	case "object", "array":
		if m == "text/event-stream" {
			return !failure
		}
		return textual(m) && !strings.HasPrefix(m, "text/")
	}
	return textual(m)
}

// simpleParam reports whether a parameter schema fits a URL, header or
// cookie value: a scalar, an array of scalars, or, in a query, a map of
// scalars (one query value per key).
func simpleParam(b *schema.Builder, s *oas.Schema, query bool) bool {
	// A nullable reference, anyOf [X, null], is X here.
	unnull := func(s *oas.Schema) *oas.Schema {
		if s != nil && len(s.AnyOf) == 2 {
			for i, a := range s.AnyOf {
				// The null member is {type: null}; a reference may not be
				// filled in yet while the document is built.
				if len(a.Type) == 1 && a.Type[0] == "null" {
					return s.AnyOf[1-i]
				}
			}
		}
		return s
	}
	s = unnull(s)
	scalar := func(s *oas.Schema) bool {
		s = unnull(s)
		if s == nil {
			return false
		}
		switch b.JSONType(s) {
		case "string", "integer", "number", "boolean":
			return true
		}
		return false
	}
	switch b.JSONType(s) {
	case "array":
		return s.Items != nil && scalar(s.Items)
	case "object":
		return query && s.Properties.Len() == 0 && s.AdditionalProperties != nil && scalar(s.AdditionalProperties)
	}
	return scalar(s)
}

func applyParamAttrs(b *schema.Builder, s *oas.Schema, p annot.Param) error {
	typ := b.JSONType(s)
	elem := typ
	// Constraints on an array or map apply to its elements, where JSON
	// Schema gives them effect.
	target := s
	if typ == "array" && s.Items != nil {
		elem, target = b.JSONType(s.Items), s.Items
	} else if typ == "object" && s.AdditionalProperties != nil {
		elem, target = b.JSONType(s.AdditionalProperties), s.AdditionalProperties
	}
	for _, k := range []string{"enums", "default", "example", "minimum", "maximum", "minlength", "maxlength", "format"} {
		v, ok := p.Attrs[k]
		if !ok {
			continue
		}
		switch k {
		case "enums":
			for part := range strings.SplitSeq(v, ",") {
				x, err := schema.ParseValue(strings.TrimSpace(part), elem, "")
				if err != nil {
					return fmt.Errorf("enums: %v", err)
				}
				target.Enum = append(target.Enum, x)
			}
		case "default", "example":
			x, err := schema.ParseValue(v, typ, elem)
			if err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
			if k == "default" {
				s.Default = x
			} else {
				s.Examples = []any{x}
			}
		case "minimum", "maximum":
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
			if k == "minimum" {
				target.Minimum = &f
			} else {
				target.Maximum = &f
			}
		case "minlength", "maxlength":
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
			if n < 0 {
				return fmt.Errorf("%s: a length cannot be negative", k)
			}
			if k == "minlength" {
				target.MinLength = &n
			} else {
				target.MaxLength = &n
			}
		case "format":
			target.Format = v
		}
	}
	return nil
}
