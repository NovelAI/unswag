package annot

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/novelai/slopapi/internal/oas"
)

var statusCode = regexp.MustCompile(`^[1-5][0-9][0-9]$`)

// Operation is one annotated handler.
type Operation struct {
	Func        string // Go function name
	Pos         token.Position
	ID          string
	Summary     string
	Description string
	Tags        []string
	Accept      []string
	Produce     []string
	Params      []Param
	Responses   []Response
	Headers     []Header
	Security    []SecurityReq
	// NoSecurity is set by an empty @Security line: the operation needs no
	// credentials, whatever the general @security says.
	NoSecurity bool
	Deprecated bool
	Path       string
	Method     string // lower case
}

// Param is one @Param line.
type Param struct {
	Name     string
	In       string // path, query, header, cookie, body, formData
	Type     string // Go-like type expression or swag primitive
	Required bool
	Desc     string
	Attrs    map[string]string // default, enums, minimum, ... (raw text)
	Pos      token.Position
}

// Response is one @Success, @Failure or @Response line.
type Response struct {
	Code    string // "200" or "default"
	Kind    string // "object", "array", "string", "file", ... or "" when no schema
	Type    string // type expression, "" when Kind is a primitive or empty
	Desc    string
	Pos     token.Position
	Failure bool // from @Failure: a "default" response then describes errors
}

// Header is one @Header line.
type Header struct {
	Code string // status code, or "all"
	Kind string
	Name string
	Desc string
	Pos  token.Position
}

// SecurityReq is one @Security line: all listed schemes are required together.
type SecurityReq map[string][]string

// General is the general API information block.
type General struct {
	Pos            token.Position
	Title          string
	Version        string
	Description    string
	TermsOfService string
	ContactName    string
	ContactURL     string
	ContactEmail   string
	LicenseName    string
	LicenseURL     string
	Host           string
	BasePath       string
	Schemes        []string
	ExternalDocs   ExternalDocs
	Tags           []Tag
	// GlobalSecurity is the general @security lines: the requirements of
	// every operation without its own @Security.
	GlobalSecurity    []SecurityReq
	GlobalSecurityPos []token.Position // the line of each requirement
	Security          []SecurityScheme
}

// ExternalDocs is @externalDocs.description and @externalDocs.url.
type ExternalDocs struct{ Description, URL string }

// Tag is @tag.name and its attributes.
type Tag struct {
	Name, Description string
	Docs              ExternalDocs
}

// SecurityScheme is a @securityDefinitions.* entry.
type SecurityScheme struct {
	Kind        string // apikey, basic, bearer
	Name        string // scheme name used by @Security
	In          string // apikey: header, query, cookie
	ParamName   string // apikey: header/query/cookie name
	Description string
	Pos         token.Position
}

var opKeys = []string{
	"Summary", "Description", "Tags", "Accept", "Produce", "Param", "Success",
	"Failure", "Response", "Header", "Security", "ID", "Deprecated", "Router",
}

var generalKeys = []string{
	"title", "version", "description", "termsOfService", "contact.name",
	"contact.url", "contact.email", "license.name", "license.url", "host",
	"BasePath", "schemes", "tag.name", "tag.description", "tag.docs.url",
	"tag.docs.description", "securityDefinitions.apikey",
	"securityDefinitions.basic", "securityDefinitions.bearer", "in", "name",
	"externalDocs.description", "externalDocs.url", "security",
}

// aliases maps lower-cased spellings that swag accepts to the canonical key.
var opAliases = map[string]string{
	"produces": "Produce",
	"accepts":  "Accept",
}

// Lines returns the annotation lines of a comment group.
func Lines(fset *token.FileSet, cg *ast.CommentGroup) []Line {
	if cg == nil {
		return nil
	}
	var out []Line
	for _, c := range cg.List {
		key, body, ok := SplitLine(c.Text)
		if !ok {
			continue
		}
		pos := fset.Position(c.Slash)
		pos.Column += strings.Index(c.Text, "@")
		out = append(out, Line{Key: key, Body: body, Pos: pos})
	}
	return out
}

// TypeComments returns the doc and line comments of f's type declarations.
func TypeComments(f *ast.File) map[*ast.CommentGroup]bool {
	out := map[*ast.CommentGroup]bool{}
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.TYPE {
			out[gd.Doc] = true
			for _, s := range gd.Specs {
				out[s.(*ast.TypeSpec).Doc] = true
				out[s.(*ast.TypeSpec).Comment] = true
			}
		}
	}
	return out
}

