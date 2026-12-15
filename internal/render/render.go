// Package render produces static HTML documentation and the docs.go file
// that embeds and serves it.
//
// index.html is complete without JavaScript: every operation, parameter,
// response and schema is in the markup, expanded. app.js adds the
// interactive layer: collapsed operation rows, expandable schema trees,
// generated examples, an Authorize dialog and Try it out. It reads
// openapi.json, which the docs handler serves next to the page, and finds
// each schema through the JSON pointer in a data-schema attribute.
package render

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/novelai/slopapi/internal/oas"
)

//go:embed assets/style.css
var styleCSS []byte

//go:embed assets/app.js
var appJS []byte

// Files lists the docs files in the order docs.go embeds them.
var Files = []string{"app.js", "index.html", "openapi.json", "style.css"}

// Render returns the docs files keyed by name: index.html, style.css, app.js
// and docs.go (package pkg). openapi.json is written by the caller.
func Render(doc *oas.Document, pkg string) (map[string][]byte, error) {
	r := &renderer{doc: doc}
	r.page()
	src, err := docsGo(pkg)
	if err != nil {
		return nil, err
	}
	return map[string][]byte{
		"index.html": r.b.Bytes(),
		"style.css":  styleCSS,
		"app.js":     appJS,
		"docs.go":    src,
	}, nil
}

type renderer struct {
	doc  *oas.Document
	b    bytes.Buffer
	ids  map[string]string // prefix+key -> id
	used map[string]bool
}

func (r *renderer) w(parts ...string) {
	for _, p := range parts {
		r.b.WriteString(p)
	}
}

func esc(s string) string { return html.EscapeString(s) }

// pointer returns a JSON pointer built from path segments.
func pointer(segs ...string) string {
	var b strings.Builder
	b.WriteString("#")
	rep := strings.NewReplacer("~", "~0", "/", "~1")
	for _, s := range segs {
		b.WriteString("/" + rep.Replace(s))
	}
	return b.String()
}

// untagged groups operations without tags. It cannot collide with a tag
// name; tagLabel shows it as "Untagged".
const untagged = "\x00untagged"

func tagLabel(t string) string {
	if t == untagged {
		return "Untagged"
	}
	return t
}

type opRef struct {
	path, method string
	op           *oas.Operation
}

// groups returns operations grouped by their first tag, in the order of the
// document's tag list and then alphabetically. Untagged operations go last.
func (r *renderer) groups() ([]string, map[string][]opRef) {
	by := map[string][]opRef{}
	for _, p := range oas.SortedKeys(r.doc.Paths) {
		item := r.doc.Paths[p]
		for _, m := range oas.Methods {
			op := *item.Op(m)
			if op == nil {
				continue
			}
			tag := untagged
			if len(op.Tags) > 0 {
				tag = op.Tags[0]
			}
			by[tag] = append(by[tag], opRef{p, m, op})
		}
	}
	var order []string
	for _, t := range r.doc.Tags {
		if by[t.Name] != nil {
			order = append(order, t.Name)
		}
	}
	rest := oas.SortedKeys(by)
	rest = slices.DeleteFunc(rest, func(t string) bool { return slices.Contains(order, t) || t == untagged })
	order = append(order, rest...)
	if by[untagged] != nil {
		order = append(order, untagged)
	}
	return order, by
}

// anchor returns the HTML id for a key (an operationId, schema, tag or
// scheme name). Characters outside [A-Za-z0-9._-] become '-', so distinct
// keys can collide ("find/pet", "find-pet"); later keys then get a numeric
// suffix. The same key always gets the same id.
func (r *renderer) anchor(prefix, key string) string {
	if id, ok := r.ids[prefix+"\x00"+key]; ok {
		return id
	}
	base := slug(prefix, key)
	id := base
	for i := 2; r.used[id]; i++ {
		id = base + "-" + strconv.Itoa(i)
	}
	if r.ids == nil {
		r.ids, r.used = map[string]string{}, map[string]bool{}
	}
	r.ids[prefix+"\x00"+key] = id
	r.used[id] = true
	return id
}

