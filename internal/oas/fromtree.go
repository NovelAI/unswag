package oas

import (
	"encoding/json"

	"github.com/novelai/slopapi/internal/jsontree"
)

// FromTree builds a Document from a parsed tree, without parsing the JSON
// again. Fields of the wrong JSON type are left empty; the client
// generator validates the tree first. Property order is the document's.
func FromTree(t *jsontree.Tree) *Document {
	b := treeBuilder{t}
	r := t.Root
	d := &Document{
		OpenAPI:      str(r, "openapi"),
		Info:         b.info(obj(r["info"])),
		ExternalDocs: b.externalDocs(r["externalDocs"]),
		Security:     b.security(r["security"]),
	}
	for _, s := range arr(r["servers"]) {
		d.Servers = append(d.Servers, Server{URL: str(obj(s), "url")})
	}
	for _, x := range arr(r["tags"]) {
		m := obj(x)
		d.Tags = append(d.Tags, Tag{Name: str(m, "name"), Description: str(m, "description"), ExternalDocs: b.externalDocs(m["externalDocs"])})
	}
	d.Paths = Paths{}
	for p, raw := range obj(r["paths"]) {
		item := obj(raw)
		pi := &PathItem{}
		for _, m := range Methods {
			if op := obj(item[m]); op != nil {
				*pi.Op(m) = b.operation(op)
			}
		}
		d.Paths[p] = pi
	}
	if c := obj(r["components"]); c != nil {
		d.Components = &Components{}
		if s := obj(c["schemas"]); s != nil {
			d.Components.Schemas = map[string]*Schema{}
			for name, raw := range s {
				d.Components.Schemas[name] = b.schema(raw)
			}
		}
		if s := obj(c["securitySchemes"]); s != nil {
			d.Components.SecuritySchemes = map[string]*SecurityScheme{}
			for name, raw := range s {
				m := obj(raw)
				d.Components.SecuritySchemes[name] = &SecurityScheme{
					Type: str(m, "type"), Description: str(m, "description"), Name: str(m, "name"),
					In: str(m, "in"), Scheme: str(m, "scheme"),
				}
			}
		}
	}
	return d
}

type treeBuilder struct{ t *jsontree.Tree }

func obj(x any) map[string]any { m, _ := x.(map[string]any); return m }

func arr(x any) []any { a, _ := x.([]any); return a }

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func boolean(m map[string]any, k string) bool { v, _ := m[k].(bool); return v }