// GeneralGroups returns the comment groups of f that form the general info
// block, in source order, and whether f holds the block, which is when one of
// them has a @title key. A group qualifies when it has at least one general
// key (in any case, so that misspellings are reported) and is not an
// operation block, not inside a function body, and not the comment of a
// type, field, var or const. Function docs qualify: swag puts the general
// info above main.
//
// gen, fmt and migrate all use this one rule.
func GeneralGroups(f *ast.File) ([]*ast.CommentGroup, bool) {
	excluded := TypeComments(f)
	var bodies [][2]token.Pos
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.GenDecl:
			if n.Tok != token.IMPORT {
				excluded[n.Doc] = true
			}
		case *ast.ValueSpec:
			excluded[n.Doc], excluded[n.Comment] = true, true
		case *ast.Field:
			excluded[n.Doc], excluded[n.Comment] = true, true
		case *ast.BlockStmt:
			bodies = append(bodies, [2]token.Pos{n.Lbrace, n.Rbrace})
			return false
		}
		return true
	})
	var groups []*ast.CommentGroup
	title := false
	for _, cg := range f.Comments {
		if excluded[cg] || slices.ContainsFunc(bodies, func(b [2]token.Pos) bool { return cg.Pos() > b[0] && cg.Pos() < b[1] }) {
			continue
		}
		general, router, hasTitle, opOnly := false, false, false, false
		for _, c := range cg.List {
			k, _, ok := SplitLine(c.Text)
			if !ok {
				continue
			}
			router = router || strings.EqualFold(k, "router")
			// A key that looks like a general key counts too, so that a
			// misspelt one in a group of its own is reported, not skipped.
			general = general || IsGeneralKey(k) || generalLike(k)
			hasTitle = hasTitle || strings.EqualFold(k, "title")
			opOnly = opOnly || IsResponseKey(k) || strings.EqualFold(k, "param") || strings.EqualFold(k, "summary")
		}
		// A handler doc with a broken @Router is still an operation block,
		// not part of the general info: it has operation-only keys.
		if general && !router && !opOnly {
			groups = append(groups, cg)
			title = title || hasTitle
		}
	}
	if !title {
		return nil, false
	}
	return groups, true
}

// generalLike reports whether an unknown key looks like a general key: a
// near misspelling (@lisence.name), a general key with a suffix
// (@hostname), a dotted key, or a swag general key slopapi does not take
// (@accept, @produce, @query.collection.format, @x-...). A free-text
// comment such as "// @someone wrote this" does not.
func generalLike(key string) bool {
	if _, op := Canonical(key, false); op {
		return false
	}
	l := strings.ToLower(key)
	if strings.Contains(l, ".") || strings.HasPrefix(l, "x-") || l == "accept" || l == "produce" || canonicalHint(key, generalKeys, false) != "" {
		return true
	}
	for _, k := range generalKeys {
		if len(k) >= 4 && strings.HasPrefix(l, strings.ToLower(k)) {
			return true
		}
	}
	return false
}

// NoSpaceLines returns the lines of cg written as //@Key, without the space
// slopapi requires after //, whose key slopapi knows. swag reads them; they
// are reported rather than ignored.
func NoSpaceLines(fset *token.FileSet, cg *ast.CommentGroup) []Line {
	if cg == nil {
		return nil
	}
	var out []Line
	for _, c := range cg.List {
		rest, ok := strings.CutPrefix(c.Text, "//@")
		if !ok {
			continue
		}
		key, _, _ := strings.Cut(rest, " ")
		key, _, _ = strings.Cut(key, "\t")
		if _, known := Canonical(key, false); known || IsGeneralKey(key) {
			out = append(out, Line{Key: key, Pos: fset.Position(c.Slash + 2)}) // at the @
		}
	}
	return out
}

// Kind classifies a comment group.
type Kind int

const (
	KindNone Kind = iota
	KindOperation
)

// Classify reports whether lines form an operation block (they have a
// @Router key, in any case). The general block is found by GeneralGroups.
func Classify(lines []Line) Kind {
	for _, l := range lines {
		if strings.EqualFold(l.Key, "router") {
			return KindOperation
		}
	}
	return KindNone
}

// IsResponseKey reports whether key, in any case, is @Success, @Failure or
// @Response: a function doc with one of these but no @Router is a broken
// operation block rather than prose.
func IsResponseKey(key string) bool {
	return strings.EqualFold(key, "success") || strings.EqualFold(key, "failure") || strings.EqualFold(key, "response")
}