func slug(prefix, s string) string {
	var b strings.Builder
	b.WriteString(prefix)
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			b.WriteRune(c)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

const lockSVG = `<svg class="lock" viewBox="0 0 16 16" aria-hidden="true"><path d="M4 7V5a4 4 0 1 1 8 0v2h1v8H3V7h1zm2 0h4V5a2 2 0 1 0-4 0v2z"/></svg>`

func (r *renderer) page() {
	d := r.doc
	title := esc(d.Info.Title)
	r.w(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="generator" content="slopapi">
<title>`, title, ` `, esc(d.Info.Version), `</title>
<link rel="stylesheet" href="style.css">
<link rel="alternate" type="application/openapi+json" href="openapi.json" title="OpenAPI 3.1 document">
<script>document.documentElement.classList.add("js")</script>
<script src="app.js" defer onerror="document.documentElement.classList.remove('js')"></script>
</head>
<body>
<header class="topbar">
<div class="brand"><a href="#top">`, title, `</a> <span class="badge">`, esc(d.Info.Version), `</span> <span class="badge oas">OAS 3.1</span> <a class="spec-link" href="openapi.json">openapi.json</a></div>
<div class="controls" hidden>
<input id="filter" type="search" placeholder="Filter (press /)" aria-label="Filter operations">
<label class="base">Base URL <input id="base-url" type="url" spellcheck="false"></label>
<button type="button" id="expand-all">Expand all</button>
<button type="button" id="collapse-all">Collapse all</button>
`)
	if d.Components != nil && len(d.Components.SecuritySchemes) > 0 {
		r.w(`<button type="button" id="authorize" class="authorize">`, lockSVG, ` Authorize</button>
`)
	}
	r.w("</div>\n</header>\n<main id=\"top\">\n<section class=\"info\">\n<div class=\"desc\">\n")
	r.markdown(d.Info.Description)
	r.w("</div>\n<p class=\"meta\">")
	if len(d.Servers) > 0 {
		r.w("Servers:")
		for _, s := range d.Servers {
			r.w(" <code>", esc(s.URL), "</code>")
		}
	}
	if d.ExternalDocs != nil {
		label := d.ExternalDocs.Description
		if label == "" {
			label = d.ExternalDocs.URL
		}
		r.w(" ", link(d.ExternalDocs.URL, label))
	}
	if c := d.Info.Contact; c != nil {
		r.w(" Contact: ", esc(c.Name))
		if c.Email != "" {
			r.w(" ", link("mailto:"+c.Email, c.Email))
		}
		if c.URL != "" {
			r.w(" ", link(c.URL, c.URL))
		}
	}
	if l := d.Info.License; l != nil {
		r.w(" License: ", esc(l.Name))
	}
	r.w("</p>\n")
	if d.Components != nil && len(d.Components.SecuritySchemes) > 0 {
		r.w("<dl class=\"auth-schemes\">\n")
		for _, n := range oas.SortedKeys(d.Components.SecuritySchemes) {
			s := d.Components.SecuritySchemes[n]
			r.w("<dt id=\"", r.anchor("auth-", n), "\">", esc(n), "</dt><dd>")
			switch s.Type {
			case "apiKey":
				r.w("API key in ", esc(s.In), " <code>", esc(s.Name), "</code>")
			case "http":
				r.w("HTTP ", esc(s.Scheme), " authentication")
			}
			if s.Description != "" {
				r.w(". ", inline(s.Description))
			}
			r.w("</dd>\n")
		}
		r.w("</dl>\n")
	}
	r.w("</section>\n")

	order, by := r.groups()
	for _, t := range order {
		r.w("<section class=\"tag\" id=\"", r.anchor("tag-", t), "\">\n<h2 class=\"tag-head\"><a href=\"#", r.anchor("tag-", t), "\">", esc(tagLabel(t)), "</a>")
		for _, tg := range d.Tags {
			if tg.Name == t && tg.Description != "" {
				r.w(" <small>", inline(tg.Description), "</small>")
			}
		}
		r.w("</h2>\n")
		for _, o := range by[t] {
			r.operation(o)
		}
		r.w("</section>\n")
	}
	if d.Components != nil && len(d.Components.Schemas) > 0 {
		r.w("<section class=\"tag schemas\" id=\"schemas\">\n<h2 class=\"tag-head\"><a href=\"#schemas\">Schemas</a></h2>\n")
		for _, n := range oas.SortedKeys(d.Components.Schemas) {
			s := d.Components.Schemas[n]
			r.w("<article class=\"model\" id=\"", r.anchor("schema-", n), "\">\n<h3 class=\"op-head\"><span class=\"name\">", esc(n), "</span>")
			if s.Description != "" {
				r.w("<span class=\"summary\">", esc(firstLine(s.Description)), "</span>")
			}
			r.w("</h3>\n<div class=\"op-body\">\n")
			r.markdown(s.Description)
			r.w("<div class=\"schema\" data-schema=\"", esc(pointer("components", "schemas", n)), "\">\n")
			r.schemaBody(s, 0)
			r.w("</div>\n</div>\n</article>\n")
		}
		r.w("</section>\n")
	}
	r.w("</main>\n</body>\n</html>\n")
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

func (r *renderer) operation(o opRef) {
	op := o.op
	base := []string{"paths", o.path, o.method}
	cls := "op m-" + o.method
	if op.Deprecated {
		cls += " deprecated"
	}
	r.w("<article class=\"", cls, "\" id=\"", r.anchor("op-", op.OperationID), "\" data-path=\"", esc(o.path),
		"\" data-method=\"", o.method, "\" data-pointer=\"", esc(pointer(base...)), "\">\n")
	r.w("<h3 class=\"op-head\"><span class=\"method\">", strings.ToUpper(o.method), "</span><code class=\"path\">", esc(o.path), "</code>")
	r.w("<span class=\"summary\">", esc(op.Summary), "</span>")
	security := op.Security
	if security == nil {
		security = r.doc.Security // inherited from the general @security
	}
	if len(security) > 0 {
		var names []string
		for _, req := range security {
			names = append(names, strings.Join(oas.SortedKeys(req), " + "))
		}
		r.w("<span class=\"needs-auth\" title=\"Requires ", esc(strings.Join(names, " or ")), "\">", lockSVG, "</span>")
	}
	r.w("</h3>\n<div class=\"op-body\">\n")
	r.markdown(op.Description)
	r.w("<p class=\"meta\">operationId <code>", esc(op.OperationID), "</code>")
	if len(security) > 0 {
		r.w(" · auth ")
		for i, req := range security {
			if i > 0 {
				r.w(" or ")
			}
			for j, n := range oas.SortedKeys(req) {
				if j > 0 {
					r.w(" + ")
				}
				r.w("<a href=\"#", r.anchor("auth-", n), "\">", esc(n), "</a>")
			}
		}
	}
	if op.Deprecated {
		r.w(" · <strong>deprecated</strong>")
	}
	r.w("</p>\n")
	if len(op.Parameters) > 0 {
		r.w("<h4>Parameters</h4>\n<table class=\"params\">\n<thead><tr><th>Name</th><th>In</th><th>Type</th><th>Description</th></tr></thead>\n<tbody>\n")
		for i, p := range op.Parameters {
			r.w("<tr data-param=\"", strconv.Itoa(i), "\"><td class=\"pname\"><code>", esc(p.Name), "</code>")
			if p.Required {
				r.w("<span class=\"req\" title=\"required\">*</span>")
			}
			format := ""
			if p.Explode != nil && !*p.Explode {
				format = " <span class=\"constraints\">comma-separated: a,b,c</span>"
			} else if p.In == "query" && p.Schema != nil && p.Schema.Type.NonNull() == "array" {
				format = " <span class=\"constraints\">repeated: " + esc(p.Name) + "=a&amp;" + esc(p.Name) + "=b</span>"
			}
			r.w("</td><td class=\"in\">", esc(p.In), "</td><td class=\"type\">", r.typeLabel(p.Schema), "</td><td>", inline(p.Description), r.constraints(p.Schema), format, "</td></tr>\n")
		}
		r.w("</tbody>\n</table>\n")
	}
	if rb := op.RequestBody; rb != nil {
		r.w("<h4>Request body")
		if rb.Required {
			r.w("<span class=\"req\" title=\"required\">*</span>")
		}
		r.w("</h4>\n")
		if rb.Description != "" {
			r.w("<p>", inline(rb.Description), "</p>\n")
		}
		r.content(rb.Content, append(base, "requestBody", "content"))
	}
	r.w("<h4>Responses</h4>\n<table class=\"responses\">\n<thead><tr><th>Code</th><th>Description</th></tr></thead>\n<tbody>\n")
	for _, code := range oas.SortedKeys(op.Responses) {
		resp := op.Responses[code]
		class := "other"
		if len(code) == 3 {
			class = "s" + code[:1] + "xx"
		}
		r.w("<tr><td class=\"code ", class, "\">", esc(code), "</td><td>\n<p>", inline(resp.Description), "</p>\n")
		if len(resp.Headers) > 0 {
			r.w("<p class=\"headers\">Headers:")
			for _, h := range oas.SortedKeys(resp.Headers) {
				r.w(" <code>", esc(h), "</code> ", r.typeLabel(resp.Headers[h].Schema))
				if desc := resp.Headers[h].Description; desc != "" {
					r.w(" (", inline(desc), ")")
				}
			}
			r.w("</p>\n")
		}
		r.content(resp.Content, append(base, "responses", code, "content"))
		r.w("</td></tr>\n")
	}
	r.w("</tbody>\n</table>\n<div class=\"try\"></div>\n</div>\n</article>\n")
}

// content renders each media type with its schema. The data-schema pointer
// lets app.js replace the static rendering with an interactive tree.
func (r *renderer) content(c map[string]*oas.MediaType, base []string) {
	for _, m := range oas.SortedKeys(c) {
		mt := c[m]
		r.w("<div class=\"media\"><p class=\"media-type\"><code>", esc(m), "</code>")
		if mt.Schema != nil {
			r.w(" ", r.typeLabel(mt.Schema))
		}
		r.w("</p>\n")
		if mt.Schema != nil {
			ptr := pointer(append(slices.Clone(base), m, "schema")...)
			r.w("<div class=\"schema\" data-schema=\"", esc(ptr), "\">")
			if mt.Schema.Ref == "" && (mt.Schema.Properties.Len() > 0 || inlineElement(mt.Schema) != nil || r.constraints(mt.Schema) != "" || (mt.Schema.Items != nil && r.constraints(mt.Schema.Items) != "")) {
				r.w("\n")
				r.schemaBody(mt.Schema, 1)
			}
			r.w("</div>\n")
		}
		r.w("</div>\n")
	}
}

// typeLabel returns HTML describing a schema's type in one line.
func (r *renderer) typeLabel(s *oas.Schema) string {
	if s == nil {
		return "any"
	}
	if n := s.RefName(); n != "" {
		return "<a class=\"ref\" href=\"#" + r.anchor("schema-", n) + "\">" + esc(n) + "</a>"
	}
	if len(s.AnyOf) > 0 {
		var parts []string
		for _, a := range s.AnyOf {
			parts = append(parts, r.typeLabel(a))
		}
		return strings.Join(parts, " | ")
	}
	t := s.Type.NonNull()
	var label string
	switch t {
	case "":
		if len(s.Type) == 1 && s.Type[0] == "null" {
			return "null"
		}
		label = "any"
	case "array":
		label = r.typeLabel(s.Items) + "[]"
	case "object":
		if s.AdditionalProperties != nil {
			label = "map[string]" + r.typeLabel(s.AdditionalProperties)
		} else {
			label = "object"
		}
	default:
		label = t
		if s.Format != "" {
			label += "(" + esc(s.Format) + ")"
		} else if s.ContentMediaType != "" {
			label = "binary"
		} else if s.ContentEncoding != "" {
			label += "(" + esc(s.ContentEncoding) + ")"
		}
	}
	if slices.Contains(s.Type, "null") {
		label += " | null"
	}
	return label
}

// constraints returns HTML listing enum, default, example and bounds.
func (r *renderer) constraints(s *oas.Schema) string {
	if s == nil {
		return ""
	}
	var parts []string
	if len(s.Enum) > 0 {
		var vs []string
		for _, v := range s.Enum {
			vs = append(vs, "<code>"+esc(jsonText(v))+"</code>")
		}
		parts = append(parts, "one of "+strings.Join(vs, " "))
	}
	if s.Default != nil {
		parts = append(parts, "default <code>"+esc(jsonText(s.Default))+"</code>")
	}
	for _, e := range s.Examples {
		parts = append(parts, "example <code>"+esc(jsonText(e))+"</code>")
	}
	bound := func(name string, f *float64) {
		if f != nil {
			parts = append(parts, name+" "+strconv.FormatFloat(*f, 'g', -1, 64))
		}
	}
	ibound := func(name string, n *int) {
		if n != nil {
			parts = append(parts, name+" "+strconv.Itoa(*n))
		}
	}
	bound("min", s.Minimum)
	bound("max", s.Maximum)
	ibound("min length", s.MinLength)
	ibound("max length", s.MaxLength)
	ibound("min items", s.MinItems)
	ibound("max items", s.MaxItems)
	if len(parts) == 0 {
		return ""
	}
	return "<span class=\"constraints\">" + strings.Join(parts, " · ") + "</span>"
}

// inlineElement returns the inline object schema inside a map's values or
// an array's items, through nested maps and arrays and nullable wrappers,
// or nil.
func inlineElement(s *oas.Schema) *oas.Schema {
	for range 8 {
		e := s.AdditionalProperties
		if e == nil {
			e = s.Items
		}
		if e != nil && len(e.AnyOf) == 2 {
			for _, a := range e.AnyOf {
				if !(len(a.Type) == 1 && a.Type[0] == "null") {
					e = a
				}
			}
		}
		if e == nil || e.Ref != "" {
			return nil
		}
		if e.Properties.Len() > 0 {
			return e
		}
		s = e
	}
	return nil
}

// jsonText renders a value as JSON, as app.js does with JSON.stringify.
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// schemaBody renders an object's properties as a table, recursing into
// inline objects. Named schemas are links, so recursion is bounded by the
// nesting depth of inline types.
func (r *renderer) schemaBody(s *oas.Schema, depth int) {
	if s.Properties.Len() == 0 {
		if s.Ref != "" {
			return // a link to the component
		}
		r.w("<p>Type: ", r.typeLabel(s), " ", r.constraints(s), "</p>\n")
		if it := s.Items; it != nil && it.Ref == "" && it.Properties.Len() == 0 {
			if c := r.constraints(it); c != "" {
				r.w("<p>Items: ", c, "</p>\n")
			}
		}
		// Show the fields of an inline object inside a map or array.
		if inner := inlineElement(s); inner != nil && depth < 8 {
			r.schemaBody(inner, depth+1)
		}
		return
	}
	r.w("<table class=\"props\">\n<tbody>\n")
	for _, k := range s.Properties.Keys {
		p := s.Properties.Map[k]
		r.w("<tr><td class=\"pname\"><code>", esc(k), "</code>")
		if slices.Contains(s.Required, k) {
			r.w("<span class=\"req\" title=\"required\">*</span>")
		}
		r.w("</td><td class=\"type\">", r.typeLabel(p), "</td><td>", inline(p.Description), r.constraints(p))
		inner := p
		if inner.Properties.Len() == 0 {
			inner = inlineElement(p)
		}
		if inner != nil && inner.Ref == "" && inner.Properties.Len() > 0 && depth < 8 {
			r.schemaBody(inner, depth+1)
		}
		r.w("</td></tr>\n")
	}
	r.w("</tbody>\n</table>\n")
}

var (
	codeSpan = regexp.MustCompile("`([^`]+)`")
	bareURL  = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `)\]]+[^\s<>"'` + "`" + `)\].,;:!?]`)
)

// inline renders a single line of text: escapes HTML, turns `code` into
// <code> and bare URLs into links.
func inline(s string) string {
	var b strings.Builder
	last := 0
	for _, m := range codeSpan.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(links(s[last:m[0]]))
		b.WriteString("<code>" + esc(s[m[2]:m[3]]) + "</code>")
		last = m[1]
	}
	b.WriteString(links(s[last:]))
	return b.String()
}

// links escapes raw text and turns bare http(s) URLs into links. URLs are
// found before escaping, so an entity such as &gt; never becomes part of a
// URL.
func links(raw string) string {
	var b strings.Builder
	last := 0
	for _, m := range bareURL.FindAllStringIndex(raw, -1) {
		b.WriteString(esc(raw[last:m[0]]))
		u := raw[m[0]:m[1]]
		b.WriteString(`<a href="` + esc(u) + `">` + esc(u) + `</a>`)
		last = m[1]
	}
	b.WriteString(esc(raw[last:]))
	return b.String()
}

// link renders an anchor for a URL taken from annotations. Only http, https
// and mailto URLs and relative references become links; anything else, such
// as javascript:, is shown as text.
func link(href, label string) string {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "mailto") ||
		(u.Scheme == "" && u.Host != "") { // protocol-relative: another host
		return esc(label)
	}
	return `<a href="` + esc(href) + `">` + esc(label) + `</a>`
}

// markdown renders a description: blank lines separate paragraphs, and
// lines starting with "- " or "* " form lists.
func (r *renderer) markdown(s string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return
	}
	var para []string
	inList := false
	flush := func() {
		if len(para) > 0 {
			r.w("<p>", inline(strings.Join(para, " ")), "</p>\n")
			para = nil
		}
	}
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		item, isItem := strings.CutPrefix(t, "- ")
		if !isItem {
			item, isItem = strings.CutPrefix(t, "* ")
		}
		switch {
		case isItem:
			flush()
			if !inList {
				r.w("<ul>\n")
				inList = true
			}
			r.w("<li>", inline(item), "</li>\n")
		case t == "":
			flush()
			if inList {
				r.w("</ul>\n")
				inList = false
			}
		default:
			if inList {
				r.w("</ul>\n")
				inList = false
			}
			para = append(para, t)
		}
	}
	flush()
	if inList {
		r.w("</ul>\n")
	}
}