func strs(x any) []string {
	var out []string
	for _, v := range arr(x) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func float(m map[string]any, k string) *float64 {
	n, ok := m[k].(json.Number)
	if !ok {
		return nil
	}
	f, err := n.Float64()
	if err != nil {
		return nil
	}
	return &f
}

func integer(m map[string]any, k string) *int {
	n, ok := m[k].(json.Number)
	if !ok {
		return nil
	}
	i, err := n.Int64()
	if err != nil {
		return nil
	}
	v := int(i)
	return &v
}

func (b treeBuilder) info(m map[string]any) Info {
	in := Info{Title: str(m, "title"), Description: str(m, "description"), TermsOfService: str(m, "termsOfService"), Version: str(m, "version")}
	if c := obj(m["contact"]); c != nil {
		in.Contact = &Contact{Name: str(c, "name"), URL: str(c, "url"), Email: str(c, "email")}
	}
	if l := obj(m["license"]); l != nil {
		in.License = &License{Name: str(l, "name"), URL: str(l, "url")}
	}
	return in
}

func (b treeBuilder) externalDocs(x any) *ExternalDocs {
	m := obj(x)
	if m == nil {
		return nil
	}
	return &ExternalDocs{Description: str(m, "description"), URL: str(m, "url")}
}

// security keeps the difference between an absent list (nil) and an
// empty one.
func (b treeBuilder) security(x any) []map[string][]string {
	a, ok := x.([]any)
	if !ok {
		return nil
	}
	out := []map[string][]string{}
	for _, req := range a {
		r := map[string][]string{}
		for name, scopes := range obj(req) {
			r[name] = strs(scopes)
			if r[name] == nil {
				r[name] = []string{}
			}
		}
		out = append(out, r)
	}
	return out
}

func (b treeBuilder) operation(m map[string]any) *Operation {
	o := &Operation{
		Tags: strs(m["tags"]), Summary: str(m, "summary"), Description: str(m, "description"),
		OperationID: str(m, "operationId"), Deprecated: boolean(m, "deprecated"), Security: b.security(m["security"]),
		Responses: map[string]*Response{},
	}
	for _, raw := range arr(m["parameters"]) {
		p := obj(raw)
		param := &Parameter{Name: str(p, "name"), In: str(p, "in"), Description: str(p, "description"), Required: boolean(p, "required"), Schema: b.schemaOrNil(p["schema"])}
		if e, ok := p["explode"].(bool); ok {
			param.Explode = &e
		}
		o.Parameters = append(o.Parameters, param)
	}
	if rb := obj(m["requestBody"]); rb != nil {
		o.RequestBody = &RequestBody{Description: str(rb, "description"), Required: boolean(rb, "required"), Content: b.content(rb["content"]), Name: str(rb, "x-codegen-request-body-name")}
	}
	for code, raw := range obj(m["responses"]) {
		r := obj(raw)
		resp := &Response{Description: str(r, "description"), Failure: boolean(r, "x-slopapi-failure"), Content: b.content(r["content"])}
		if hs := obj(r["headers"]); hs != nil {
			resp.Headers = map[string]*Header{}
			for name, h := range hs {
				resp.Headers[name] = &Header{Description: str(obj(h), "description"), Schema: b.schemaOrNil(obj(h)["schema"])}
			}
		}
		o.Responses[code] = resp
	}
	return o
}

func (b treeBuilder) content(x any) map[string]*MediaType {
	c := obj(x)
	if c == nil {
		return nil
	}
	out := map[string]*MediaType{}
	for media, raw := range c {
		m := obj(raw)
		mt := &MediaType{Schema: b.schemaOrNil(m["schema"])}
		if enc := obj(m["encoding"]); enc != nil {
			mt.Encoding = map[string]*Encoding{}
			for name, e := range enc {
				en := &Encoding{Style: str(obj(e), "style")}
				if v, ok := obj(e)["explode"].(bool); ok {
					en.Explode = &v
				}
				mt.Encoding[name] = en
			}
		}
		out[media] = mt
	}
	return out
}

func (b treeBuilder) schemaOrNil(x any) *Schema {
	if obj(x) == nil {
		return nil
	}
	return b.schema(x)
}

func (b treeBuilder) schema(x any) *Schema {
	m := obj(x)
	s := &Schema{
		Ref: str(m, "$ref"), Format: str(m, "format"), ContentEncoding: str(m, "contentEncoding"),
		ContentMediaType: str(m, "contentMediaType"), Description: str(m, "description"),
		Required: strs(m["required"]), Enum: arr(m["enum"]), Default: m["default"], Examples: arr(m["examples"]),
		Minimum: float(m, "minimum"), Maximum: float(m, "maximum"),
		MinLength: integer(m, "minLength"), MaxLength: integer(m, "maxLength"),
		MinItems: integer(m, "minItems"), MaxItems: integer(m, "maxItems"),
		EnumVarNames: strs(m["x-enum-varnames"]),
	}
	switch t := m["type"].(type) {
	case string:
		s.Type = Types{t}
	case []any:
		s.Type = Types(strs(t))
	}
	if props := obj(m["properties"]); props != nil {
		s.Properties = &Properties{}
		for _, k := range b.t.Keys(props) {
			s.Properties.Set(k, b.schema(props[k]))
		}
	}
	s.Items = b.schemaOrNil(m["items"])
	s.AdditionalProperties = b.schemaOrNil(m["additionalProperties"])
	for _, a := range arr(m["anyOf"]) {
		s.AnyOf = append(s.AnyOf, b.schema(a))
	}
	return s
}