func canonicalHint(key string, keys []string, aliases bool) string {
	l := strings.ToLower(key)
	if a, ok := opAliases[l]; ok && aliases {
		return a
	}
	for _, k := range keys {
		if strings.ToLower(k) == l {
			return k
		}
	}
	best, bestD := "", 3
	for _, k := range keys {
		if d := editDistance(l, strings.ToLower(k)); d < bestD {
			best, bestD = k, d
		}
	}
	return best
}

func unknownKey(l Line, keys []string, where string) Diag {
	if where == "general" {
		switch l.Key {
		case "in", "name":
			return Diag{l.Pos, fmt.Sprintf("@%s belongs directly after a @securityDefinitions line", l.Key)}
		case "tag.description", "tag.docs.url", "tag.docs.description":
			return Diag{l.Pos, fmt.Sprintf("@%s belongs directly after a @tag.name line", l.Key)}
		}
		keys = slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return k == "in" || k == "name" || strings.HasPrefix(k, "tag.d") })
	}
	if h := canonicalHint(l.Key, keys, where != "general"); h != "" {
		return Diag{l.Pos, fmt.Sprintf("unknown %s key @%s; use @%s", where, l.Key, h)}
	}
	return Diag{l.Pos, fmt.Sprintf("unknown %s key @%s", where, l.Key)}
}

// ParseOperation parses the annotation lines of a function's doc comment.
func ParseOperation(funcName string, pos token.Position, lines []Line) (*Operation, Diags) {
	op := &Operation{Func: funcName, Pos: pos}
	var diags Diags
	var desc []string
	routers := 0
	once := map[string]token.Position{}
	for _, l := range lines {
		bad := func(format string, args ...any) {
			diags = append(diags, Diag{l.Pos, fmt.Sprintf("@%s: ", l.Key) + fmt.Sprintf(format, args...)})
		}
		switch l.Key {
		case "Summary", "ID":
			if prev, dup := once[l.Key]; dup {
				bad("only one @%s is allowed (the first is at line %d)", l.Key, prev.Line)
				continue
			}
			once[l.Key] = l.Pos
		}
		switch l.Key {
		case "Summary":
			op.Summary = l.Body
		case "Description":
			desc = append(desc, l.Body)
		case "Tags":
			op.Tags = append(op.Tags, splitList(l.Body)...)
		case "Accept", "Produce":
			list, err := MimeList(l.Body)
			if err != "" {
				bad("%s", err)
				continue
			}
			target := &op.Accept
			if l.Key == "Produce" {
				target = &op.Produce
			}
			for _, m := range list {
				if !slices.Contains(*target, m) { // json and application/json are one type
					*target = append(*target, m)
				}
			}
		case "ID":
			if strings.ContainsAny(l.Body, " \t") || l.Body == "" {
				bad("want a single identifier")
				continue
			}
			op.ID = l.Body
		case "Deprecated":
			op.Deprecated = true
		case "Router":
			routers++
			f := Fields(l.Body)
			if len(f) != 2 || !strings.HasPrefix(f[1], "[") || !strings.HasSuffix(f[1], "]") {
				bad("want `/path [method]`")
				continue
			}
			op.Path = f[0]
			if !strings.HasPrefix(op.Path, "/") {
				bad("path %q must start with /", op.Path)
			}
			op.Method = strings.ToLower(f[1][1 : len(f[1])-1])
			if !slices.Contains(oas.Methods, op.Method) {
				bad("unknown method %q", op.Method)
			}
		case "Param":
			p, err := parseParam(l)
			if err != "" {
				bad("%s", err)
				continue
			}
			op.Params = append(op.Params, p)
		case "Success", "Failure", "Response":
			rs, err := parseResponse(l)
			if err != "" {
				bad("%s", err)
				continue
			}
			op.Responses = append(op.Responses, rs...)
		case "Header":
			hs, err := parseHeader(l)
			if err != "" {
				bad("%s", err)
				continue
			}
			op.Headers = append(op.Headers, hs...)
		case "Security":
			if l.Body == "" {
				op.NoSecurity = true
				continue
			}
			req, err := parseSecurity(l.Body)
			if err != "" {
				bad("%s", err)
				continue
			}
			op.Security = append(op.Security, req)
		default:
			diags = append(diags, unknownKey(l, opKeys, "operation"))
		}
	}
	if routers > 1 {
		diags = append(diags, Diag{pos, "more than one @Router; split the handler or document one path"})
	}
	op.Description = strings.Join(desc, "\n")
	return op, diags
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var mimeAliases = map[string]string{
	"json":                  "application/json",
	"xml":                   "text/xml",
	"plain":                 "text/plain",
	"html":                  "text/html",
	"mpfd":                  "multipart/form-data",
	"x-www-form-urlencoded": "application/x-www-form-urlencoded",
	"json-api":              "application/vnd.api+json",
	"json-stream":           "application/x-json-stream",
	"octet-stream":          "application/octet-stream",
	"png":                   "image/png",
	"jpeg":                  "image/jpeg",
	"gif":                   "image/gif",
	"event-stream":          "text/event-stream",
}

// MimeList expands a comma-separated list of media types and swag's aliases
// (json, mpfd, ...). A word that is neither an alias nor type/subtype is an
// error, so a misspelling such as "jsno" is reported.
func MimeList(s string) ([]string, string) {
	out := splitList(s)
	for i, m := range out {
		if a, ok := mimeAliases[m]; ok {
			out[i] = a
			continue
		}
		if typ, sub, ok := strings.Cut(m, "/"); !ok || typ == "" || sub == "" {
			return nil, fmt.Sprintf("unknown media type %q (want type/subtype or an alias such as json)", m)
		}
	}
	return out, ""
}

var paramIn = []string{"path", "query", "header", "cookie", "body", "formData"}

func parseParam(l Line) (Param, string) {
	f := Fields(l.Body)
	if len(f) < 4 {
		return Param{}, "want `name in type required \"description\"`"
	}
	p := Param{Name: f[0], In: f[1], Type: f[2], Pos: l.Pos, Attrs: map[string]string{}}
	if !slices.Contains(paramIn, p.In) {
		return Param{}, fmt.Sprintf("unknown parameter location %q (want one of %s)", p.In, strings.Join(paramIn, ", "))
	}
	// Only true and false: swag reads other spellings (1, t, TRUE)
	// differently from strconv.ParseBool, so they are not guessed at.
	if f[3] != "true" && f[3] != "false" {
		return Param{}, fmt.Sprintf("required must be true or false, got %q", f[3])
	}
	p.Required = f[3] == "true"
	rest := f[4:]
	if len(rest) > 0 && strings.HasPrefix(rest[0], `"`) {
		p.Desc = Unquote(rest[0])
		rest = rest[1:]
	}
	for _, a := range rest {
		open := strings.IndexByte(a, '(')
		if open <= 0 || !strings.HasSuffix(a, ")") {
			return Param{}, fmt.Sprintf("unexpected %q; attributes look like name(value)", a)
		}
		name := a[:open]
		if !slices.Contains(paramAttrs, name) {
			if canon, ok := CanonicalAttr(name); ok {
				return Param{}, fmt.Sprintf("unknown attribute %q; use %s", name, canon)
			}
			return Param{}, fmt.Sprintf("unknown attribute %q", name)
		}
		p.Attrs[name] = a[open+1 : len(a)-1]
	}
	if cf, ok := p.Attrs["collectionFormat"]; ok && cf != "csv" && cf != "multi" {
		return Param{}, fmt.Sprintf("collectionFormat(%s) is not supported (want csv or multi)", cf)
	}
	if p.In == "path" && !p.Required {
		return Param{}, "path parameters must be required"
	}
	return p, ""
}

var paramAttrs = []string{
	"default", "enums", "minimum", "maximum", "minlength", "maxlength",
	"format", "example", "collectionFormat",
}

func parseResponse(l Line) ([]Response, string) {
	f := Fields(l.Body)
	if len(f) == 0 {
		return nil, "want `code [{kind} type] [\"description\"]`"
	}
	codes := splitList(f[0])
	for _, c := range codes {
		if c == "default" {
			continue
		}
		if !statusCode.MatchString(c) {
			return nil, fmt.Sprintf("bad status code %q (want three digits, 100 to 599, or default)", c)
		}
	}
	r := Response{Pos: l.Pos, Failure: l.Key == "Failure"}
	rest := f[1:]
	if len(rest) > 0 && strings.HasPrefix(rest[0], "{") {
		r.Kind = strings.TrimSuffix(strings.TrimPrefix(rest[0], "{"), "}")
		rest = rest[1:]
		switch r.Kind {
		case "object", "array":
			if len(rest) == 0 || strings.HasPrefix(rest[0], `"`) {
				return nil, fmt.Sprintf("{%s} needs a type", r.Kind)
			}
			// interface{} is the empty interface, not a composed type.
			r.Type = strings.ReplaceAll(rest[0], "interface{}", "any")
			rest = rest[1:]
			if strings.ContainsAny(r.Type, "{}") {
				return nil, fmt.Sprintf("composed response types like %q are not supported", r.Type)
			}
		case "string", "integer", "number", "boolean", "file":
			// swag writes `{string} string` and `{file} file`; a type name
			// after a primitive kind would be ignored, so reject it.
			if len(rest) > 0 && !strings.HasPrefix(rest[0], `"`) {
				t := rest[0]
				binary := (r.Kind == "string" || r.Kind == "file") && (t == "file" || t == "binary")
				if t != r.Kind && !binary && !(r.Kind == "integer" && t == "int") && !(r.Kind == "boolean" && t == "bool") {
					return nil, fmt.Sprintf("{%s} takes no type, got %q; use {object} %s", r.Kind, t, t)
				}
				rest = rest[1:]
			}
		default:
			return nil, fmt.Sprintf("unknown kind {%s}", r.Kind)
		}
	}
	if len(rest) > 0 {
		if !strings.HasPrefix(rest[0], `"`) {
			return nil, fmt.Sprintf("unexpected %q", rest[0])
		}
		r.Desc = Unquote(rest[0])
		rest = rest[1:]
	}
	if len(rest) > 0 {
		return nil, fmt.Sprintf("unexpected %q", rest[0])
	}
	out := make([]Response, 0, len(codes))
	for _, c := range codes {
		rc := r
		rc.Code = c
		out = append(out, rc)
	}
	return out, ""
}

func parseHeader(l Line) ([]Header, string) {
	f := Fields(l.Body)
	if len(f) < 3 || !strings.HasPrefix(f[1], "{") {
		return nil, "want `code {kind} Name [\"description\"]`"
	}
	h := Header{Kind: strings.TrimSuffix(strings.TrimPrefix(f[1], "{"), "}"), Name: f[2], Pos: l.Pos}
	if strings.ContainsAny(h.Kind, "{}") {
		return nil, fmt.Sprintf("bad kind %q", f[1])
	}
	if len(f) > 3 {
		if !strings.HasPrefix(f[3], `"`) {
			return nil, fmt.Sprintf("unexpected %q; the description is quoted", f[3])
		}
		h.Desc = Unquote(f[3])
	}
	if len(f) > 4 {
		return nil, fmt.Sprintf("unexpected %q", f[4])
	}
	var out []Header
	for _, c := range splitList(f[0]) {
		hc := h
		hc.Code = c
		out = append(out, hc)
	}
	return out, ""
}

func parseSecurity(body string) (SecurityReq, string) {
	req := SecurityReq{}
	for _, part := range strings.Split(body, "&&") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, "empty scheme name"
		}
		name, scopes := part, []string{}
		if i := strings.IndexByte(part, '['); i >= 0 {
			if !strings.HasSuffix(part, "]") {
				return nil, fmt.Sprintf("bad scopes in %q", part)
			}
			name = part[:i]
			scopes = splitList(part[i+1 : len(part)-1])
		}
		if strings.ContainsAny(name, " \t") {
			return nil, fmt.Sprintf("bad scheme name %q", name)
		}
		req[name] = scopes
	}
	return req, ""
}

// ParseGeneral parses the general API information block. Several comment
// groups may contribute; call it once per group and merge with Merge.
func ParseGeneral(g *General, lines []Line) Diags {
	var diags Diags
	var desc []string
	var sec *SecurityScheme
	var tag *Tag
	for _, l := range lines {
		if sec != nil {
			switch l.Key {
			case "in":
				sec.In = l.Body
				continue
			case "name":
				sec.ParamName = l.Body
				continue
			case "description":
				if sec.Description != "" {
					sec.Description += "\n"
				}
				sec.Description += l.Body
				continue
			}
			sec = nil
		}
		if tag != nil {
			switch l.Key {
			case "tag.description":
				tag.Description = l.Body
				continue
			case "tag.docs.url":
				tag.Docs.URL = l.Body
				continue
			case "tag.docs.description":
				tag.Docs.Description = l.Body
				continue
			}
			tag = nil
		}
		switch l.Key {
		case "title":
			g.Title = l.Body
		case "version":
			g.Version = l.Body
		case "description":
			desc = append(desc, l.Body)
		case "termsOfService":
			g.TermsOfService = l.Body
		case "contact.name":
			g.ContactName = l.Body
		case "contact.url":
			g.ContactURL = l.Body
		case "contact.email":
			g.ContactEmail = l.Body
		case "license.name":
			g.LicenseName = l.Body
		case "license.url":
			g.LicenseURL = l.Body
		case "host":
			g.Host = l.Body
		case "BasePath":
			g.BasePath = l.Body
		case "schemes":
			if g.Schemes != nil {
				diags = append(diags, Diag{l.Pos, "@schemes is given twice; list every scheme on one line"})
				continue
			}
			// swag separates schemes with spaces; commas are accepted too.
			g.Schemes = strings.FieldsFunc(l.Body, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
			for _, sc := range g.Schemes {
				if !slices.Contains([]string{"http", "https", "ws", "wss"}, sc) {
					diags = append(diags, Diag{l.Pos, fmt.Sprintf("@schemes: unknown scheme %q (want http, https, ws or wss)", sc)})
				}
			}
		case "externalDocs.description":
			g.ExternalDocs.Description = l.Body
		case "externalDocs.url":
			g.ExternalDocs.URL = l.Body
		case "security":
			req, err := parseSecurity(l.Body)
			if err != "" {
				diags = append(diags, Diag{l.Pos, "@security: " + err})
				continue
			}
			g.GlobalSecurity = append(g.GlobalSecurity, req)
			g.GlobalSecurityPos = append(g.GlobalSecurityPos, l.Pos)
		case "tag.name":
			g.Tags = append(g.Tags, Tag{Name: l.Body})
			tag = &g.Tags[len(g.Tags)-1]
		case "securityDefinitions.apikey", "securityDefinitions.basic", "securityDefinitions.bearer":
			if l.Body == "" {
				diags = append(diags, Diag{l.Pos, fmt.Sprintf("@%s needs a scheme name", l.Key)})
				continue
			}
			g.Security = append(g.Security, SecurityScheme{
				Kind: strings.TrimPrefix(l.Key, "securityDefinitions."),
				Name: l.Body,
				Pos:  l.Pos,
			})
			sec = &g.Security[len(g.Security)-1]
		default:
			diags = append(diags, unknownKey(l, generalKeys, "general"))
		}
	}
	if len(desc) > 0 {
		if g.Description != "" {
			g.Description += "\n"
		}
		g.Description += strings.Join(desc, "\n")
	}
	return diags
}

// CheckGeneral validates the merged general block: run it once, after
// ParseGeneral has seen every group.
func CheckGeneral(g *General) Diags {
	var diags Diags
	for _, s := range g.Security {
		if s.Kind != "apikey" {
			continue
		}
		if s.In == "" || s.ParamName == "" {
			diags = append(diags, Diag{s.Pos, fmt.Sprintf("security scheme %s needs @in and @name", s.Name)})
		} else if s.In != "header" && s.In != "query" && s.In != "cookie" {
			diags = append(diags, Diag{s.Pos, fmt.Sprintf("security scheme %s: @in must be header, query or cookie, got %q", s.Name, s.In)})
		}
	}
	return diags
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// Canonical returns the canonical spelling of a key that swag accepts in an
// operation block (general is false) or the general block (general is true).
// @Body, which swag ignores, maps to @Accept.
func Canonical(key string, general bool) (string, bool) {
	l := strings.ToLower(key)
	keys := opKeys
	if general {
		keys = generalKeys
	} else {
		if a, ok := opAliases[l]; ok {
			return a, true
		}
		if l == "body" {
			return "Accept", true
		}
	}
	for _, k := range keys {
		if strings.ToLower(k) == l {
			return k, true
		}
	}
	return "", false
}

// IsGeneralKey reports whether key, in any case, is a general-block key.
func IsGeneralKey(key string) bool {
	for _, k := range generalKeys {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return strings.HasPrefix(strings.ToLower(key), "securitydefinitions.")
}

// CanonicalAttr returns the canonical spelling of a @Param attribute name
// that swag accepts in any case (Enums, maxLength).
func CanonicalAttr(name string) (string, bool) {
	for _, a := range paramAttrs {
		if strings.EqualFold(a, name) {
			return a, true
		}
	}
	return "", false
}
